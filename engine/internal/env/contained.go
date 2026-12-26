package env

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	slashpath "path"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

// containedExecer runs the checks that name an image. It is the environment's
// half of check.Container.
type containedExecer struct {
	o       *Orchestrator
	holders []string
}

func (c *containedExecer) runtime(ctx context.Context) (*local.Runtime, error) {
	rt, err := c.o.newRuntime(ctx)
	if err != nil {
		return nil, err
	}
	lr, ok := rt.(*local.Runtime)
	if !ok {
		_ = rt.Close()
		return nil, fmt.Errorf("a check with an image runs in the local runtime; this environment uses %s", c.o.runtimeKind())
	}
	return lr, nil
}

func (c *containedExecer) spec(image, dir string, argv []string, timeout time.Duration, out io.Writer) local.ContainedSpec {
	return local.ContainedSpec{
		EnvID: c.o.envID, Image: image, Root: check.ContainedRoot, Env: check.ContainedEnv,
		Argv: append(append([]string(nil), check.ContainedShell...), argv...),
		Dir:  dir, Timeout: timeout, Out: out,
	}
}

func (c *containedExecer) Prepare(
	ctx context.Context, image, script, dir string, timeout time.Duration,
) (string, check.ExecResult, error) {
	lr, err := c.runtime(ctx)
	if err != nil {
		return "", check.ExecResult{}, err
	}
	defer func() { _ = lr.Close() }()
	files, omitted, err := checkoutFiles(ctx, c.o.opts.Root, inCI(os.Getenv))
	if err != nil {
		return "", check.ExecResult{}, err
	}
	var out check.Output
	s := c.spec(image, dir, []string{"/bin/sh", "-ec", script}, timeout, &out)
	holder, oc, err := lr.PrepareContained(ctx, s, func(w *tar.Writer) error {
		return writeCheckout(w, c.o.opts.Root, files, time.Now())
	}, check.PackageRegistries, func(string) {})
	if holder != "" {
		c.holders = append(c.holders, holder)
	}
	output, _ := afterHandoff(out.String())
	note := ""
	if omitted {
		note = "The checkout excludes package manager settings that can contain credentials."
	}
	return holder, check.ExecResult{SetupNote: note, ExitCode: oc.ExitCode, Output: output, ImageDigest: oc.ImageID, TimedOut: oc.TimedOut}, err
}

func (c *containedExecer) Exec(
	ctx context.Context, handle, image string, argv []string, dir string, timeout time.Duration,
) (check.ExecResult, error) {
	lr, err := c.runtime(ctx)
	if err != nil {
		return check.ExecResult{}, err
	}
	defer func() { _ = lr.Close() }()
	var out check.Output
	oc, err := lr.RunContained(ctx, handle, c.spec(image, dir, argv, timeout, &out))
	output, started := afterHandoff(out.String())
	return check.ExecResult{NotStarted: !started, ExitCode: oc.ExitCode, Output: output, ImageDigest: oc.ImageID, TimedOut: oc.TimedOut}, err
}

// afterHandoff takes the launcher's line out of the output and reports whether it
// was there. Docker reads the two streams apart, so what a program writes to
// stderr right after it starts can come before the line.
func afterHandoff(output string) (string, bool) {
	before, after, found := strings.Cut(output, check.Handoff)
	return before + after, found
}

// Close runs on its own context: a run that was cancelled still cleans up.
func (c *containedExecer) Close() {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	lr, err := c.runtime(ctx)
	if err != nil {
		return
	}
	defer func() { _ = lr.Close() }()
	lr.CloseContained(ctx, c.o.envID, c.holders)
	c.holders = nil
}

// checkoutFiles lists what a contained check may see: the files git tracks,
// and on a person's own machine also the new ones it does not ignore. In CI an
// untracked file is left out, because sign in steps leave their credentials in
// the workspace. .git is never copied: the checkout step keeps a token there.
func checkoutFiles(ctx context.Context, root string, ci bool) ([]string, bool, error) {
	args := []string{"-C", root, "ls-files", "-z", "--cached"}
	if !ci {
		args = append(args, "--others", "--exclude-standard")
	}
	var stdout bytes.Buffer
	cmd := exec.CommandContext(ctx, "git", args...)
	cmd.Stdout = &stdout
	if err := cmd.Run(); err != nil {
		return nil, false, fmt.Errorf("a check with an image runs on a copy of the files git tracks, and git could not list them: %w", err)
	}
	var out []string
	omitted := false
	for _, f := range strings.Split(stdout.String(), "\x00") {
		switch strings.ToLower(slashpath.Base(f)) {
		case ".npmrc", ".yarnrc", ".yarnrc.yml", ".yarnrc.yaml", ".pnpmrc", "pip.conf", "pip.ini", ".pypirc", ".netrc", "_netrc", "auth.toml", "uv-credentials.toml", "bunfig.toml":
			omitted = true
			continue
		}
		if f != "" && !privateCheckoutPath(f) {
			out = append(out, f)
		}
	}
	return out, omitted, nil
}

