package env

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/samepage"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// lists is a copy that remembers what it was asked to open.
type lists struct {
	fakeDriver
	found []samepage.Visit
	err   error
	asked [][]samepage.Visit
	made  []string
}

func (l *lists) ReadPages(_ context.Context, opts PageReading) (*samepage.Side, error) {
	l.ran = append(l.ran, "pages")
	l.asked, l.made = append(l.asked, opts.Visits), append(l.made, opts.Commit)
	if l.err != nil {
		return nil, l.err
	}
	return &samepage.Side{Visits: append(opts.Visits, l.found...)}, nil
}

var twoPages = []samepage.Visit{{Address: "/"}, {Person: "ann", Address: "/orders"}}

func TestSamePages_TheBaseOpensTheListOfTheChangeBeforeAnythingElse(t *testing.T) {
	p, ctx := NewSamePages(t.Context())
	p.Hand((&lists{found: twoPages}).ReadPages(ctx, PageReading{}))
	base := &lists{}
	baseIs(ctx, "abc1234")
	require.NoError(t, drove(ctx, base, driven(), ""))
	require.Equal(t, [][]samepage.Visit{twoPages}, base.asked)
	require.Equal(t, []string{"abc1234"}, base.made)
	require.Equal(t, []string{"pages", "explore", "access", "test"}, base.ran)
	require.NotNil(t, p.Base)
}

// The base can be up before the change was read.
func TestSamePages_ABaseThatIsFirstWaits(t *testing.T) {
	p, ctx := NewSamePages(t.Context())
	base, done := &lists{}, make(chan error, 1)
	began := make(chan struct{})
	go func() { close(began); done <- drove(ctx, base, &schema.Manifest{}, "") }()
	<-began
	select {
	case <-done:
		t.Fatal("the base went on without the list")
	default:
	}
	p.Hand((&lists{found: twoPages}).ReadPages(ctx, PageReading{}))
	require.NoError(t, <-done)
	require.Equal(t, [][]samepage.Visit{twoPages}, base.asked)
}

// A run can end before the change is read. Nobody may wait for it then.
func TestSamePages_AWaitingBaseEndsWithTheRun(t *testing.T) {
	_, ctx := NewSamePages(t.Context())
	ctx, stop := context.WithCancel(ctx)
	stop()
	require.ErrorIs(t, drove(ctx, &lists{}, &schema.Manifest{}, ""), context.Canceled)
}

// What goes wrong with the pages stays with them. The base is still explored, probed and
// tested, or its calls, its queries and its crashes would be lost as well.
func TestSamePages_AFailedReadingLosesOnlyThePages(t *testing.T) {
	p, ctx := NewSamePages(t.Context())
	p.Hand((&lists{found: twoPages}).ReadPages(ctx, PageReading{}))
	base := &lists{err: os.ErrClosed}
	require.NoError(t, drove(ctx, base, driven(), ""))
	require.Equal(t, []string{"pages", "explore", "access", "test"}, base.ran)
	require.ErrorIs(t, p.BaseErr, os.ErrClosed)
	require.NoError(t, p.Err)
	require.Nil(t, p.Base)

	require.True(t, PagesOnOneSide(ctx))

	p, ctx = NewSamePages(t.Context())
	p.Hand((&lists{err: os.ErrClosed}).ReadPages(ctx, PageReading{}))
	base = &lists{}
	require.NoError(t, drove(ctx, base, driven(), ""))
	require.Equal(t, []string{"explore", "access", "test"}, base.ran, "with nothing to compare it with, the base is not read")
	require.True(t, PagesOnOneSide(ctx))

	p, ctx = NewSamePages(t.Context())
	p.Hand((&lists{found: twoPages}).ReadPages(ctx, PageReading{}))
	require.NoError(t, drove(ctx, &lists{}, driven(), ""))
	require.False(t, PagesOnOneSide(ctx))
	require.False(t, PagesOnOneSide(t.Context()))
}

func TestSamePages_NothingToOpenAsksNothingOfTheBase(t *testing.T) {
	p, ctx := NewSamePages(t.Context())
	p.Hand((&lists{}).ReadPages(ctx, PageReading{}))
	base := &lists{}
	require.NoError(t, drove(ctx, base, &schema.Manifest{}, ""))
	require.Empty(t, base.asked)
	require.NoError(t, drove(t.Context(), base, &schema.Manifest{}, ""), "a base that nobody compares pages with")
	require.Empty(t, base.asked)
}

func TestTableRows_AgainstPostgres(t *testing.T) {
	url := os.Getenv("AF_TEST_DATABASE_URL")
	if url == "" {
		if os.Getenv("AF_REQUIRE_DATABASE") != "" {
			t.Fatal("AF_REQUIRE_DATABASE is set and AF_TEST_DATABASE_URL is not")
		}
		t.Skip("skipped: AF_TEST_DATABASE_URL is not set")
	}
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer func() { _ = conn.Close(context.WithoutCancel(t.Context())) }()
	_, err = conn.Exec(t.Context(), `DROP SCHEMA IF EXISTS "af pages" CASCADE; CREATE SCHEMA "af pages";
		CREATE TABLE "af pages"."Orders" (id int, day int) PARTITION BY RANGE (day);
		CREATE TABLE "af pages".one PARTITION OF "af pages"."Orders" FOR VALUES FROM (0) TO (10);
		INSERT INTO "af pages"."Orders" SELECT n, n % 10 FROM generate_series(1, 42) n;
		CREATE TABLE "af pages".many AS SELECT n FROM generate_series(1, 100500) n;
		CREATE TABLE "af pages".none (id int)`)
	require.NoError(t, err)
	defer func() { _, _ = conn.Exec(context.WithoutCancel(t.Context()), `DROP SCHEMA "af pages" CASCADE`) }()
	got, err := tableRows(t.Context(), conn)
	require.NoError(t, err)
	mine := map[string]int64{}
	for table, n := range got {
		if len(table) > 8 && table[:8] == "af pages" {
			mine[table] = n
		}
		require.NotContains(t, table, "pg_catalog")
	}
	require.Equal(t, map[string]int64{"af pages.Orders": 42, "af pages.many": samepage.MostRows, "af pages.none": 0}, mine)
}

// The words are those of Visit in runner/src/pages/read.ts.
func TestSamePages_TheRunnerIsToldHowLongToWait(t *testing.T) {
	raw, err := json.Marshal(visitDocs([]samepage.Visit{{Person: "ann", Address: "/login", Enough: 41, WaitMs: 2700}, {Address: "/"}}))
	require.NoError(t, err)
	require.JSONEq(t, `[{"person":"ann","address":"/login","enough":41,"wait_ms":2700},{"person":"","address":"/"}]`, string(raw))
	runner, err := os.ReadFile(filepath.Join("..", "..", "..", "runner", "src", "pages", "read.ts"))
	require.NoError(t, err)
	require.Contains(t, string(runner), "readonly enough?: number; readonly wait_ms?: number }")
}
