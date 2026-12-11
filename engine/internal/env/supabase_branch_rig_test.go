package env

import (
	"context"
	_ "embed"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	supabasedb "github.com/antifailure/antifailure/engine/internal/db/supabase"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/journal"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/state"
	"github.com/antifailure/antifailure/engine/internal/testutil/fakes"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

//go:embed testdata/supabasebranch/roles.sql
var rolesSQL string

//go:embed testdata/supabasebranch/platform.sql
var platformSQL string

//go:embed testdata/supabasebranch/production_platform_rows.sql
var productionPlatformRowsSQL string

//go:embed testdata/supabasebranch/branch_rows.sql
var branchRowsSQL string

//go:embed testdata/supabasebranch/production_public.sql
var productionPublicSQL string

const supabaseFixtureEnv = "AF_SUPABASE_FIXTURE_URL"

const branchTestPassword = "branch-test-pw"

const productionRef = "prodrefprodrefprodref"

func writeAtomic(path string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".af-*")
	if err != nil {
		return fmt.Errorf("create temporary file in %s: %w", dir, err)
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write %s: %w", tmpName, err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("set permissions on %s: %w", tmpName, err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close %s: %w", tmpName, err)
	}
	if err := os.Rename(tmpName, path); err != nil {
		return fmt.Errorf("replace %s: %w", path, err)
	}
	return nil
}

func requireSupabaseFixture(t *testing.T) string {
	t.Helper()
	urlStr := os.Getenv(supabaseFixtureEnv)
	if urlStr == "" {
		msg := "AF_SUPABASE_FIXTURE_URL is not set; start a throwaway cluster with: docker run --rm -d -e POSTGRES_USER=supabase_admin -e POSTGRES_PASSWORD=test -p 55434:5432 postgres:17-alpine; URL is postgres://supabase_admin:test@127.0.0.1:55434/postgres"
		if os.Getenv("AF_REQUIRE_DATABASE") != "" {
			t.Fatalf("%s (required by AF_REQUIRE_DATABASE)", msg)
		}
		t.Skip(msg)
		return ""
	}

	conn, err := pgx.Connect(t.Context(), urlStr)
	require.NoError(t, err, "AF_SUPABASE_FIXTURE_URL must point at a throwaway cluster dedicated to this test because the test creates cluster wide roles")
	defer func() { _ = conn.Close(context.Background()) }()

	var currentUser string
	err = conn.QueryRow(t.Context(), "SELECT current_user").Scan(&currentUser)
	require.NoError(t, err)
	require.Equal(t, "supabase_admin", currentUser, "AF_SUPABASE_FIXTURE_URL must connect as supabase_admin")

	var isSuperuser bool
	err = conn.QueryRow(t.Context(), "SELECT rolsuper FROM pg_roles WHERE rolname = current_user").Scan(&isSuperuser)
	require.NoError(t, err)
	require.True(t, isSuperuser, "AF_SUPABASE_FIXTURE_URL must connect as a superuser because the test creates cluster wide roles")

	return urlStr
}

type branchRig struct {
	t         *testing.T
	adminURL  string
	prodURL   string
	branchURL string
	prodDB    string
	branchDB  string
	api       *fakes.SupabaseAPI
	prov      *supabasedb.Provider
	o         *Orchestrator
	s         *session
	root      string
	progress  *[]string
}

type rigOptions struct {
	ListStatuses      []string
	ExtraBranchSQL    string
	DefaultBranchName string
}

type fastClock struct {
	clock.Real
}

func (fastClock) Sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	if d > 3*time.Millisecond {
		d = 3 * time.Millisecond
	}
	return clock.Real{}.Sleep(ctx, d)
}

