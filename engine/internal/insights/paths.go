package insights

import (
	"path"
	"strings"
)

// NoMigrations is the reason for an application with nothing to rehearse. It is
// a normal limit and never a gap, because the change touches no migration.
const NoMigrations = "No migrations were found and this change touches none, so the migration checks had nothing to test."

var migrationCode = map[string]bool{
	".cjs": true, ".cs": true, ".ex": true, ".exs": true, ".go": true, ".java": true, ".js": true, ".kt": true,
	".mjs": true, ".php": true, ".py": true, ".rb": true, ".rs": true, ".sh": true, ".sql": true, ".ts": true,
}

// TouchesMigrationCode finds a migration that no tool here recognises, such as
// a list of functions in Go. A wrong yes costs a question, a wrong no an answer.
func TouchesMigrationCode(changed []string) bool {
	for _, p := range changed {
		ext := strings.ToLower(path.Ext(p))
		if !migrationCode[ext] {
			continue
		}
		parts := strings.Split(path.Dir(p), "/")
		skipped := false
		for _, dir := range parts {
			skipped = skipped || skipForMigrations(dir)
		}
		stem := strings.ToLower(strings.TrimSuffix(path.Base(p), path.Ext(p)))
		for _, part := range append(parts, stem) {
			switch strings.ToLower(part) {
			case "migrations", "migrate", "migration":
				if !skipped {
					return true
				}
			}
		}
	}
	return false
}

// A sequence of numbered reports does not make a migration folder.
func (s MigrationSet) migrationPath(p string) bool {
	if !strings.EqualFold(path.Ext(p), ".sql") {
		return false
	}
	selected := path.Dir(p) == s.Dir && (s.Declared || s.Tool != ToolNone && s.Tool != ToolSQLDir)
	for _, dir := range strings.Split(path.Dir(p), "/") {
		if skipForMigrations(dir) {
			return false
		}
		switch dir {
		case "migrations", "migrate", "migration":
			selected = true
		}
	}
	return selected
}
