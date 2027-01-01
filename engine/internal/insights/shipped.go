package insights

import (
	"cmp"
	"context"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Migrations the base branch already ships.
//
// A copy that starts empty has no history, so every migration ever merged is
// pending on it. A branch that touched one page was then warned about each of
// them. On such a copy the old migrations are applied first and only build the
// schema. What the change adds is measured on top.
//
// This is for an empty copy only. On a copy of production, a migration that is
// pending has not run there, whoever merged it, and its risk is real.

// Base is what the base branch has in the migration directory.
type Base struct {
	// SQL is the content of each .sql file, by its path from the manifest.
	SQL map[string]string
	// Unreadable says why there is no answer. Every migration is new then.
	Unreadable string
	// Production says that a production database is set. Whatever is pending on a
	// copy of it has not run there, so nothing may be left out.
	Production bool
}

// has reports whether the base ships this very file. The path says which file it
// is and the version does not: two files can carry the same one.
func (b *Base) has(m Migration) bool {
	sql, ok := b.SQL[path.Clean(m.Path)]
	return ok && strings.TrimSpace(sql) == strings.TrimSpace(m.SQL)
}

// split sorts the migrations into the ones the base ships and the rest, each in
// the order of the tool.
//
// The new ones run last, as they do in production, also when one is numbered
// before an old one. That is only safe while the base's files are all still
// there and unchanged. After an edited, renamed or deleted one, an old file can
// need a new one, so from the first new file on nothing is moved and all of it
// counts as new.
func (b *Base) split(all []Migration, exists func(string) bool) (old, fresh []Migration) {
	intact := true
	for p := range b.SQL {
		if !exists(p) {
			intact = false
		}
	}
	for _, m := range all {
		if _, known := b.SQL[path.Clean(m.Path)]; known && !b.has(m) {
			intact = false
		}
	}
	for _, m := range all {
		if b.has(m) && (intact || len(fresh) == 0) {
			old = append(old, m)
		} else {
			fresh = append(fresh, m)
		}
	}
	return old, fresh
}

// applyShipped builds the base branch's schema on an empty copy. It returns what
// the report has to say about that, or nothing when the copy is not empty.
func applyShipped(ctx context.Context, t *Target) (note string, err error) {
	if !t.Set.SQLAvailable() {
		return "", nil
	}
	empty, err := holdsNoTable(ctx, t.Conn)
	if err != nil || !empty {
		// Not known to be empty, so everything pending stays new.
		return "", nil
	}
	t.Set.startedEmpty = true
	if t.Base == nil || t.Base.Production {
		return "", nil
	}
	if t.Base.Unreadable != "" {
		return ShippedUnknown + t.Base.Unreadable, nil
	}
	old, _ := t.Base.split(t.Set.Migrations, func(p string) bool {
		_, err := fs.Stat(t.Files, p)
		return err == nil
	})
	if len(old) == 0 {
		return "", nil
	}
	t.Set.shipped = map[string]bool{}
	for _, m := range old {
		t.Set.shipped[path.Clean(m.Path)] = true
	}
	if _, err := t.Applier.Apply(ctx, t.URL, old); err != nil {
		return "", fmt.Errorf("on an empty database, already on the base branch: %w", err)
	}
	return fmt.Sprintf("%d old %s left out: the base branch already has them, and this copy started empty",
		len(old), map[bool]string{true: "migration was", false: "migrations were"}[len(old) == 1]), nil
}

// ShippedUnknown opens the note about a base nobody could read. What follows is
// git's own message, so the MCP server holds it back.
const ShippedUnknown = "every migration counts as new on this empty copy, because the base branch could not be read: "

// holdsNoTable reports whether nobody has built anything on the copy yet. The
// tables of an extension do not count.
func holdsNoTable(ctx context.Context, conn *pgx.Conn) (bool, error) {
	var found bool
	err := conn.QueryRow(ctx, `
SELECT EXISTS (
  SELECT 1 FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
  WHERE c.relkind IN ('r', 'p')
    AND n.nspname NOT IN ('pg_catalog', 'information_schema') AND n.nspname NOT LIKE 'pg\_%'
    AND NOT EXISTS (SELECT 1 FROM pg_depend d
      WHERE d.classid = 'pg_class'::regclass AND d.objid = c.oid AND d.deptype = 'e'))`).Scan(&found)
	return !found, err
}

// SharedVersion opens the note about two files with one version. The names after
// it come from the change, so the MCP server holds them back.
const SharedVersion = "two migrations have the same version: "

// sharedVersion is the number two files of this set can collide on in the
// history of the project's tool.
func (s MigrationSet) sharedVersion(m Migration) string {
	if s.Tool != ToolSQLDir {
		return m.Version
	}
	return cmp.Or(leadingDigits(m.Name), m.Name)
}

// findClashes marks each new file that carries the version of another one. The
// tool's history knows the version alone, so it would pass for the old file and
// be left out without a word.
func (t *Target) findClashes() {
	byVersion := map[string][]Migration{}
	for _, m := range t.Set.Migrations {
		v := t.Set.sharedVersion(m)
		byVersion[v] = append(byVersion[v], m)
	}
	known := t.Base != nil && t.Base.Unreadable == ""
	t.Set.clashes = map[string]string{}
	t.Set.clashesAreNew = known
	if known {
		t.Set.base = t.Base
	}
	for v, files := range byVersion {
		for i, m := range files {
			if v == "" || len(files) < 2 || known && t.Base.has(m) {
				continue
			}
			other := files[0]
			if i == 0 {
				other = files[1]
			}
			t.Set.clashes[path.Clean(m.Path)] = other.Name + " and " + m.Name + " are both " + v
		}
	}
}

// onlyByVersion reports whether the history holds this file's version and nothing
// that names the file itself.
func (s MigrationSet) onlyByVersion(m Migration, applied map[string]bool) bool {
	if s.Tool != ToolSQLDir {
		return applied[m.Version]
	}
	return numberRecorded(m, applied) && !nameRecorded(m, applied)
}

// clashNote says that two files share a version, or nothing. A plain directory
// may do that as long as its runner records names, so there it takes a history
// that holds the number.
func (s MigrationSet) clashNote(applied map[string]bool) string {
	for _, m := range s.Migrations {
		clash, ok := s.clashes[path.Clean(m.Path)]
		if ok && (s.Tool != ToolSQLDir || s.onlyByVersion(m, applied)) {
			return SharedVersion + clash + ". The project's own tool refuses one of them or skips it, " +
				"so give the new one a version of its own"
		}
	}
	return ""
}

func (t *Target) shippedFailure(err error) *Rehearsal {
	r := &Rehearsal{Tool: t.Set.Tool, Applier: t.Applier.Name(), Pending: t.Set.Pending(nil)}
	r.stop(err)
	return r
}