func newBranchRig(t *testing.T, opts rigOptions) *branchRig {
	t.Helper()
	ctx := t.Context()

	adminURL := requireSupabaseFixture(t)
	if adminURL == "" {
		return nil
	}

	u, err := url.Parse(adminURL)
	require.NoError(t, err)
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "5432"
	}

	rolesScript := rolesSQL
	rolesScript = strings.ReplaceAll(rolesScript, "{{POSTGRES_PASSWORD}}", branchTestPassword)

	conn, err := pgx.Connect(ctx, adminURL)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, rolesScript)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, `GRANT supabase_auth_admin, supabase_storage_admin, supabase_functions_admin TO supabase_admin`)
	require.NoError(t, err)
	_ = conn.Close(ctx)

	prodDB := "afsb_" + strconv.FormatInt(time.Now().UnixNano(), 10) + "_prod"
	branchDB := "afsb_" + strconv.FormatInt(time.Now().UnixNano()+1, 10) + "_branch"

	conn, err = pgx.Connect(ctx, adminURL)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "CREATE DATABASE "+prodDB+" OWNER postgres")
	require.NoError(t, err)
	_, err = conn.Exec(ctx, "CREATE DATABASE "+branchDB+" OWNER postgres")
	require.NoError(t, err)
	_ = conn.Close(ctx)

	t.Cleanup(func() {
		cleanupCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		cleanupConn, err := pgx.Connect(cleanupCtx, adminURL)
		if err != nil {
			return
		}
		_, _ = cleanupConn.Exec(cleanupCtx, "DROP DATABASE IF EXISTS "+prodDB+" WITH (FORCE)")
		_, _ = cleanupConn.Exec(cleanupCtx, "DROP DATABASE IF EXISTS "+branchDB+" WITH (FORCE)")
		_ = cleanupConn.Close(cleanupCtx)
	})

	prodAdminURL := "postgres://supabase_admin:test@" + host + ":" + port + "/" + prodDB + "?sslmode=disable"
	branchAdminURL := "postgres://supabase_admin:test@" + host + ":" + port + "/" + branchDB + "?sslmode=disable"
	prodURL := "postgres://postgres:" + branchTestPassword + "@" + host + ":" + port + "/" + prodDB + "?sslmode=disable"
	branchURL := "postgres://postgres:" + branchTestPassword + "@" + host + ":" + port + "/" + branchDB + "?sslmode=disable"

	conn, err = pgx.Connect(ctx, prodAdminURL)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, platformSQL+productionPlatformRowsSQL+productionPublicSQL)
	require.NoError(t, err)
	_ = conn.Close(ctx)

	branchScript := platformSQL + branchRowsSQL
	if opts.ExtraBranchSQL != "" {
		branchScript += opts.ExtraBranchSQL
	}
	conn, err = pgx.Connect(ctx, branchAdminURL)
	require.NoError(t, err)
	_, err = conn.Exec(ctx, branchScript)
	require.NoError(t, err)
	_ = conn.Close(ctx)

	listStatuses := opts.ListStatuses
	if listStatuses == nil {
		listStatuses = []string{
			"CREATING_PROJECT",
			"RUNNING_MIGRATIONS",
			"FUNCTIONS_DEPLOYED",
			"FUNCTIONS_DEPLOYED",
			"MIGRATIONS_FAILED",
		}
	}

	defaultBranchName := opts.DefaultBranchName
	if defaultBranchName == "" {
		defaultBranchName = "main"
	}

	api := fakes.NewSupabaseAPI(t, fakes.SupabaseAPIOptions{
		ProductionRef:     productionRef,
		DefaultBranchID:   "default-main-id",
		DefaultBranchName: defaultBranchName,
		DBHost:            "db.branch.supabase.co",
		DBPort:            5432,
		DBUser:            "postgres",
		DBPass:            "postgres",
		PostgresVersion:   "17.6.1.054",
		ListStatuses:      listStatuses,
	})

	prov, err := supabasedb.New(supabasedb.Options{
		Token:        secrets.New("sbp_fake"),
		ProjectRef:   productionRef,
		BaseURL:      api.URL(),
		Clock:        fastClock{},
		Version:      17,
		PollInterval: 5 * time.Millisecond,
		PollTimeout:  60 * time.Second,
		ConnOverride: func(d supabasedb.Detail) secrets.Value {
			return secrets.New(branchURL)
		},
	})
	require.NoError(t, err)

	root := t.TempDir()
	var progress []string

	o, err := New(Options{
		Root: root,
		Manifest: &schema.Manifest{
			Name: "app",
			Database: &schema.Database{
				Provider:     schema.DBSupabase,
				Project:      productionRef,
				SourceURLEnv: "PRODUCTION_DATABASE_URL",
				MaskingRules: "masking.yaml",
				Version:      17,
			},
		},
		Branch:   "main",
		Clock:    fastClock{},
		Redactor: redact.New(),
		Getenv: func(k string) string {
			if k == MaskingKeyEnv {
				return "a-project-key-long-enough-to-be-accepted"
			}
			if k == "PRODUCTION_DATABASE_URL" {
				return prodURL
			}
			return ""
		},
		Progress: func(line string) {
			progress = append(progress, line)
		},
	})
	require.NoError(t, err)

	st, err := state.Open(ctx, root)
	require.NoError(t, err)
	bus := events.NewBus(fastClock{})
	s := &session{
		db:      st,
		bus:     bus,
		dbProv:  prov,
		journal: journal.New(st, fastClock{}, bus),
	}

	t.Cleanup(func() {
		_ = st.Close()
		_ = bus.Close()
	})

	return &branchRig{
		t:         t,
		adminURL:  adminURL,
		prodURL:   prodURL,
		branchURL: branchURL,
		prodDB:    prodDB,
		branchDB:  branchDB,
		api:       api,
		prov:      prov,
		o:         o,
		s:         s,
		root:      root,
		progress:  &progress,
	}
}

