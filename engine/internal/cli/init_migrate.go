package cli

import (
	"fmt"
	"io/fs"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/detect"
	"github.com/antifailure/antifailure/engine/internal/migratetools"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// dropUnrunnableMigrations removes every migrate command the service's image
// cannot run, and returns one note per command it removed.
//
// Detection finds the project's migration tool from marker files, and a
// marker file says nothing about the image af builds. A Supabase project
// got `supabase db push` and a directory of numbered SQL files got a psql
// line, and neither program exists in a generated image, so af up built
// everything and failed inside a container. A manifest af init writes must not
// contain a command af up then refuses.
//
// With a production database to copy, nothing is lost by dropping it. An
// environment branches from a golden that already carries the schema, and the
// migrate command only matters for a migration newer than that golden, which af
// golden refresh brings in. Without one the database has no tables at all, and
// the note says that instead.
func dropUnrunnableMigrations(fsys fs.FS, m *schema.Manifest) []string {
	var notes []string
	without := "Each app copy makes its database from the database copy, which already has the schema. So nothing is " +
		"lost until there is a migration newer than that copy. `af golden refresh` brings those in."
	unnamed := m.Database != nil && m.Database.SourceURLEnv == "" && m.Database.Seed == ""
	if unnamed {
		without = "No production database is named yet, so each app copy starts with a database that has no tables, and " +
			"an app that needs them stops. If your project has a command of its own that makes them, write it under " +
			"migrate. Or name the database to copy under database.source_url_env and run `af golden refresh`."
	}
	for i := range m.Services {
		svc := m.Services[i]
		gaps := migratetools.Check(fsys, svc)
		if len(gaps) == 0 {
			continue
		}
		g := gaps[0]
		if script := ownMigrateScript(fsys, svc.Path); script != "" && g.Binary == "psql" && g.Generated && unnamed {
			m.Services[i].Migrate = script
			m.Services[i].CreateIfEmpty = ""
			notes = append(notes, fmt.Sprintf(
				"The migrate command of %s is the project's own script, `%s`. It makes the tables, because no production "+
					"database is named and each app copy starts empty. Keep it only if it skips the migrations that ran before. "+
					"`af up` runs it again on an app copy that is still up, and on the copy of a production database when you "+
					"name one. If it doesn't skip them, run `af down` before each `af up` until you have changed it.", g.Service, script))
			continue
		}
		m.Services[i].Migrate = ""
		m.Services[i].CreateIfEmpty = ""
		note := fmt.Sprintf(
			"No migrate command was written for %s. Detection found `%s`, but it runs %s, which %s does not contain, "+
				"so af up would refuse it before building (AF-BLD-013). %s To run the command in the app copy instead, add a "+
				"Dockerfile for %s that installs %s and put the command back under migrate.",
			g.Service, detect.ShortCommand(g.Command), g.Binary, g.Image, without, g.Service, g.Binary)
		if g.Binary == "supabase" {
			note += " The migration check still reads the SQL files under supabase/migrations."
		}
		notes = append(notes, note)
	}
	return notes
}

// wrapNote breaks one note into comment lines of at most width columns.
func wrapNote(note string, width int) []string {
	var lines []string
	line := ""
	for _, word := range strings.Fields(note) {
		if line != "" && len(line)+1+len(word) > width {
			lines = append(lines, line)
			line = word
			continue
		}
		if line == "" {
			line = word
		} else {
			line += " " + word
		}
	}
	if line != "" {
		lines = append(lines, line)
	}
	return lines
}
