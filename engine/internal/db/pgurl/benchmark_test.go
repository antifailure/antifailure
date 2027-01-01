package pgurl

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// Run bash benchmarks/copy.sh from the repository root for an isolated server.
// AF_BENCHMARK_ROWS accepts comma-separated row counts.
func TestBenchmarkFirstGoldenAndBranch(t *testing.T) {
	if os.Getenv("AF_BENCHMARK") == "" {
		t.Skip("skipped: set AF_BENCHMARK=1 to run the benchmark. It creates and drops " +
			"databases sized by AF_BENCHMARK_ROWS, which is slow on purpose")
	}
	admin := requirePostgres(t)
	ctx := context.Background()

	rows := []int{1000, 1000000}
	if raw := os.Getenv("AF_BENCHMARK_ROWS"); raw != "" {
		rows = nil
		for _, part := range strings.Split(raw, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(part))
			require.NoError(t, err, "AF_BENCHMARK_ROWS is a comma separated list of row counts")
			require.Positive(t, n, "each size must have at least one row")
			rows = append(rows, n)
		}
	}

	p, err := New(ctx, Options{
		AdminURL: secrets.New(admin), Variable: "AF_PGURL_ADMIN_URL", Clock: clock.New(),
	})
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Close() })

	var results []measurement
	for _, n := range rows {
		results = append(results, measureOneSize(t, p, ctx, admin, n))
	}
	writeReport(t, p, results)
}

// measurement is one row of the report.
type measurement struct {
	rows         int
	sourceBytes  int64
	goldenBytes  int64
	refresh      time.Duration
	branch       time.Duration
	secondBranch time.Duration
}

func measureOneSize(t *testing.T, p *Provider, ctx context.Context, admin string, rows int) measurement {
	t.Helper()

	// The source is a database on the same server, named outside every prefix
	// this provider owns, so the provider could not touch it even if it tried.
	// Same server on purpose: a benchmark that also measured somebody's
	// network would be measuring the network.
	source := fmt.Sprintf("af_bench_source_%d", time.Now().UnixNano())
	execAdmin(t, admin, "CREATE DATABASE "+source)
	t.Cleanup(func() { execAdmin(t, admin, "DROP DATABASE IF EXISTS "+source+" WITH (FORCE)") })

	sourceURL := p.urlFor(source).Reveal()
	execURL(t, sourceURL, `
CREATE TABLE bench_accounts (
    id         bigserial PRIMARY KEY,
    email      text NOT NULL,
    name       text NOT NULL,
    address    text NOT NULL,
    note       text NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now()
);`)
	execURL(t, sourceURL, fmt.Sprintf(`
INSERT INTO bench_accounts (email, name, address, note)
SELECT 'user' || g || '@example.test',
       'Name ' || g,
       repeat('address line ', 8) || g,
       repeat('note ', 20) || g
FROM generate_series(1, %d) g;`, rows))
	execURL(t, sourceURL, "CREATE INDEX bench_accounts_email ON bench_accounts (email)")
	execURL(t, sourceURL, "ANALYZE")

	m := measurement{rows: rows, sourceBytes: sizeOfDatabase(t, admin, source)}

	spec := provider.GoldenSpec{
		SourceURL: secrets.New(sourceURL),
		Version:   p.major,
		RulesHash: fmt.Sprintf("%08x", time.Now().UnixNano()&0xffffffff),
		Verify: func(context.Context, secrets.Value) (string, error) {
			return `{"scanner":"benchmark","findings":0}`, nil
		},
	}
	start := time.Now()
	gv, err := p.RefreshGolden(ctx, spec)
	m.refresh = time.Since(start)
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.DestroyGolden(context.Background(), gv.ID) })
	m.goldenBytes = gv.SizeBytes

	// Branch reuses a database for a repeated environment ID. Use fresh IDs
	// even when two samples have the same size, so both calls copy files.
	one := source + "_one"
	two := source + "_two"

	start = time.Now()
	b, err := p.Branch(ctx, gv.ID, one)
	m.branch = time.Since(start)
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Destroy(context.Background(), b) })

	start = time.Now()
	b2, err := p.Branch(ctx, gv.ID, two)
	m.secondBranch = time.Since(start)
	require.NoError(t, err)
	t.Cleanup(func() { _ = p.Destroy(context.Background(), b2) })

	require.NotEqual(t, b.ProviderRef, b2.ProviderRef)
	for _, branch := range []string{b.ProviderRef, b2.ProviderRef} {
		require.Equal(t, rows, countRows(t, p.urlFor(branch).Reveal()), "wrong row count in %s", branch)
	}

	// Removed here rather than at the end of the run, so that each size is
	// measured against a server this harness left as it found it.
	require.NoError(t, p.Destroy(ctx, b))
	require.NoError(t, p.Destroy(ctx, b2))
	require.NoError(t, p.DestroyGolden(ctx, gv.ID))

	t.Logf("%d rows: source %s, golden %s, first golden %s, branch %s, second branch %s",
		rows, human(m.sourceBytes), human(m.goldenBytes),
		m.refresh.Round(time.Millisecond), m.branch.Round(time.Millisecond),
		m.secondBranch.Round(time.Millisecond))
	return m
}

