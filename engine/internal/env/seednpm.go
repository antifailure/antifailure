package env

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	slashpath "path"
	"path/filepath"
	"regexp"
	"strings"
)

var directNode = regexp.MustCompile(`^node ([a-zA-Z0-9_./-]+\.mjs)$`)
var npmDigest = regexp.MustCompile(`^sha512-[A-Za-z0-9+/]{86}==$`)

// Never borrow installed files when a package could be a copy of local code.
// For a direct Node persona command we can instead rebuild independent npm
// installs from the archived locks, without running lifecycle scripts.
func (o *Orchestrator) oldPackages(ctx context.Context, from, tree, command, bin string) error {
	if onlyDatabaseTools(command) {
		return nil
	}
	args := []string{"-liEz", copiedPackage, from, "--"}
	for _, name := range strings.Fields("package.json package-lock.json npm-shrinkwrap.json yarn.lock pnpm-lock.yaml pnpm-workspace.yaml .npmrc bun.lock") {
		args = append(args, ":(top,glob)**/"+name)
	}
	found, err := o.gitGrep(ctx, args...)
	if err != nil {
		return whyNot("git could not search the version before this change")
	}
	if found == "" {
		return o.copyDependencies(ctx, command, tree)
	}
	const local = whyNot("a package comes from a folder of this project, and a copy of it can hold code of this change")
	match := directNode.FindStringSubmatch(command)
	if match == nil || !fs.ValidPath(match[1]) || strings.HasPrefix(match[1], "-") || command != o.personaCommand() {
		return local
	}
	if top, prefix := repoLayout(o.opts.Root); top == "" || prefix != "" {
		return local
	}
	if os.Getenv("NODE_PATH") != "" || os.Getenv("NODE_OPTIONS") != "" {
		return local
	}
	if script, err := os.Lstat(filepath.Join(tree, match[1])); err != nil || !script.Mode().IsRegular() {
		return local
	}
	roots, err := o.npmRoots(ctx, tree)
	if err != nil || len(roots) == 0 {
		return local
	}
	for _, file := range strings.Split(strings.TrimSuffix(found, "\x00"), "\x00") {
		name, ok := strings.CutPrefix(file, from+":")
		root := slashpath.Dir(name)
		if !ok || root == "." {
			return local
		}
		for dir := range roots {
			if dir == root || strings.HasPrefix(dir, root+"/") || strings.HasPrefix(root, dir+"/") {
				return local
			}
		}
	}
	return o.restoreNPM(ctx, tree, bin, roots)
}

func (o *Orchestrator) npmRoots(ctx context.Context, tree string) (map[string]bool, error) {
	// Only the install locations come from this checkout. A workspace can
	// share one archived lock, but overlapping locks are ambiguous.
	out, err := o.askGit(ctx, "ls-files", "--others", "--ignored", "--exclude-standard", "--directory", "-z", "--", ".")
	if err != nil {
		return nil, err
	}
	roots := map[string]bool{}
	for _, name := range strings.Split(out, "\x00") {
		parts := strings.Split(strings.TrimSuffix(name, "/"), "/")
		switch parts[len(parts)-1] {
		case "node_modules":
			var root string
			for i := 1; i < len(parts); i++ {
				dir := strings.Join(parts[:i], "/")
				info, err := os.Lstat(filepath.Join(tree, dir))
				if !fs.ValidPath(dir) || err != nil || !info.IsDir() {
					return nil, fs.ErrInvalid
				}
				if _, err := os.Lstat(filepath.Join(tree, dir, "package-lock.json")); err == nil {
					if root != "" {
						return nil, fs.ErrInvalid
					}
					root = dir
				} else if !os.IsNotExist(err) {
					return nil, err
				}
			}
			if root == "" {
				return nil, fs.ErrInvalid
			}
			roots[root] = true
		case "vendor":
			return nil, fs.ErrInvalid
		}
	}
	return roots, nil
}

func (o *Orchestrator) restoreNPM(ctx context.Context, tree, bin string, roots map[string]bool) error {
	// Resolve npm on the remapped PATH, not from the checkout. No inherited
	// npm settings may redirect the install or enable hooks.
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + os.Getenv("HOME")}
	if cache := os.Getenv("npm_config_cache"); cache != "" {
		env = append(env, "npm_config_cache="+cache)
	}
	for root := range roots {
		dir := filepath.Join(tree, root)
		if !lockedNPM(dir) {
			return whyNot("the old persona command needs an independent npm install with a verified lock file")
		}
		cmd := exec.CommandContext(ctx, "/bin/sh", "-c", "exec npm ci --offline --ignore-scripts --no-audit --no-fund --userconfig=/dev/null")
		cmd.Dir, cmd.Env = dir, o.oldEnviron(tree, bin, env)
		if cmd.Run() != nil {
			return whyNot("the packages for the old persona command could not be restored offline")
		}
	}
	return nil
}

// A workspace link must resolve inside this archive. Everything else installed
// by npm must have a registry URL and a digest for npm to check against its cache.
func lockedNPM(dir string) bool {
	if filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink != 0 || d.Name() == "node_modules" || d.Name() == ".npmrc" || d.Name() == "npm-shrinkwrap.json" {
			return fs.ErrInvalid
		}
		return nil
	}) != nil {
		return false
	}
	var lock struct {
		LockfileVersion int
		Packages        map[string]struct {
			Resolved, Integrity string
			Link                bool
		}
	}
	body, err := os.ReadFile(filepath.Join(dir, "package-lock.json"))
	if err != nil || json.Unmarshal(body, &lock) != nil || lock.LockfileVersion != 3 {
		return false
	}
	registry := false
	for path, pkg := range lock.Packages {
		if path == "" {
			continue
		}
		if !fs.ValidPath(path) {
			return false
		}
		if pkg.Link {
			if target, ok := lock.Packages[pkg.Resolved]; !ok || target.Link || !fs.ValidPath(pkg.Resolved) || pkg.Resolved == "." {
				return false
			}
			if info, err := os.Stat(filepath.Join(dir, pkg.Resolved, "package.json")); err != nil || !info.Mode().IsRegular() {
				return false
			}
		} else if strings.Contains("/"+path, "/node_modules/") {
			if !strings.HasPrefix(pkg.Resolved, "https://registry.npmjs.org/") || !npmDigest.MatchString(pkg.Integrity) {
				return false
			}
			registry = true
		}
	}
	return registry
}
