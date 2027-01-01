// Package hostshell reads commands from the manifest for the host and the image.
package hostshell

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Command uses the current environment.
func Command(ctx context.Context, script string) (*exec.Cmd, error) {
	if words := plainWords(script); words != nil {
		return exec.CommandContext(ctx, words[0], words[1:]...), nil
	}
	return shell(ctx, script)
}

func shell(ctx context.Context, script string) (*exec.Cmd, error) {
	sh, err := Find()
	if err != nil {
		return nil, err
	}
	return exec.CommandContext(ctx, sh, "-c", script), nil
}

// CommandIn uses the seed's working directory and PATH. In particular, a
// copy of an earlier release can put its own programs first on PATH.
func CommandIn(ctx context.Context, script, dir string, env []string) (*exec.Cmd, error) {
	cmd, err := seedCommand(ctx, script, dir, env)
	if err != nil {
		return nil, err
	}
	cmd.Dir, cmd.Env = dir, env
	return cmd, nil
}

func seedCommand(ctx context.Context, script, dir string, env []string) (*exec.Cmd, error) {
	words := plainWords(script)
	if words == nil || strings.ContainsAny(words[0], "/\\") {
		return Command(ctx, script)
	}
	// CommandContext would search the parent's PATH before we set Env.
	// Search each entry as a path so a relative entry uses the seed's dir.
	search, set := os.LookupEnv("PATH")
	if env != nil {
		search, set = "", false
		for _, v := range env {
			k, value, _ := strings.Cut(v, "=")
			if k == "PATH" || runtime.GOOS == "windows" && strings.EqualFold(k, "PATH") {
				search, set = value, true
			}
		}
	}
	if !set {
		// With PATH unset, sh supplies its own default search path.
		return shell(ctx, script)
	}
	entries := filepath.SplitList(search)
	if search == "" {
		entries = []string{"."}
	}
	for _, entry := range entries {
		if !filepath.IsAbs(entry) {
			entry = filepath.Join(dir, entry)
		}
		abs, err := filepath.Abs(filepath.Join(entry, words[0]))
		if err != nil {
			return nil, err
		}
		if found, err := exec.LookPath(abs); err == nil {
			cmd := exec.CommandContext(ctx, found, words[1:]...)
			cmd.Args[0] = words[0]
			return cmd, nil
		}
	}
	if runtime.GOOS == "windows" {
		// Git for Windows also supplies tools that are only on its own PATH.
		return shell(ctx, script)
	}
	return nil, &exec.Error{Name: words[0], Err: exec.ErrNotFound}
}
