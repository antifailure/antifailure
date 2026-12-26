package insights_test

import (
	"context"
	"testing"
	"testing/fstest"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
)

func drizzleTree(config string) fstest.MapFS {
	f := func(s string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(s)} }
	return fstest.MapFS{
		"web/drizzle.config.ts": f(config),
		// The journal's order is not the order of the names, and one file is not in
		// it: Drizzle never runs that one.
		"web/drizzle/meta/_journal.json": f(`{"version":"7","dialect":"postgresql","entries":[
			{"idx":0,"version":"7","when":1700000000000,"tag":"0000_zebra","breakpoints":true},
			{"idx":1,"version":"7","when":1700000001000,"tag":"0001_more","breakpoints":true},
			{"idx":2,"version":"7","when":1700000002000,"tag":"0001_a_new","breakpoints":true}]}`),
		"web/drizzle/0000_zebra.sql": f("CREATE TABLE shop (id int);\n--> statement-breakpoint\nCREATE TABLE cart (id int);"),
		"web/drizzle/0001_more.sql":  f("ALTER TABLE shop ADD COLUMN name text;"),
		"web/drizzle/0001_a_new.sql": f("ALTER TABLE shop ADD COLUMN size text;"),
		"web/drizzle/9999_loose.sql": f("DROP TABLE shop;"),
	}
}

func names(ms []insights.Migration) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Name)
	}
	return out
}

// Production's copy has the first two. Before, all of them were new, and the
// first CREATE TABLE failed on a copy that already had the table.
func TestDrizzle_WhatTheDatabaseHasIsNotNew(t *testing.T) {
	for name, c := range map[string]struct{ config, schema, table string }{
		"its own table":        {"export default { schema: './src/schema.ts' }", "drizzle", "__drizzle_migrations"},
		"a table it was given": {"export default { schema: './x', migrations: { table: 'done', schema: 'public' } }", "public", "done"},
	} {
		t.Run(name, func(t *testing.T) {
			db, done := requireDatabase(t, "drizzle")
			defer done()
			ctx := context.Background()
			set := insights.Discover(drizzleTree(c.config))
			require.Equal(t, insights.ToolDrizzle, set.Tool)

			applied, err := set.Applied(ctx, db.conn)
			require.NoError(t, err)
			require.Equal(t, []string{"0000_zebra.sql", "0001_more.sql", "0001_a_new.sql"}, names(set.Pending(applied)),
				"a database Drizzle never touched has everything ahead of it, in the journal's order")

			_, err = db.conn.Exec(ctx, `CREATE SCHEMA IF NOT EXISTS `+c.schema+`;
CREATE TABLE `+c.schema+`.`+c.table+` (id SERIAL PRIMARY KEY, hash text NOT NULL, created_at bigint);
INSERT INTO `+c.schema+`.`+c.table+` (hash, created_at) VALUES ('h1', 1700000000000), ('h2', 1700000001000);
CREATE TABLE shop (id int, name text); CREATE TABLE cart (id int)`)
			require.NoError(t, err)

			r, err := insights.Rehearse(ctx, db.conn, db.watch, db.url, set, &insights.SQLApplier{}, insights.LargeTableRows)
			require.NoError(t, err)
			require.False(t, r.Failed, r.Error)
			require.Equal(t, []string{"0001_a_new.sql"}, names(r.Pending))
		})
	}
}

// Drizzle stops at each of these. Skipping them said that nothing was pending,
// which is a pass for a migration nobody ran.
func TestDrizzle_AJournalThatDoesNotFitItsFilesIsNotAnEmptyList(t *testing.T) {
	t.Parallel()
	for why, change := range map[string]func(fstest.MapFS){
		"names 0001_a_new": func(f fstest.MapFS) { delete(f, "web/drizzle/0001_a_new.sql") },
		"is not a journal": func(f fstest.MapFS) { f["web/drizzle/meta/_journal.json"].Data = []byte("<<<<<<< HEAD") },
	} {
		tree := drizzleTree("export default {}")
		change(tree)
		set := insights.Discover(tree)
		require.Equal(t, insights.ToolDrizzle, set.Tool)
		require.False(t, set.SQLAvailable())
		require.Contains(t, set.Reason, why)
	}
}
