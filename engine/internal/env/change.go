package env

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/projectgit"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

// headCommit is the commit checked out now, which is what an environment is built
// from. Whoever reads the change more than once takes it first and hands it to
// every reader. A branch's name can stand for something else, and HEAD can move
// while a run is going. It is empty where there is no commit.
func (o *Orchestrator) headCommit(ctx context.Context) string {
	return o.CommitOf(ctx, "")
}

// CommitOf is headCommit for a branch that somebody names.
func (o *Orchestrator) CommitOf(ctx context.Context, name string) string {
	return change.ResolveCommit(ctx, o.opts.Root, name)
}

// ChangeOptions are the parts of a change analysis the caller decides.
type ChangeOptions struct {
	// Base is the ref this change is measured against. Empty asks the
	// checkout, which is what a pull request job wants.
	Base string
	// Head is the ref being measured, defaulting to HEAD.
	Head string
	// DiffPath reads the diff from a file instead of from git, for a system
	// that already has one and a checkout that may not have the base ref.
	DiffPath string
	// WorkingTree measures the files as they are on disk, committed or not.
	WorkingTree bool
	// Getenv is how the base ref is discovered from the job's environment.
	Getenv func(string) string
}

// Change classifies the diff between two refs against this project's manifest.
//
// It opens no session and touches no database, which is the point: this is the
// one thing the product can say about a pull request before anything is built,
// and making it depend on an environment being up would put it after the
// expense it exists to justify.
//
// The reading and the classifying both live in internal/change, so that the
// same code answers here and in the command's own path for a repository that
// has no manifest to build an orchestrator from. Two implementations of this
// would eventually disagree about what a diff touched, and the one nobody ran
// in anger would be the one that was wrong.
func (o *Orchestrator) Change(ctx context.Context, opts ChangeOptions) (*change.Profile, error) {
	return change.ForRepo(ctx, o.opts.Manifest, o.changeSource(opts))
}

// changeSource is the one place a change is described to the reader, so that
// every question asked of it is asked of the same files.
func (o *Orchestrator) changeSource(opts ChangeOptions) change.Source {
	return change.Source{
		Root:        o.opts.Root,
		Base:        opts.Base,
		Head:        opts.Head,
		DiffPath:    opts.DiffPath,
		WorkingTree: opts.WorkingTree,
		Rules:       o.opts.Manifest.Change,
		Getenv:      opts.Getenv,
		Progress:    o.progress,
	}
}

// DependencyFiles returns the dependency manifests and lockfiles that a change
// touched, each with the lines it adds, for the supply_chain family. That family
// reasons about what a dependency change ADDS: an install hook, a binary
// download, a source moved off the registry. It reads the diff, not the
// environment, so like Change it opens no session and touches no database.
//
// A file the diff deleted carries no added lines and is returned all the same,
// so a caller can tell a removed manifest from an absent one.
func (o *Orchestrator) DependencyFiles(ctx context.Context, opts ChangeOptions) ([]change.File, error) {
	return o.filesFor(ctx, change.DependencyCheck, opts)
}

// CodeFiles returns the application code, authorization code and migrations that
// a change touched, each with the lines it adds, for the static code reviewer.
//
// Service attribution is deliberately not consulted: SurfaceService is a fact
// layered onto a file that is already code by its path.
func (o *Orchestrator) CodeFiles(ctx context.Context, opts ChangeOptions) ([]change.File, error) {
	return o.filesFor(ctx, change.CodeReview, opts)
}

// ChangedFiles returns every file that a change touched, whoever reads it, with the old name
// of a renamed one as removed. The code reviewer learns from them which secrets to hide.
func (o *Orchestrator) ChangedFiles(ctx context.Context, opts ChangeOptions) ([]change.File, error) {
	files, _, _, _, err := change.Read(ctx, o.changeSource(opts))
	return change.WithRemoved(files), err
}

// filesFor are the files that r reads. ReadChange names the ones that it should
// have read and could not, from the same list.
func (o *Orchestrator) filesFor(ctx context.Context, r change.Reader, opts ChangeOptions) ([]change.File, error) {
	files, err := o.ChangedFiles(ctx, opts)
	if err != nil {
		return nil, err
	}
	var out []change.File
	for _, f := range files {
		if f.ReadBy(r) {
			out = append(out, f)
		}
	}
	return out, nil
}