func (r *branchRig) Refresh(ctx context.Context) (*GoldenResult, error) {
	return r.o.refreshWithin(ctx, r.s)
}

func (r *branchRig) Query(dbName, sqlQuery string, args ...any) [][]any {
	var dbURL string
	switch dbName {
	case "prod":
		dbURL = r.prodURL
	case "branch":
		dbURL = r.branchURL
	default:
		r.t.Fatalf("unknown db name %q", dbName)
	}
	conn, err := pgx.Connect(r.t.Context(), dbURL)
	require.NoError(r.t, err)
	defer func() { _ = conn.Close(context.Background()) }()

	rows, err := conn.Query(r.t.Context(), sqlQuery, args...)
	require.NoError(r.t, err)
	defer rows.Close()

	var out [][]any
	for rows.Next() {
		vals, err := rows.Values()
		require.NoError(r.t, err)
		out = append(out, vals)
	}
	require.NoError(r.t, rows.Err())
	return out
}

func (r *branchRig) CandidateURL() string {
	return r.branchURL
}

func (r *branchRig) WriteMaskingRules(overrides []masking.Rule) {
	r.WriteMaskingRulesWithout(nil, overrides)
}

func (r *branchRig) WriteMaskingRulesWithout(tables []string, overrides []masking.Rule) {
	ctx := r.t.Context()
	res, err := r.o.MaskDraft(ctx)
	require.NoError(r.t, err)

	rules := masking.DraftRules(res.Tables, res.Assignments)

	dropTables := make(map[string]bool)
	for _, tbl := range tables {
		dropTables[tbl] = true
	}

	overrideKeys := make(map[string]bool)
	for _, ov := range overrides {
		key := ov.Table + "." + ov.Column
		overrideKeys[key] = true
	}

	filtered := make([]masking.Rule, 0, len(rules))
	for _, rule := range rules {
		key := rule.Table + "." + rule.Column
		if overrideKeys[key] {
			continue
		}
		if dropTables[rule.Table] {
			continue
		}
		filtered = append(filtered, rule)
	}

	rules = append(filtered, overrides...)

	columns := 0
	for _, t := range res.Tables {
		columns += len(t.Columns)
	}
	body := masking.RulesFile(rules, res.Source, len(res.Tables), columns)

	path := r.o.MaskingRulesPath()
	require.NoError(r.t, os.MkdirAll(filepath.Dir(path), 0o755))
	require.NoError(r.t, writeAtomic(path, []byte(body), 0o644))
}

func (r *branchRig) CanaryHits(token string) []string {
	return r.canaryHitsInternal(token, r.CandidateURL())
}

func (r *branchRig) canaryHitsInternal(token, dbURL string) []string {
	ctx := r.t.Context()
	conn, err := pgx.Connect(ctx, dbURL)
	require.NoError(r.t, err)
	defer func() { _ = conn.Close(context.Background()) }()

	rows, err := conn.Query(ctx, `
		SELECT n.nspname, c.relname
		FROM pg_class c
		JOIN pg_namespace n ON n.oid = c.relnamespace
		WHERE c.relkind IN ('r','p')
		  AND n.nspname NOT IN ('pg_catalog','information_schema','pg_toast')
	`)
	require.NoError(r.t, err)
	defer rows.Close()

	type tableInfo struct {
		schema string
		name   string
	}
	var tables []tableInfo
	for rows.Next() {
		var schema, name string
		require.NoError(r.t, rows.Scan(&schema, &name))
		tables = append(tables, tableInfo{schema: schema, name: name})
	}
	require.NoError(r.t, rows.Err())

	var hits []string
	for _, t := range tables {
		qualified := pgx.Identifier{t.schema, t.name}.Sanitize()
		var count int64
		err := conn.QueryRow(ctx, "SELECT count(*) FROM "+qualified+" t WHERE t::text ILIKE '%' || $1 || '%'", token).Scan(&count)
		if err != nil {
			continue
		}
		if count > 0 {
			hits = append(hits, fmt.Sprintf("%s.%s (%d rows)", t.schema, t.name, count))
		}
	}

	sort.Strings(hits)
	return hits
}

