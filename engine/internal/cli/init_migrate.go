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
// Nothing is lost by dropping it. An environment branches from a golden that
// already carries the schema, and the migrate command only matters for a
// migration newer than that golden, which af golden refresh brings in.
func dropUnrunnableMigrations(fsys fs.FS, m *schema.Manifest) []string {
	var notes []string
	for i := range m.Services {
		svc := m.Services[i]
		gaps := migratetools.Check(fsys, svc)
		if len(gaps) == 0 {
			continue
		}
		g := gaps[0]
		m.Services[i].Migrate = ""
		m.Services[i].CreateIfEmpty = ""
		note := fmt.Sprintf(
			"No migrate command was written for %s. Detection found `%s`, but it runs %s, which %s does not contain, "+
				"so af up would refuse it before building (AF-BLD-013). Each app copy makes its database from the database copy, which "+
				"already has the schema. So nothing is lost until there is a migration newer than that copy. "+
				"`af golden refresh` brings those in. To run the command in the app copy instead, add a "+
				"Dockerfile for %s that installs %s and put the command back under migrate.",
			g.Service, detect.ShortCommand(g.Command), g.Binary, g.Image, g.Service, g.Binary)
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