// FileContent returns the head side contents of a changed path, so the static
// code reviewer can show the model the whole file as context around the lines a
// diff added rather than only the added lines. It reads the checkout with git
// and touches no environment, the same as Change and CodeFiles.
//
// A path absent at head, which a deletion or a ref with no such file produces,
// returns ok=false rather than an error: the reviewer falls back to the added
// lines alone, so a file it cannot fetch context for is reviewed narrowly, never
// dropped.
func (o *Orchestrator) FileContent(ctx context.Context, head, path string) (string, bool, error) {
	if head == change.WorkingTree {
		return change.FileOnDisk(ctx, o.opts.Root, path)
	}
	return change.FileAtRef(ctx, o.opts.Root, head, path)
}

// RepoReader returns a function that reads a file whole on either side of the
// diff that Change classifies.
func (o *Orchestrator) RepoReader(ctx context.Context, opts ChangeOptions) (func(path string, base bool) (string, bool, error), error) {
	source := o.changeSource(opts)
	disk := source.WorkingTree && source.Head == "" || source.Head == change.WorkingTree
	if disk {
		source.Head = "HEAD"
	}
	read, err := change.RepoReader(ctx, source)
	if err != nil || !disk {
		return read, err
	}
	top, err := projectgit.Output(ctx, source.Root, "rev-parse", "--show-toplevel")
	if err != nil {
		return nil, err
	}
	root := strings.TrimSuffix(string(top), "\n")
	return func(name string, base bool) (string, bool, error) {
		if base {
			return read(name, true)
		}
		return diskDependency(root, name)
	}, nil
}

// Includes are relative to the repository, even when af runs in a subfolder.
// Refuse links and special files and bound the read as for a committed blob.
func diskDependency(root, name string) (string, bool, error) {
	dir, err := os.OpenRoot(root)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = dir.Close() }()
	path := filepath.FromSlash(name)
	if !filepath.IsLocal(path) {
		return "", false, change.ErrNotAFile
	}
	for p := path; p != "."; p = filepath.Dir(p) {
		info, err := dir.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			return "", false, nil
		}
		if err != nil {
			return "", false, err
		}
		if info.Mode()&os.ModeSymlink != 0 || p == path && !info.Mode().IsRegular() {
			return "", true, change.ErrNotAFile
		}
	}
	f, err := dir.Open(path)
	if err != nil {
		return "", true, err
	}
	defer func() { _ = f.Close() }()
	const limit = 32 << 20
	body, err := io.ReadAll(io.LimitReader(f, limit+1))
	if len(body) > limit {
		return "", true, errors.New("it is larger than 32 MB")
	}
	return string(body), true, err
}

// RegisterSecrets makes every secret that the manifest names known to a redactor. It
// runs before the environment exists, so one that nobody has set is passed over:
// whoever starts the environment says that. For one that could not be looked up, or that
// is too short to be looked for, it returns a note with its name, because its value can
// stand in the code unnoticed.
func (o *Orchestrator) RegisterSecrets(ctx context.Context, known *redact.Redactor) (notes []string) {
	m := o.opts.Manifest
	if m == nil || known == nil {
		return nil
	}
	names := manifest.SecretEnvNames(m)
	for _, svc := range m.Services {
		for _, v := range svc.Env {
			if v.Name != "" && v.Value == "" {
				names = append(names, v.StoredName(svc.Name))
			}
		}
	}
	chain := o.secretChain()
	slices.Sort(names)
	for _, name := range slices.Compact(names) {
		found, _, ok, err := chain.Lookup(ctx, name)
		if err != nil {
			notes = append(notes, "the value of "+name+" could not be looked up, so it was not known when secrets "+
				"were hidden from the code reviewer's model")
			continue
		}
		if !ok {
			continue
		}
		all := true
		for _, s := range storedForms(found.Reveal()) {
			all = (s.register(known) || known.RegisterWord(s.text)) && all
		}
		if !all {
			notes = append(notes, "the value of "+name+" is too short to be looked for, so it may not have been hidden "+
				"from the code reviewer's model")
		}
	}
	return notes
}
