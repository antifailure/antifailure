// Package nextbuild reads the rendered output shared by the class and motion checks.
package nextbuild

import (
	"io/fs"
	"iter"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Apps names every Next application in the tree, by looking for the config
// file that makes one, rather than by holding a list.
//
// A list would have the same shape as the bug this change closes: a claim
// about the repository that nothing checks. The day a third application is
// added, a list keeps the gate passing and stops it meaning anything. Reading
// the tree cannot go stale.
func Apps(root string) []string {
	entries, err := os.ReadDir(root)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		for _, name := range []string{"next.config.ts", "next.config.js", "next.config.mjs"} {
			if _, err := os.Stat(filepath.Join(root, e.Name(), name)); err == nil {
				out = append(out, e.Name())
				break
			}
		}
	}
	return out
}

// Prerendered returns every .html under dir, at any depth.
//
// This used to be three fixed globs at one, two and three path segments, which
// was correct for the site it was written against and silently wrong for
// anything deeper. The admin console nests four segments, as in
// admin/customers/users/organization, so a fixed depth list would have walked
// past the pages this gate was extended to cover and reported a clean run over
// files it never opened. A walk cannot go out of date when somebody adds a
// directory.
func Prerendered(dir string) []string {
	var out []string
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() && strings.HasSuffix(path, ".html") {
			out = append(out, path)
		}
		return nil
	})
	sort.Strings(out)
	return out
}

// ClassAttrs yields the same double-quoted values as class="([^"]*)".
func ClassAttrs(html string) iter.Seq[string] {
	return func(yield func(string) bool) {
		for {
			_, rest, ok := strings.Cut(html, `class="`)
			if !ok {
				return
			}
			value, rest, ok := strings.Cut(rest, `"`)
			if !ok || !yield(value) {
				return
			}
			html = rest
		}
	}
}

// Rel keeps the original path when it cannot be made relative.
func Rel(root, path string) string {
	if r, err := filepath.Rel(root, path); err == nil {
		return r
	}
	return path
}