// writeReport writes the dated report this run produced.
func writeReport(t *testing.T, p *Provider, results []measurement) {
	t.Helper()
	dir := os.Getenv("AF_BENCHMARK_DIR")
	if dir == "" {
		_, file, _, ok := runtime.Caller(0)
		require.True(t, ok)
		dir = filepath.Join(filepath.Dir(file), "..", "..", "..", "..", "benchmarks")
	}
	require.NoError(t, os.MkdirAll(dir, 0o755))

	var b strings.Builder
	now := time.Now().UTC()
	date := now.Format("2006-01-02-150405.000000000")
	fmt.Fprintf(&b, "# Postgres copy times (pgurl)\n\n")
	fmt.Fprintf(&b, "Run on %s.\n\n", now.Format(time.RFC3339))
	fmt.Fprintf(&b, "- Machine: %s %s, %d logical CPUs, %s.\n", runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.Version())
	fmt.Fprintf(&b, "- Server: Postgres %d. Client: %s.\n", p.major, clientTools())
	fmt.Fprintf(&b, "- Load at the end: %s.\n\n", loadAverage())
	fmt.Fprintf(&b, "| Rows | Source | Template | Build template | First copy | Second copy |\n")
	fmt.Fprintf(&b, "| --- | --- | --- | --- | --- | --- |\n")
	for _, m := range results {
		fmt.Fprintf(&b, "| %s | %s | %s | %s | %s | %s |\n",
			commas(m.rows), human(m.sourceBytes), human(m.goldenBytes),
			m.refresh.Round(time.Millisecond), m.branch.Round(time.Millisecond), m.secondBranch.Round(time.Millisecond))
	}
	b.WriteString("\nAntifailure built a template with `pg_dump` and `pg_restore`, then made two separate " +
		"databases from it with `CREATE DATABASE ... TEMPLATE` on the same server. " +
		"Both copies had the expected row count. The times exclude generating the data, " +
		"checking row counts and cleanup. No masking, privacy scan or app startup ran.\n")

	path := filepath.Join(dir, date+"-pgurl.md")
	require.NoError(t, os.WriteFile(path, []byte(b.String()), 0o644))
	t.Logf("wrote %s", path)
	t.Log("\n" + b.String())
}

func sizeOfDatabase(t *testing.T, admin, name string) int64 {
	t.Helper()
	var n int64
	queryAdmin(t, admin, "SELECT pg_database_size($1)", name, &n)
	return n
}

func countRows(t *testing.T, url string) int {
	t.Helper()
	db, err := sql.Open("pgx", url)
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	var n int
	require.NoError(t, db.QueryRowContext(context.Background(),
		"SELECT count(*) FROM bench_accounts").Scan(&n))
	return n
}

func human(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.2f GiB", float64(n)/float64(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/float64(1<<20))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func TestCopyReportSizes(t *testing.T) {
	require.Equal(t, "1.0 MiB", human(1<<20))
	require.Equal(t, "1.00 GiB", human(1<<30))
}

func commas(n int) string {
	s := strconv.Itoa(n)
	var out []byte
	for i, c := range []byte(s) {
		if i > 0 && (len(s)-i)%3 == 0 {
			out = append(out, ',')
		}
		out = append(out, c)
	}
	return string(out)
}

// loadAverage is what else this machine was doing, which is the difference
// between a number and a number somebody can compare with their own.
func loadAverage() string {
	out, err := exec.Command("uptime").Output()
	if err != nil {
		return "unknown"
	}
	line := strings.TrimSpace(string(out))
	if i := strings.Index(line, "load average"); i >= 0 {
		return strings.TrimSpace(line[i:])
	}
	return line
}

// clientTools names the pg_dump this run used, so a report can say which one
// produced the number.
func clientTools() string {
	out, err := exec.Command("pg_dump", "--version").Output()
	if err != nil {
		return "unknown"
	}
	return strings.TrimSpace(string(out))
}
