package k8s

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// ImageLoader makes an image available to a cluster's nodes.
//
// It exists because "the image is present" means two different things either
// side of this boundary and the difference is where af up fails for people.
// The engine builds a service's image, and the sidecar's image, on the Docker
// daemon of the machine that ran af. A cluster's nodes cannot see that daemon.
// So an image that exists, that was built successfully, that is right there in
// docker images, is an image the cluster will report as ErrImagePull several
// minutes later with no hint that a build on the wrong machine is what went
// wrong.
//
// There are exactly two honest answers: put the image where the nodes can pull
// it, which means a registry, or put it into the nodes directly, which the
// local development clusters support and no real cluster does. This interface
// is the choice between them, made once, by whoever knows which kind of
// cluster this is.
type ImageLoader interface {
	// Ensure makes ref pullable by the cluster's nodes, and returns the
	// reference a pod should actually use, which is not always the one it was
	// given: pushing to a registry renames the image.
	Ensure(ctx context.Context, ref string) (string, error)
	// Describe says what this loader does, for the error that mentions it.
	Describe() string
}

// NoImageLoader is for a cluster that can already pull every image named.
//
// The right answer whenever images come from a registry the nodes are
// configured for, which is every production cluster.
type NoImageLoader struct{}

func (NoImageLoader) Ensure(_ context.Context, ref string) (string, error) { return ref, nil }
func (NoImageLoader) Describe() string {
	return "images are pulled by the cluster, and none are copied to it"
}

// LocalClusterLoader copies an image from the local Docker daemon into the
// nodes of a development cluster.
//
// Both k3d and kind support this, and nothing else does: it works by writing
// into the node's own image store, which is only reachable because the node is
// a container on this machine. It is the reason a laptop can run this runtime
// at all without standing up a registry first.
type LocalClusterLoader struct {
	// Tool is "k3d" or "kind".
	Tool string
	// Cluster is the cluster name that tool knows it by.
	Cluster string

	// done records what has already been copied in.
	//
	// A copy is a full export of the image and a load into the node's store,
	// which for a small image is tens of seconds and for a real application
	// image is minutes. Neither tool will tell you whether an image is
	// already there, and an image that is there stays there for the life of
	// the cluster, so the cheapest correct answer is to remember. Without
	// this, every environment re-copied every image it uses, and the
	// conformance suite re-copied the same one thirty one times.
	mu   sync.Mutex
	done map[string]bool
}

func (l *LocalClusterLoader) Describe() string {
	return fmt.Sprintf("images are copied from the local Docker daemon into the %s cluster %q",
		l.Tool, l.Cluster)
}

func (l *LocalClusterLoader) Ensure(ctx context.Context, ref string) (string, error) {
	l.mu.Lock()
	if l.done[ref] {
		l.mu.Unlock()
		return ref, nil
	}
	l.mu.Unlock()

	var cmd *exec.Cmd
	switch l.Tool {
	case "k3d":
		cmd = exec.CommandContext(ctx, "k3d", "image", "import", "--cluster", l.Cluster, ref)
	case "kind":
		cmd = exec.CommandContext(ctx, "kind", "load", "docker-image", "--name", l.Cluster, ref)
	default:
		return "", aferrors.Coded(aferrors.AFRUN040,
			"detail", fmt.Sprintf("unknown local cluster tool %q", l.Tool))
	}
	if err := copyIn(cmd); err != nil {
		if archiveErr := l.viaSinglePlatformArchive(ctx, ref); archiveErr != nil {
			return "", aferrors.Coded(aferrors.AFRUN040,
				"detail", fmt.Sprintf("copying %s into the %s cluster %q failed: %v\n"+
					"The single platform archive fallback also failed: %v",
					ref, l.Tool, l.Cluster, err, archiveErr))
		}
	}
	l.mu.Lock()
	if l.done == nil {
		l.done = map[string]bool{}
	}
	l.done[ref] = true
	l.mu.Unlock()
	return ref, nil
}

// copyIn runs a tool that copies an image into the nodes, and reports a copy that
// did not arrive.
//
// The exit status is not enough. When a node cannot import the image, k3d 5.9.0
// logs an error, prints "Successfully imported image(s)" and exits 0. The start
// then waited three minutes for a sidecar whose image was not there.
func copyIn(cmd *exec.Cmd) error {
	out, err := cmd.CombinedOutput()
	said := strings.TrimSpace(string(out))
	if err != nil {
		return fmt.Errorf("%w: %s", err, said)
	}
	if strings.Contains(said, "failed to import image") || strings.Contains(said, "failed to copy image") {
		return fmt.Errorf("the tool reported success, and it also said: %s", said)
	}
	return nil
}