// Ignore local configuration even if it was added to git or written over
// a tracked file by a sign in step.
func privateCheckoutPath(name string) bool {
	for _, part := range strings.Split(strings.ToLower(name), "/") {
		switch part {
		case ".antifailure", ".git", ".ssh", ".aws", ".azure", ".docker", ".kube", ".gnupg",
			".pgpass", ".git-credentials", ".env", "credentials.json":
			return true
		}
		if strings.HasPrefix(part, ".env.") || strings.HasPrefix(part, "gha-creds-") ||
			strings.HasSuffix(part, ".env") || strings.HasSuffix(part, ".key") || strings.HasSuffix(part, ".pem") {
			return true
		}
	}
	return false
}

// writeCheckout writes the files as an archive with the directories the check
// works in, all of them owned by the user the check runs as. A symbolic link is
// written as a link and never followed, so it cannot bring in a file from the
// rest of the machine.
func writeCheckout(w *tar.Writer, root string, files []string, now time.Time) error {
	const owner = 1000
	put := func(h tar.Header) error {
		h.Uid, h.Gid, h.ModTime, h.Format = owner, owner, now, tar.FormatPAX
		return w.WriteHeader(&h)
	}
	base := strings.TrimPrefix(check.ContainedRoot, "/")
	made := map[string]bool{}
	var mkdir func(string) error
	mkdir = func(d string) error {
		if made[d] {
			return nil
		}
		if d != base {
			if err := mkdir(slashpath.Dir(d)); err != nil {
				return err
			}
		}
		made[d] = true
		return put(tar.Header{Name: d + "/", Mode: 0o755, Typeflag: tar.TypeDir})
	}
	for _, d := range []string{"src", "home"} {
		if err := mkdir(base + "/" + d); err != nil {
			return err
		}
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	tree, err := os.OpenRoot(realRoot)
	if err != nil {
		return err
	}
	defer func() { _ = tree.Close() }()
	for _, f := range files {
		p := filepath.Join(realRoot, filepath.FromSlash(f))
		info, err := os.Lstat(p)
		if err != nil {
			// Tracked and deleted: the change removes it.
			if os.IsNotExist(err) {
				continue
			}
			return err
		}
		// A directory above the file can have been replaced with a link.
		if parent, err := filepath.EvalSymlinks(filepath.Dir(p)); err != nil || parent != filepath.Dir(p) {
			continue
		}
		name := base + "/src/" + f
		switch {
		case info.Mode()&os.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if err := mkdir(slashpath.Dir(name)); err != nil {
				return err
			}
			if err := put(tar.Header{Name: name, Linkname: filepath.ToSlash(target), Mode: 0o777, Typeflag: tar.TypeSymlink}); err != nil {
				return err
			}
		case info.Mode().IsRegular():
			if err := mkdir(slashpath.Dir(name)); err != nil {
				return err
			}
			if err := copyFile(put, w, tree, filepath.FromSlash(f), name); err != nil {
				return err
			}
		}
	}
	return nil
}

func copyFile(put func(tar.Header) error, w io.Writer, tree *os.Root, p, name string) error {
	file, err := tree.Open(p)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	// The size is read from the open file, so that one that is replaced in
	// between cannot make the archive disagree with itself.
	info, err := file.Stat()
	if err != nil {
		return err
	}
	mode := int64(info.Mode().Perm())
	if runtime.GOOS == "windows" {
		// Windows has no executable bit. Docker sends every file this way from
		// there too, so that a script can still be run.
		mode = 0o755
	}
	if err := put(tar.Header{Name: name, Size: info.Size(), Mode: mode, Typeflag: tar.TypeReg}); err != nil {
		return err
	}
	_, err = io.CopyN(w, file, info.Size())
	return err
}
