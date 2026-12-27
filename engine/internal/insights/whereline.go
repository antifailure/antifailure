package insights

import (
	"io/fs"
	"path"
	"slices"
	"strings"
	"unicode"
)

// Which line of the project a statement came from.
//
// SQL is found by its own text, in a migration file or in a string of the program. Two
// places that fit equally well are no answer: a wrong line costs more than none.

const (
	sourceFiles = 20000
	sourceBytes = 1 << 20
	// allBytes is a limit for the memory of one check.
	allBytes = 64 << 20
)

var sourceTypes = []string{".sql", ".js", ".mjs", ".cjs", ".ts", ".mts", ".rb", ".py", ".php", ".go",
	".java", ".kt", ".cs", ".ex", ".exs", ".rs", ".xml", ".yml", ".yaml", ".sh"}

var notSource = []string{"node_modules", "vendor", "dist", "build", "target", "coverage", "venv", "__pycache__"}

// source is one file, and squeezed is its text without spaces.
type source struct {
	path      string
	lines     []string
	squeezed  string
	migration bool
}

// Place finds the file and the line of every wait. changed are the files of this change.
func Place(files fs.FS, waits []Wait, changed []string) {
	if files == nil || !slices.ContainsFunc(waits, func(w Wait) bool { return w.raw != "" }) {
		return
	}
	all := readSources(files)
	for n := range waits {
		w := &waits[n]
		if w.raw == "" {
			continue
		}
		// This change first, because it is what the reader looks at.
		own := slices.DeleteFunc(slices.Clone(all), func(s *source) bool { return !slices.Contains(changed, s.path) })
		for i, from := range [][]*source{own, all} {
			w.Path, w.Line = findText(from, w.raw, w.Migration)
			// A call in an old migration can look the same.
			if w.Path == "" && (i == 0 || changed == nil) {
				w.Path, w.Line = findCall(from, w.raw, w.Table)
			}
			if w.Path != "" {
				break
			}
		}
	}
}

func readSources(files fs.FS) []*source {
	var out []*source
	total := 0
	_ = fs.WalkDir(files, ".", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			if p != "." && strings.HasPrefix(d.Name(), ".") || slices.Contains(notSource, d.Name()) {
				return fs.SkipDir
			}
			return nil
		}
		if len(out) >= sourceFiles || total >= allBytes {
			return fs.SkipAll
		}
		if info, err := d.Info(); !slices.Contains(sourceTypes, path.Ext(p)) || err != nil || !d.Type().IsRegular() || info.Size() > sourceBytes {
			return nil
		}
		body, err := fs.ReadFile(files, p)
		if err != nil {
			return nil
		}
		s := &source{path: p, lines: strings.Split(string(body), "\n")}
		low := strings.ToLower(p)
		s.migration = strings.Contains(low, "migrat") || strings.Contains(low, "alembic") || strings.Contains(low, "versions/")
		var b strings.Builder
		for n := range s.lines {
			b.WriteString(s.squeezedLine(n))
		}
		s.squeezed = b.String()
		total += len(body)
		out = append(out, s)
		return nil
	})
	return out
}

// squeezedLine leaves out what Split leaves out of a statement too.
func (s *source) squeezedLine(n int) string {
	line := s.lines[n]
	if cut, _, found := strings.Cut(line, "--"); found && path.Ext(s.path) == ".sql" && !strings.Contains(cut, "'") {
		line = cut
	}
	return squeeze(line)
}

// lineAt is the line of a place in the squeezed text.
func (s *source) lineAt(at int) int {
	for n := range s.lines {
		if at -= len(s.squeezedLine(n)); at < 0 {
			return n + 1
		}
	}
	return 0
}

// find is where a whole statement stands, and not only the beginning of a longer one.
func (s *source) find(want string, from int) int {
	for {
		i := strings.Index(s.squeezed[from:], want)
		if i < 0 {
			return -1
		}
		end := from + i + len(want)
		if end == len(s.squeezed) || len(want) >= serverKeeps/2 || !isIdentByte(s.squeezed[end]) && !strings.ContainsRune("(,.", rune(s.squeezed[end])) {
			return from + i
		}
		from = end
	}
}

func squeeze(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '\\' {
			return -1
		}
		return unicode.ToLower(r)
	}, s)
}

// findText looks for the statement itself. migration is the name of the file when the
// rehearsal knows it.
func findText(from []*source, sql, migration string) (string, int) {
	want := squeeze(strings.TrimRight(strings.TrimSpace(sql), ";"))
	if len(want) < 12 {
		return "", 0
	}
	var hit *source
	line := 0
	for _, s := range from {
		i := s.find(want, 0)
		if i < 0 {
			continue
		}
		if migration != "" && (path.Base(s.path) == path.Base(migration) || path.Base(path.Dir(s.path)) == path.Base(migration)) {
			hit, line = s, i
			break
		}
		if hit != nil {
			if hit.migration == s.migration {
				return "", 0
			}
			if hit.migration {
				continue
			}
		}
		hit, line = s, i
	}
	if hit == nil {
		return "", 0
	}
	if hit.find(want, line+1) >= 0 {
		// The same words twice in one file. The file is sure and the line is not.
		return hit.path, 0
	}
	return hit.path, hit.lineAt(line)
}