// viaSinglePlatformArchive copies an image in as an archive holding one
// platform, which is the form a cluster node can actually import.
//
// The failure it exists for, and it is total rather than occasional. A Docker
// installation whose image store keeps OCI indexes, which is the default once
// the containerd image store is on, holds every image pulled from a registry
// as a MANIFEST LIST: one entry per platform, with the layers for the other
// platforms absent because nothing ever needed them. `kind load docker-image`
// exports that list and imports it with --all-platforms, and containerd then
// refuses the whole import naming a content digest it cannot find, which is
// the digest of a platform this machine was never going to run.
//
// It is not intermittent and it is not about one image. On such a machine
// EVERY public image fails, so the Kubernetes runtime conformance suite could
// not run one behaviour: it skipped nothing and reported a hard failure in its
// setup, before the first environment. That reads as the runtime being broken
// and is a property of the image store.
//
// `docker save --platform` writes a single manifest, which imports cleanly.
// The platform asked for is this machine's, because a local cluster's nodes
// are containers on this same machine and there is no other architecture they
// could be running.
func (l *LocalClusterLoader) viaSinglePlatformArchive(ctx context.Context, ref string) error {
	f, err := os.CreateTemp("", "af-image-*.tar")
	if err != nil {
		return err
	}
	path := f.Name()
	_ = f.Close()
	defer func() { _ = os.Remove(path) }()

	// linux, not runtime.GOOS. A container image is a Linux image and a
	// cluster node is a Linux container, whatever the laptop hosting it runs.
	// Asking for darwin/arm64 here is what the first version of this did, and
	// the daemon answered exactly right: "image with reference busybox:1.36
	// was found but does not provide the specified platform (darwin/arm64)".
	// The architecture is the machine's, because the node is a container on
	// it and there is no other architecture it could be running.
	platform := "linux/" + runtime.GOARCH
	save := exec.CommandContext(ctx, "docker", "save", "--platform", platform, "-o", path, ref)
	if out, saveErr := save.CombinedOutput(); saveErr != nil {
		return fmt.Errorf("docker save --platform %s %s: %w: %s",
			platform, ref, saveErr, strings.TrimSpace(string(out)))
	}

	var load *exec.Cmd
	switch l.Tool {
	case "k3d":
		load = exec.CommandContext(ctx, "k3d", "image", "import", "--cluster", l.Cluster, path)
	case "kind":
		load = exec.CommandContext(ctx, "kind", "load", "image-archive", "--name", l.Cluster, path)
	default:
		return fmt.Errorf("unknown local cluster tool %q", l.Tool)
	}
	if err := copyIn(load); err != nil {
		return fmt.Errorf("loading the %s archive of %s: %w", platform, ref, err)
	}
	return nil
}

// LocalClusterLoaderFor recognises a development cluster from its kubeconfig
// context name, which is the only place the tool that made it leaves a mark.
//
// k3d and kind both prefix the context with their own name, so this is exact
// rather than a guess, and it returns nothing for anything else rather than
// assuming. A wrong guess here would try to copy an image into a production
// cluster and fail confusingly; no guess just means the images have to come
// from a registry, which is what a production cluster wanted anyway.
func LocalClusterLoaderFor(kubeContext string) (*LocalClusterLoader, bool) {
	for _, tool := range []string{"k3d", "kind"} {
		if name, ok := strings.CutPrefix(kubeContext, tool+"-"); ok && name != "" {
			return &LocalClusterLoader{Tool: tool, Cluster: name, done: map[string]bool{}}, true
		}
	}
	return nil, false
}

// ensureImages puts every image an environment needs where the nodes can find
// it, before anything is created.
func (r *Runtime) ensureImages(ctx context.Context, spec provider.EnvSpec, progress func(string)) error {
	proxy, err := r.proxyImage(ctx)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	refs := []string{proxy}
	for _, s := range spec.Services {
		refs = append(refs, s.Image)
	}
	for _, ref := range refs {
		if ref == "" || seen[ref] {
			continue
		}
		seen[ref] = true
		if _, err := r.images.Ensure(ctx, ref); err != nil {
			return err
		}
	}
	if len(seen) > 0 {
		progress(fmt.Sprintf("%d images available to the cluster", len(seen)))
	}
	return nil
}
