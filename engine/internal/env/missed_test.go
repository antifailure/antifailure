package env

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

func TestMissedChange(t *testing.T) {
	c := checkout{t: t, root: t.TempDir()}
	c.git("init", "-q", "-b", "main")
	const old = "migrations/001.sql"
	c.write(old, "SELECT 1;")
	c.commit()
	c.git("checkout", "-qb", "work")
	c.write(old, "SELECT 2;")
	c.commit()
	c.write("billing/migrate/002.sql", "SELECT 3;")
	c.write("reports/01_sales.sql", "SELECT 4;")
	c.write("reports/02_costs.sql", "SELECT 5;")
	set := insights.Discover(os.DirFS(c.root))
	db := fidelityConn(t)
	_, err := db.Exec(t.Context(), `CREATE TABLE schema_migrations(name text,digest text); INSERT INTO schema_migrations VALUES ('001.sql',encode(sha256('SELECT 1;'::bytea),'hex'))`)
	require.NoError(t, err)
	url := db.Config().ConnString()
	watch, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer watch.Close(t.Context())
	r, err := insights.Rehearse(t.Context(), db, watch, secrets.New(url), set, &insights.SQLApplier{}, 0)
	require.NoError(t, err)
	full := insights.Full{Rehearsal: &r}
	c.orchestrator().noteMissed(t.Context(), &full, &insights.Target{Set: set})
	require.Equal(t, []insights.SkippedMigration{{Path: old, Reason: insights.AlreadyApplied}, {Path: "billing/migrate/002.sql", Reason: insights.UncheckedFile}}, full.Skipped)
	require.Contains(t, full.Explain(), "was not checked")
	require.NotContains(t, full.Explain(), "reports/")
}

func TestLastMoved(t *testing.T) {
	c := pullRequest(t)
	c.write("billing/migrations/001.sql", "SELECT 1;")
	full := insights.Full{Rehearsal: &insights.Rehearsal{Tool: insights.ToolRails, Recorded: map[string]bool{"2": true}}}
	c.orchestrator().noteMissed(t.Context(), &full, &insights.Target{Set: insights.MigrationSet{Tool: insights.ToolRails}})
	require.Empty(t, full.Skipped)
}

func TestSeparateMissing(t *testing.T) {
	c := pullRequest(t)
	c.write("drizzle/meta/_journal.json", "{")
	c.write("migrations/001.sql", "SELECT 1;")
	full := insights.Full{Missing: []string{"broken journal"}}
	c.orchestrator().noteMissed(t.Context(), &full, nil)
	require.Nil(t, full.Rehearsal)
	body, err := json.Marshal(full)
	require.NoError(t, err)
	require.NotContains(t, string(body), `"rehearsal":`)
	require.Contains(t, string(body), `"skipped":[`)
	require.Contains(t, full.Explain(), "migrations/001.sql")
	require.Contains(t, full.Explain(), "broken journal")
	require.False(t, full.Clean())
}

func TestSeparateJSON(t *testing.T) {
	c := pullRequest(t)
	c.write("billing/migrations/001.sql", "SELECT 1;")
	full := insights.Full{Rehearsal: &insights.Rehearsal{Tool: insights.ToolSQLDir, Pending: []insights.Migration{{Name: "002.sql"}}}}
	c.orchestrator().noteMissed(t.Context(), &full, &insights.Target{})
	body, err := json.Marshal(full)
	require.NoError(t, err)
	var doc struct {
		Skipped   []insights.SkippedMigration `json:"skipped"`
		Rehearsal map[string]any              `json:"rehearsal"`
	}
	require.NoError(t, json.Unmarshal(body, &doc))
	require.Len(t, doc.Skipped, 1)
	require.NotContains(t, doc.Rehearsal, "skipped")
	require.Contains(t, full.Explain(), "Migrations rehearsed: 1 pending")
}