func terminateRestoreOnce(r *branchRig) *atomic.Bool {
	fired := atomic.Bool{}
	stop := make(chan struct{})

	conn, err := pgx.Connect(r.t.Context(), r.adminURL)
	require.NoError(r.t, err)

	go func() {
		ticker := time.NewTicker(1 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				_ = conn.Close(context.Background())
				return
			case <-ticker.C:
				var pid int
				err := conn.QueryRow(r.t.Context(), `
					SELECT pid FROM pg_stat_activity
					WHERE datname = $1 AND application_name = 'pg_restore'
					LIMIT 1
				`, r.branchDB).Scan(&pid)
				if err == nil && pid != 0 && fired.CompareAndSwap(false, true) {
					_, _ = conn.Exec(r.t.Context(), "SELECT pg_terminate_backend($1)", pid)
				}
			}
		}
	}()

	r.t.Cleanup(func() {
		close(stop)
	})
	return &fired
}

func TestSupabaseBranchRig_BuildsTheFixture(t *testing.T) {
	r := newBranchRig(t, rigOptions{})
	if r == nil {
		return
	}
	defer func() {
		_ = r.prov.Close()
	}()

	branchMigrations := r.Query("branch", "SELECT count(*) FROM auth.schema_migrations")
	require.Len(t, branchMigrations, 1)
	require.Equal(t, int64(4), branchMigrations[0][0])

	branchUsers := r.Query("branch", "SELECT count(*) FROM auth.users")
	require.Len(t, branchUsers, 1)
	require.Equal(t, int64(0), branchUsers[0][0])

	prodUsers := r.Query("prod", "SELECT count(*) FROM auth.users")
	require.Len(t, prodUsers, 1)
	require.Equal(t, int64(5), prodUsers[0][0])

	postgresSuper := r.Query("branch", "SELECT rolsuper FROM pg_roles WHERE rolname = 'postgres'")
	require.Len(t, postgresSuper, 1)
	require.Equal(t, false, postgresSuper[0][0])

	claimFree := r.Query("branch", "SELECT 1 FROM pg_proc WHERE proname = 'claim_free' AND pronamespace = 'public'::regnamespace")
	require.Len(t, claimFree, 1)
}

func TestSupabaseBranchRig_CanaryHitsFindsProductionRows(t *testing.T) {
	r := newBranchRig(t, rigOptions{})
	if r == nil {
		return
	}
	defer func() {
		_ = r.prov.Close()
	}()

	u, err := url.Parse(r.adminURL)
	require.NoError(t, err)
	host := u.Hostname()
	port := u.Port()
	if port == "" {
		port = "5432"
	}
	prodAdminURL := "postgres://supabase_admin:test@" + host + ":" + port + "/" + r.prodDB + "?sslmode=disable"

	prodHits := r.canaryHitsInternal("canary7f3a", prodAdminURL)
	branchHits := r.canaryHitsInternal("canary7f3a", r.branchURL)

	require.Empty(t, branchHits, "branch database should have no canary hits")

	foundProfiles := false
	foundAuthUsers := false
	foundVaultSecrets := false
	for _, h := range prodHits {
		if strings.HasPrefix(h, "public.profiles (") {
			foundProfiles = true
		}
		if strings.HasPrefix(h, "auth.users (") {
			foundAuthUsers = true
		}
		if strings.HasPrefix(h, "vault.secrets (") {
			foundVaultSecrets = true
		}
	}
	require.True(t, foundProfiles, "expected public.profiles in production hits, got %v", prodHits)
	require.True(t, foundAuthUsers, "expected auth.users in production hits, got %v", prodHits)
	require.True(t, foundVaultSecrets, "expected vault.secrets in production hits, got %v", prodHits)

	canaryHits := r.CanaryHits("canary7f3a")
	require.Equal(t, r.canaryHitsInternal("canary7f3a", r.CandidateURL()), canaryHits, "CanaryHits should use candidate URL")
}
