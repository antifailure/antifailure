package insights

import (
	"path"
	"strings"
)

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
