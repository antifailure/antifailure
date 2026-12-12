package coverage

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// nextConfigNames are the files Next reads its configuration from. One of them
// beside an app or pages directory is evidence the directory belongs to a Next
// project even when no package.json names next.
var nextConfigNames = []string{"next.config.js", "next.config.mjs", "next.config.ts", "next.config.cjs"}

// skippedDir reports directories no scan descends into: dependency trees, and
// dot directories, which hold tooling and caches rather than the application's
// own routes.
func skippedDir(name string) bool {
	return name == "node_modules" || strings.HasPrefix(name, ".")
}

// isNextProject reports whether dir, an app or pages directory, belongs to a
// Next project. It does when the nearest package.json at or above dir, stopping
// at root, lists next in dependencies or devDependencies. It also does when a
// next.config file sits beside dir (in its parent) or in the directory of that
// package.json.
//
// The gate exists because app/ and pages/ are ordinary directory names. A
// project that uses Express with an app/ folder of its own must not have its
// files reported as routes, so every app or pages directory is gated on
// evidence that Next is actually in use.
//
// The returned notes carry problems met while reading a package.json. A file
// that cannot be parsed does not count as listing next, and the scan goes on
// to the next-config check.
func isNextProject(root, dir string) (bool, []string) {
	var notes []string
	projectDir := ""
	listsNext := false
	for d := dir; ; d = filepath.Dir(d) {
		pj := filepath.Join(d, "package.json")
		if fileExists(pj) {
			projectDir = d
			ok, note := packageListsNext(root, pj)
			if note != "" {
				notes = append(notes, note)
			}
			listsNext = ok
			break
		}
		if d == root || filepath.Dir(d) == d {
			break
		}
	}
	if listsNext {
		return true, notes
	}
	candidates := []string{filepath.Dir(dir)}
	if projectDir != "" {
		candidates = append(candidates, projectDir)
	}
	for _, c := range candidates {
		for _, name := range nextConfigNames {
			if fileExists(filepath.Join(c, name)) {
				return true, notes
			}
		}
	}
	return false, notes
}

// packageListsNext reports whether a package.json names next as a dependency or
// a development dependency. The second result is a note when the file could not
// be read or parsed; it names the file and never the error text.
func packageListsNext(root, path string) (bool, string) {
	data, err := readProjectFile(root, path, maxDocumentBytes)
	if err != nil {
		return false, readFailed(root, path)
	}
	var pj struct {
		Dependencies    map[string]json.RawMessage `json:"dependencies"`
		DevDependencies map[string]json.RawMessage `json:"devDependencies"`
	}
	if err := json.Unmarshal(data, &pj); err != nil {
		return false, relSlash(root, path) + " could not be parsed"
	}
	_, inDeps := pj.Dependencies["next"]
	_, inDev := pj.DevDependencies["next"]
	return inDeps || inDev, ""
}

// fileExists reports whether p is a regular file or a symbolic link to one.
func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}

// isDir reports whether p is a directory.
func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

// relSlash is p relative to root with forward slashes, the form every Source
// uses on every platform.
func relSlash(root, p string) string {
	rel, err := filepath.Rel(root, p)
	if err != nil {
		return filepath.ToSlash(p)
	}
	return filepath.ToSlash(rel)
}

// globEscape escapes the characters filepath.Glob treats as syntax, so a project
// root whose own path contains one of them is matched literally.
func globEscape(p string) string {
	var b strings.Builder
	for _, r := range p {
		switch r {
		case '*', '?', '[', '\\':
			b.WriteRune('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}
