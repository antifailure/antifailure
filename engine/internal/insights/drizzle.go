package insights

import (
	"context"
	"encoding/json"
	"io/fs"
	"path"
	"regexp"
	"strconv"

	"github.com/jackc/pgx/v5"
)

// Drizzle, whose applied migrations never matched.
//
// THE FAILURE. The table Drizzle keeps holds a hash of each file and the time
// its journal gives it. The check compared the hashes with file names, so every
// migration was new, and the first CREATE TABLE failed on a copy that already
// had it.
//
// Drizzle itself reads the newest created_at, and applies each journal entry
// whose time is later. It does not look at the hash. appliedByDrizzle does the
// same, so an edited old file is not run again here either.

type drizzleJournal struct {
	Entries []struct {
		When int64  `json:"when"`
		Tag  string `json:"tag"`
	} `json:"entries"`
}

// inJournalOrder returns the files the journal names, in its order. A file the
// journal does not name is one Drizzle never runs. A journal without entries
// leaves the files as they are, with no time on them.
//
// The second result says why the list cannot be trusted: Drizzle stops at a
// journal it cannot read and at an entry whose file is missing, and a list
// without that entry would say that nothing is pending.
func inJournalOrder(fsys fs.FS, dir string, files []Migration) ([]Migration, string) {
	name := path.Join(dir, "meta", "_journal.json")
	body, err := fs.ReadFile(fsys, name)
	if err != nil {
		return nil, name + " could not be read"
	}
	var j drizzleJournal
	if err := json.Unmarshal(body, &j); err != nil {
		return nil, name + " is not a journal Drizzle can read"
	}
	if len(j.Entries) == 0 {
		return files, ""
	}
	byTag := make(map[string]Migration, len(files))
	for _, m := range files {
		byTag[m.Version] = m
	}
	out := make([]Migration, 0, len(j.Entries))
	for _, e := range j.Entries {
		m, ok := byTag[e.Tag]
		if !ok {
			return nil, name + " names " + e.Tag + ", and there is no file " + path.Join(dir, e.Tag+".sql")
		}
		m.When = e.When
		out = append(out, m)
	}
	return out, ""
}

var (
	drizzleBlock  = regexp.MustCompile(`(?s)["']?migrations["']?\s*:\s*\{(.*?)\}`)
	drizzleTable  = regexp.MustCompile(`["']?\btable["']?\s*:\s*["'` + "`" + `]([A-Za-z0-9_]+)`)
	drizzleSchema = regexp.MustCompile(`["']?\bschema["']?\s*:\s*["'` + "`" + `]([A-Za-z0-9_]+)`)
)

// drizzleLedger is the table Drizzle writes to: its own default, or the names
// drizzle.config sets under `migrations`.
func drizzleLedger(fsys fs.FS, dir string) string {
	table, schemaName := "__drizzle_migrations", "drizzle"
	for _, name := range []string{"drizzle.config.ts", "drizzle.config.js", "drizzle.config.mjs", "drizzle.config.json"} {
		body, err := fs.ReadFile(fsys, path.Join(path.Dir(dir), name))
		if err != nil {
			continue
		}
		block := drizzleBlock.FindSubmatch(body)
		if block == nil {
			break
		}
		if m := drizzleTable.FindSubmatch(block[1]); m != nil {
			table = string(m[1])
		}
		if m := drizzleSchema.FindSubmatch(block[1]); m != nil {
			schemaName = string(m[1])
		}
		break
	}
	return schemaName + "." + table
}

func (s MigrationSet) appliedByDrizzle(ctx context.Context, conn *pgx.Conn) (map[string]bool, error) {
	ledger := s.Ledger
	if ledger == "" {
		ledger = "drizzle.__drizzle_migrations"
	}
	applied := map[string]bool{}
	var newest *int64
	err := conn.QueryRow(ctx, "SELECT max(created_at)::bigint FROM "+quoteQualified(ledger)).Scan(&newest)
	if isUndefinedTable(err) {
		return applied, nil
	}
	if err != nil {
		return nil, err
	}
	// Only the cutoff decides what runs. Hashes can explain a skip.
	known := s.digests != nil && s.readDigests(ctx, conn, "SELECT created_at::text, hash FROM "+quoteQualified(ledger)+" WHERE created_at IS NOT NULL")
	for _, m := range s.Migrations {
		if newest != nil && m.When > 0 && m.When <= *newest {
			applied[m.Version] = true
			if s.digests != nil && !known {
				s.digests[strconv.FormatInt(m.When, 10)] = ""
			}
		}
	}
	return applied, nil
}
