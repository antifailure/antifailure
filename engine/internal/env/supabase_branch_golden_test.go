package env

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/db/supabase"
	"github.com/antifailure/antifailure/engine/internal/masking"
)

// supabaseDecisions returns the masking decisions for the golden refresh.
// 1. public.run_tokens.run_token -> uuid_remap (uuid column)
// 2. public.workspaces.handle -> preserve (public slugs, FK lacks ON UPDATE CASCADE)
// 3. public.workspace_members.workspace_handle -> preserve (FK to workspaces.handle, must match to keep FK valid)
// 4. storage.buckets.allowed_mime_types -> preserve (UPDATE triggers owned by supabase_storage_admin, role postgres cannot disable)
func supabaseDecisions() []masking.Rule {
	return []masking.Rule{
		{Table: "public.run_tokens", Column: "run_token", Transform: "uuid_remap", Why: "A uuid column that identifies a run; remap keeps it a valid uuid and preserves foreign keys."},
		{Table: "public.workspaces", Column: "handle", Transform: "preserve", Why: "Handles are public slugs referenced by workspace_members; the FK lacks ON UPDATE CASCADE so preserve is required."},
		{Table: "public.workspace_members", Column: "workspace_handle", Transform: "preserve", Why: "Foreign key to public.workspaces.handle; must be preserved to keep the FK valid since the parent column is preserved."},
		{Table: "storage.buckets", Column: "allowed_mime_types", Transform: "preserve", Why: "storage.buckets has UPDATE triggers owned by supabase_storage_admin that role postgres cannot disable; preserve avoids the trigger conflict."},
	}
}

const grantHooksSQL = `GRANT SELECT ON supabase_functions.hooks TO postgres;
GRANT ALL PRIVILEGES ON supabase_migrations.schema_migrations TO postgres;
GRANT ALL PRIVILEGES ON supabase_migrations.seed_files TO postgres;
GRANT ALL PRIVILEGES ON auth.schema_migrations TO postgres;
GRANT ALL PRIVILEGES ON storage.migrations TO postgres;
GRANT ALL PRIVILEGES ON realtime.schema_migrations TO postgres;
GRANT ALL PRIVILEGES ON supabase_functions.migrations TO postgres;
`

func TestSupabaseBranchGolden_PlanTimeProblemsThenFirstRunVerifies(t *testing.T) {
	ctx := t.Context()

	r := newBranchRig(t, rigOptions{ExtraBranchSQL: grantHooksSQL})
	if r == nil {
		return
	}
	defer func() {
		_ = r.prov.Close()
	}()

	// Step 1: Write a person's rule that will cause a plan problem on storage.buckets.allowed_mime_types
	r.WriteMaskingRules([]masking.Rule{
		{Table: "storage.buckets", Column: "allowed_mime_types", Transform: "nullify", Why: "a person's rule"},
	})

	// Step 2: MaskPlan should show one problem. public.run_tokens.run_token is a
	// uuid column, so the masking auto-choice picks uuid_remap for it and it is
	// no longer a question.
	plan, err := r.o.MaskPlan(ctx)
	require.NoError(t, err, "MaskPlan must not error")

	require.False(t, plan.Plan.Runnable(), "plan must not be runnable with its problems")
	problemsDesc := masking.DescribeProblems(plan.Plan.Problems)
	require.NotContains(t, problemsDesc, "public.run_tokens.run_token", "a uuid column is chosen for automatically, so it is no plan problem")
	// The handle and the key that references it are no longer questions: both
	// columns get the same keyed transform and link, and the golden refresh
	// masks them together in one transaction.
	require.NotContains(t, problemsDesc, "public.workspaces.handle", "a referenced key the refresh can mask with its child is no plan problem")
	require.NotContains(t, problemsDesc, "workspace_members_workspace_handle_fkey", "nor is the key that references it")
	require.Contains(t, problemsDesc, "storage.buckets.allowed_mime_types", "plan problems must mention allowed_mime_types")
	require.Contains(t, problemsDesc, "supabase_storage_admin", "plan problems must mention supabase_storage_admin")
	require.Len(t, plan.Plan.Problems, 1, "exactly one plan problem expected, got %d: %s", len(plan.Plan.Problems), problemsDesc)

	// Step 3: Write the supabase decisions; plan is now runnable
	r.WriteMaskingRules(supabaseDecisions())

	// Step 4: terminateRestoreOnce then Refresh
	restarted := terminateRestoreOnce(r)
	res, err := r.Refresh(ctx)
	require.NoError(t, err, "Refresh must succeed")
	require.True(t, res.Verified, "golden must be verified")
	require.NotEmpty(t, res.Version, "golden version must not be empty")
	require.True(t, restarted.Load(), "the simulated restart did not land on the restore, so the retry path was not exercised")

	// Step 5: Candidate assertions
	// 5a. No production data (canary) reached the golden
	require.Empty(t, r.CanaryHits("canary7f3a"), "production data reached the golden")

	// 5b. Ledgers are the branch's own
	branchAuthMigrations := r.Query("branch", "SELECT version FROM auth.schema_migrations ORDER BY version")
	require.Len(t, branchAuthMigrations, 4, "auth.schema_migrations must have exactly 4 branch versions")
	expectedAuthVersions := []string{"20171026211738", "20171026211808", "20171026211834", "20180103212743"}
	for i, v := range expectedAuthVersions {
		require.Equal(t, v, branchAuthMigrations[i][0], "auth.schema_migrations[%d] mismatch", i)
	}

	branchStorageMigrations := r.Query("branch", "SELECT count(*) FROM storage.migrations")
	require.Len(t, branchStorageMigrations, 1)
	require.Equal(t, int64(3), branchStorageMigrations[0][0], "storage.migrations must have 3 rows")

	branchRealtimeMigrations := r.Query("branch", "SELECT count(*) FROM realtime.schema_migrations")
	require.Len(t, branchRealtimeMigrations, 1)
	require.Equal(t, int64(3), branchRealtimeMigrations[0][0], "realtime.schema_migrations must have 3 rows")

	branchSupabaseMigrations := r.Query("branch", "SELECT version FROM supabase_migrations.schema_migrations ORDER BY version")
	require.Len(t, branchSupabaseMigrations, 2, "supabase_migrations.schema_migrations must have exactly 2 branch versions")
	expectedSupabaseVersions := []string{"20260101000000", "20260102000000"}
	for i, v := range expectedSupabaseVersions {
		require.Equal(t, v, branchSupabaseMigrations[i][0], "supabase_migrations.schema_migrations[%d] mismatch", i)
	}
	// Ensure production-only versions are absent
	prodOnlyVersions := []string{"20261230000000", "20210710035447", "20210722035447", "20210730183235", "20220329161857", "add-automatic-avif-detection-flag", "add-bucket-custom-limits"}
	for _, row := range branchSupabaseMigrations {
		for _, pv := range prodOnlyVersions {
			require.NotEqual(t, pv, row[0], "production-only version %s must not be in branch ledger", pv)
		}
	}

	// 5c. auth.users has 5 rows; eight GoTrue string columns: six have zero NULLs, two deliberate
	// (reauthentication_token, email_change_token_current) have exactly 1 NULL (the product keeps
	// a null as null by design, see emptyStringTransform in masking/transform.go); and for all
	// eight, count(*) FILTER (WHERE col <> '') is 0 (a pending change or token must not survive).
	authUsers := r.Query("branch", "SELECT count(*) FROM auth.users")
	require.Len(t, authUsers, 1)
	require.Equal(t, int64(5), authUsers[0][0], "auth.users must have 5 rows")

	goTrueCols := []string{
		"confirmation_token", "recovery_token", "email_change_token_new", "email_change",
		"email_change_token_current", "reauthentication_token", "phone_change", "phone_change_token",
	}
	deliberateNullCols := map[string]bool{
		"reauthentication_token":     true,
		"email_change_token_current": true,
	}
	for _, col := range goTrueCols {
		nullCount := r.Query("branch", "SELECT count(*) FILTER (WHERE "+col+" IS NULL) FROM auth.users")
		require.Len(t, nullCount, 1)
		expectedNulls := int64(0)
		if deliberateNullCols[col] {
			expectedNulls = 1
		}
		require.Equal(t, expectedNulls, nullCount[0][0], "auth.users.%s must have %d NULLs (GoTrue writes '' not NULL; product keeps a null as null on the two deliberate columns)", col, expectedNulls)

		nonEmptyCount := r.Query("branch", "SELECT count(*) FILTER (WHERE "+col+" <> '') FROM auth.users")
		require.Len(t, nonEmptyCount, 1)
		require.Equal(t, int64(0), nonEmptyCount[0][0], "auth.users.%s must have zero non-empty values (no pending change or token may survive)", col)
	}

	authIdentities := r.Query("branch", "SELECT count(*) FROM auth.identities")
	require.Len(t, authIdentities, 1)
	require.Equal(t, int64(5), authIdentities[0][0], "auth.identities must have 5 rows")

	// 5d. Platform tables that must not travel are empty on the candidate; storage.buckets holds only 'avatars'
	emptyTables := []string{
		"auth.sessions", "auth.refresh_tokens", "auth.audit_log_entries",
		"vault.secrets", "net._http_response", "storage.objects", "realtime.subscription",
	}
	for _, tbl := range emptyTables {
		cnt := r.Query("branch", "SELECT count(*) FROM "+tbl)
		require.Len(t, cnt, 1)
		require.Equal(t, int64(0), cnt[0][0], "%s must be empty on the candidate", tbl)
	}

	buckets := r.Query("branch", "SELECT name FROM storage.buckets ORDER BY name")
	require.Len(t, buckets, 1, "storage.buckets must hold only 'avatars'")
	require.Equal(t, "avatars", buckets[0][0], "storage.buckets must contain only the avatars bucket")

	// 5e. Application data
	// public.profiles: 5 rows, every timezone in pg_timezone_names
	profiles := r.Query("branch", "SELECT count(*) FROM public.profiles")
	require.Len(t, profiles, 1)
	require.Equal(t, int64(5), profiles[0][0], "public.profiles must have 5 rows")

	badTZ := r.Query("branch", `SELECT timezone FROM public.profiles WHERE timezone NOT IN (SELECT name FROM pg_timezone_names)`)
	require.Empty(t, badTZ, "every timezone in public.profiles must exist in pg_timezone_names")

	// public.admin_logins: 3 rows, guard trigger still present and enabled (tgenabled = 'O')
	adminLogins := r.Query("branch", "SELECT count(*) FROM public.admin_logins")
	require.Len(t, adminLogins, 1)
	require.Equal(t, int64(3), adminLogins[0][0], "public.admin_logins must have 3 rows")

	guardTrigger := r.Query("branch", `SELECT tgenabled FROM pg_trigger WHERE tgrelid = 'public.admin_logins'::regclass AND tgname = 'admin_logins_guard'`)
	require.Len(t, guardTrigger, 1, "admin_logins_guard trigger must exist")
	require.Equal(t, int32('O'), guardTrigger[0][0], "admin_logins_guard trigger must be enabled (tgenabled = 'O')")

	// public.workspace_members: 5 rows, FK to workspaces exists, every member has a parent
	wmCount := r.Query("branch", "SELECT count(*) FROM public.workspace_members")
	require.Len(t, wmCount, 1)
	require.Equal(t, int64(5), wmCount[0][0], "public.workspace_members must have 5 rows")

	fkExists := r.Query("branch", `SELECT 1 FROM information_schema.table_constraints WHERE constraint_name = 'workspace_members_workspace_handle_fkey' AND table_name = 'workspace_members'`)
	require.Len(t, fkExists, 1, "workspace_members_workspace_handle_fkey must exist")

	orphans := r.Query("branch", `SELECT count(*) FROM public.workspace_members wm LEFT JOIN public.workspaces w ON wm.workspace_handle = w.handle WHERE w.handle IS NULL`)
	require.Len(t, orphans, 1)
	require.Equal(t, int64(0), orphans[0][0], "every workspace_members row must have a parent workspace")

	// public.run_tokens: 3 rows, all uuid, none equals a production run_token
	runTokens := r.Query("branch", "SELECT run_token FROM public.run_tokens ORDER BY run_token")
	require.Len(t, runTokens, 3, "public.run_tokens must have 3 rows")

	prodRunTokens := r.Query("prod", "SELECT run_token FROM public.run_tokens ORDER BY run_token")
	require.Len(t, prodRunTokens, 3, "production public.run_tokens must have 3 rows")
	prodTokenSet := make(map[string]bool)
	for _, row := range prodRunTokens {
		prodTokenSet[toString(row[0])] = true
	}
	for _, row := range runTokens {
		tok := toString(row[0])
		// validate uuid format
		require.Regexp(t, `^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`, tok, "run_token must be a valid uuid")
		require.False(t, prodTokenSet[tok], "run_token %s must not equal a production run_token", tok)
	}

	// public.feedback: CHECK(char_length 1 to 280), no canary
	feedback := r.Query("branch", "SELECT message FROM public.feedback")
	require.Len(t, feedback, 4, "public.feedback must have 4 rows")
	for _, row := range feedback {
		msg := toString(row[0])
		require.GreaterOrEqual(t, len(msg), 1, "feedback message must satisfy CHECK length >= 1")
		require.LessOrEqual(t, len(msg), 280, "feedback message must satisfy CHECK length <= 280")
		require.NotContains(t, msg, "canary7f3a", "feedback message must not contain canary")
	}

	// partial unique index feedback_replies_message_id_key exists
	idxExists := r.Query("branch", `SELECT 1 FROM pg_indexes WHERE indexname = 'feedback_replies_message_id_key'`)
	require.Len(t, idxExists, 1, "feedback_replies_message_id_key partial unique index must exist")

	// public.claim_free() came from the branch's migration replay and production has none, so a golden that still holds it was not emptied first
	claimFree := r.Query("branch", "SELECT 1 FROM pg_proc WHERE proname = 'claim_free' AND pronamespace = 'public'::regnamespace")
	require.Empty(t, claimFree, "public.claim_free() was left behind by the branch's replay and must be emptied before the restore")

	// on_auth_user_created trigger and handle_new_user function do not exist on candidate unless production has them
	prodTrigger := r.Query("prod", `SELECT 1 FROM pg_trigger WHERE tgname = 'on_auth_user_created'`)
	prodFunc := r.Query("prod", `SELECT 1 FROM pg_proc WHERE proname = 'handle_new_user' AND pronamespace = 'public'::regnamespace`)
	candTrigger := r.Query("branch", `SELECT 1 FROM pg_trigger WHERE tgname = 'on_auth_user_created'`)
	candFunc := r.Query("branch", `SELECT 1 FROM pg_proc WHERE proname = 'handle_new_user' AND pronamespace = 'public'::regnamespace`)

	if len(prodTrigger) == 0 {
		require.Empty(t, candTrigger, "on_auth_user_created trigger must not exist on candidate because production does not have it")
	}
	if len(prodFunc) == 0 {
		require.Empty(t, candFunc, "handle_new_user function must not exist on candidate because production does not have it")
	}

	// 5f. API log assertions
	require.Empty(t, r.api.DefaultBranchWrites(), "no writes to the default branch")

	requests := r.api.Requests()
	postCreates := 0
	patchWithGolden := 0
	deletes := 0
	for _, req := range requests {
		if req.Method == "POST" && req.Path == "/projects/prodrefprodrefprodref/branches" {
			postCreates++
		}
		if req.Method == "PATCH" && contains(req.Body, supabase.PrefixGolden) {
			patchWithGolden++
		}
		if req.Method == "DELETE" {
			deletes++
		}
	}
	require.Equal(t, 1, postCreates, "exactly one POST create branch")
	require.Equal(t, 1, patchWithGolden, "exactly one PATCH naming the golden prefix in its body (publish rename)")
	require.Equal(t, 0, deletes, "no DELETE requests at all")

	rows := r.api.Rows()
	require.Len(t, rows, 2, "listing must have default row and one golden row")
	foundDefault := false
	foundGolden := false
	for _, row := range rows {
		if row.IsDefault {
			foundDefault = true
			require.Equal(t, "main", row.Name, "default row name must be 'main'")
		}
		if len(row.Name) >= len(supabase.PrefixGolden) && row.Name[:len(supabase.PrefixGolden)] == supabase.PrefixGolden {
			foundGolden = true
		}
	}
	require.True(t, foundDefault, "default row must be present with name 'main'")
	require.True(t, foundGolden, "one row with prefix %s must be present", supabase.PrefixGolden)

	// Step 6: Log progress lines count
	t.Logf("progress lines: %d", len(*r.progress))
}

func TestSupabaseBranchGolden_AServerRestartMidRestoreIsRepeated(t *testing.T) {
	ctx := t.Context()

	r := newBranchRig(t, rigOptions{ExtraBranchSQL: grantHooksSQL})
	if r == nil {
		return
	}
	defer func() {
		_ = r.prov.Close()
	}()

	r.WriteMaskingRules(supabaseDecisions())
	restarted := terminateRestoreOnce(r)
	_, err := r.Refresh(ctx)
	require.NoError(t, err, "Refresh must succeed")
	require.True(t, restarted.Load(), "restart must have fired")

	// Candidate holds the 5 profiles rows exactly once (no duplicated rows from repeated restore)
	profiles := r.Query("branch", "SELECT count(*) FROM public.profiles")
	require.Len(t, profiles, 1)
	require.Equal(t, int64(5), profiles[0][0], "public.profiles must have exactly 5 rows, no duplicates from repeated restore")

	// API requests show no DELETE
	requests := r.api.Requests()
	deletes := 0
	for _, req := range requests {
		if req.Method == "DELETE" {
			deletes++
		}
	}
	require.Equal(t, 0, deletes, "no DELETE requests after a repeated restore")
}

func TestSupabaseBranchGolden_ProductionRowsReachingAPlatformTableDuringTheCopyAreMaskedOrRefused(t *testing.T) {
	ctx := t.Context()

	extraSQL := `
SET ROLE supabase_auth_admin;
CREATE FUNCTION auth.afci_copy_leak() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO auth.audit_log_entries (instance_id, id, payload, created_at)
  VALUES (NEW.instance_id, gen_random_uuid(), json_build_object('actor_username', NEW.email, 'action', 'copied'), now());
  RETURN NEW;
END $$;
CREATE TRIGGER afci_copy_leak AFTER INSERT ON auth.users FOR EACH ROW EXECUTE FUNCTION auth.afci_copy_leak();
RESET ROLE;
` + grantHooksSQL

	r := newBranchRig(t, rigOptions{ExtraBranchSQL: extraSQL})
	if r == nil {
		return
	}
	defer func() {
		_ = r.prov.Close()
	}()

	r.WriteMaskingRules(supabaseDecisions())
	_, err := r.Refresh(ctx)

	// Log the drafted rule for auth.audit_log_entries when the bug is fixed
	maskingRulesPath := r.o.MaskingRulesPath()
	if data, readErr := os.ReadFile(maskingRulesPath); readErr == nil {
		lines := string(data)
		for _, line := range strings.Split(lines, "\n") {
			if strings.Contains(line, "auth.audit_log_entries") {
				t.Logf("drafted rule: %s", line)
			}
		}
	}

	if err != nil {
		// Fail closed: refresh refused is acceptable
		t.Logf("refresh refused (acceptable): %v", err)
		return
	}

	// If no error, the golden was verified. Must have no canary AND audit_log_entries count >= 1 only if no canary.
	canaryHits := r.CanaryHits("canary7f3a")
	require.Empty(t, canaryHits, "verified golden must have no canary hits")

	auditCount := r.Query("branch", "SELECT count(*) FROM auth.audit_log_entries")
	require.Len(t, auditCount, 1)
	count := auditCount[0][0].(int64)
	t.Logf("auth.audit_log_entries count on candidate: %d", count)
	// The copy leak trigger inserts into auth.audit_log_entries as a side effect of auth.users rows being copied.
	// Since the golden is verified, the count must be >= 1 (the leak happened) and there must be no canary.
	require.GreaterOrEqual(t, count, int64(1), "audit_log_entries must have rows from the copy leak trigger")

	// Never both a verified golden and a canary - already asserted above
}

func TestSupabaseBranchGolden_TheDefaultBranchCarryingACandidateNameIsNeverTouched(t *testing.T) {
	ctx := t.Context()

	// Shape from the 2026-12-10 incident: a sweep of candidate names must not delete or patch the default row
	r := newBranchRig(t, rigOptions{DefaultBranchName: "af-cand-gv_20261210103729850285_74234e98", ExtraBranchSQL: grantHooksSQL})
	if r == nil {
		return
	}
	defer func() {
		_ = r.prov.Close()
	}()

	r.WriteMaskingRules(supabaseDecisions())
	res, err := r.Refresh(ctx)
	require.NoError(t, err, "Refresh must succeed even when default branch name looks like a candidate")
	require.True(t, res.Verified, "golden must be verified")

	require.Empty(t, r.api.DefaultBranchWrites(), "default branch must never be written to")

	rows := r.api.Rows()
	foundDefault := false
	for _, row := range rows {
		if row.IsDefault {
			foundDefault = true
			require.Equal(t, "af-cand-gv_20261210103729850285_74234e98", row.Name, "default row name must be unchanged")
		}
	}
	require.True(t, foundDefault, "default row must still exist in the listing")
}

func TestSupabaseBranchGolden_LateMigrationsFailedAndNoRestartStillVerifies(t *testing.T) {
	ctx := t.Context()

	// ListStatuses with late MIGRATIONS_FAILED (after FUNCTIONS_DEPLOYED) and no terminate
	r := newBranchRig(t, rigOptions{
		ListStatuses: []string{
			"CREATING_PROJECT",
			"RUNNING_MIGRATIONS",
			"FUNCTIONS_DEPLOYED",
			"FUNCTIONS_DEPLOYED",
			"FUNCTIONS_DEPLOYED",
			"MIGRATIONS_FAILED",
		},
		ExtraBranchSQL: grantHooksSQL,
	})
	if r == nil {
		return
	}
	defer func() {
		_ = r.prov.Close()
	}()

	r.WriteMaskingRules(supabaseDecisions())
	res, err := r.Refresh(ctx)
	require.NoError(t, err, "Refresh must succeed despite late MIGRATIONS_FAILED")
	require.True(t, res.Verified, "golden must be verified even when migrations fail late")
}

func TestSupabaseBranchGolden_APlatformTableTheCopyWroteToIsMaskedByItsRules(t *testing.T) {
	ctx := t.Context()

	extraSQL := `
SET ROLE supabase_auth_admin;
CREATE FUNCTION auth.afci_copy_leak() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO auth.audit_log_entries (instance_id, id, payload, created_at)
  VALUES (NEW.instance_id, gen_random_uuid(), json_build_object('actor_username', NEW.email, 'action', 'copied'), now());
  RETURN NEW;
END $$;
CREATE TRIGGER afci_copy_leak AFTER INSERT ON auth.users FOR EACH ROW EXECUTE FUNCTION auth.afci_copy_leak();
RESET ROLE;
` + grantHooksSQL

	r := newBranchRig(t, rigOptions{ExtraBranchSQL: extraSQL})
	if r == nil {
		return
	}
	defer func() {
		_ = r.prov.Close()
	}()

	// Write masking rules WITHOUT any drafted rule for auth.audit_log_entries
	r.WriteMaskingRulesWithout([]string{"auth.audit_log_entries"}, supabaseDecisions())

	res, err := r.Refresh(ctx)
	require.NoError(t, err, "Refresh must succeed")
	require.True(t, res.Verified, "golden must be verified")

	// No canary must reach the golden
	require.Empty(t, r.CanaryHits("canary7f3a"), "production data reached the golden")

	// auth.audit_log_entries must have at least 1 row (the trigger wrote them)
	// and every row's payload must be empty json ('{}' or 'null')
	auditRows := r.Query("branch", "SELECT payload::text FROM auth.audit_log_entries")
	require.GreaterOrEqual(t, len(auditRows), 1, "audit_log_entries must have at least 1 row from the copy leak trigger")
	for _, row := range auditRows {
		require.Len(t, row, 1, "each row must have one column")
		payload := toString(row[0])
		require.True(t, payload == "{}" || payload == "null", "audit_log_entries payload must be empty json, got %s", payload)
	}
}

func TestSupabaseBranchGolden_ADeliberatePreserveOnAPlatformTableIsHonored(t *testing.T) {
	ctx := t.Context()

	extraSQL := `
SET ROLE supabase_auth_admin;
CREATE FUNCTION auth.afci_copy_leak() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO auth.audit_log_entries (instance_id, id, payload, created_at)
  VALUES (NEW.instance_id, gen_random_uuid(), json_build_object('actor_username', NEW.email, 'action', 'copied'), now());
  RETURN NEW;
END $$;
CREATE TRIGGER afci_copy_leak AFTER INSERT ON auth.users FOR EACH ROW EXECUTE FUNCTION auth.afci_copy_leak();
RESET ROLE;
` + grantHooksSQL

	r := newBranchRig(t, rigOptions{ExtraBranchSQL: extraSQL})
	if r == nil {
		return
	}
	defer func() {
		_ = r.prov.Close()
	}()

	// Write a deliberate user preserve rule for auth.audit_log_entries.payload
	// This simulates a person writing: "preserve audit log payloads"
	userRules := append(supabaseDecisions(), masking.Rule{
		Table:     "auth.audit_log_entries",
		Column:    "payload",
		Transform: "preserve",
		Why:       "deliberate user rule to preserve audit log payloads",
	})
	r.WriteMaskingRules(userRules)

	res, err := r.Refresh(ctx)
	require.NoError(t, err, "Refresh must succeed")
	require.True(t, res.Verified, "golden must be verified")

	// The user's deliberate preserve rule wins over the preset's empty_json
	// So the payload from the trigger leak should be preserved (not empty)
	auditRows := r.Query("branch", "SELECT payload::text FROM auth.audit_log_entries")
	require.GreaterOrEqual(t, len(auditRows), 1, "audit_log_entries must have at least 1 row from the copy leak trigger")

	// At least one row must have a non-empty payload (the user's preserve rule was honored)
	hasNonEmpty := false
	for _, row := range auditRows {
		require.Len(t, row, 1, "each row must have one column")
		payload := toString(row[0])
		if payload != "{}" && payload != "null" && payload != "" {
			hasNonEmpty = true
			break
		}
	}
	require.True(t, hasNonEmpty, "user's deliberate preserve rule must be honored; at least one payload must be non-empty")
}

// platformTableWithARowForEachUser is a table of the platform that production rows
// reach during the copy, with one column that no rule names.
func platformTableWithARowForEachUser(column, value string) string {
	return `
SET ROLE supabase_auth_admin;
CREATE TABLE auth.afci_test_unmaskable (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  ` + column + ` NOT NULL,
  created_at timestamptz DEFAULT now()
);
GRANT ALL PRIVILEGES ON auth.afci_test_unmaskable TO postgres;
CREATE FUNCTION auth.afci_copy_leak_test() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  INSERT INTO auth.afci_test_unmaskable (production_data)
  VALUES (` + value + `);
  RETURN NEW;
END $$;
CREATE TRIGGER afci_copy_leak_test AFTER INSERT ON auth.users FOR EACH ROW EXECUTE FUNCTION auth.afci_copy_leak_test();
RESET ROLE;
` + grantHooksSQL
}

// A list of numbers has no replacement, so nothing can mask it.
func TestSupabaseBranchGolden_ProductionRowsReachingAnUnmaskablePlatformTableRefuseTheRun(t *testing.T) {
	r := newBranchRig(t, rigOptions{ExtraBranchSQL: platformTableWithARowForEachUser("production_data integer[]", "ARRAY[hashtext(NEW.email)]")})
	if r == nil {
		return
	}
	defer func() { _ = r.prov.Close() }()
	r.WriteMaskingRules(supabaseDecisions())

	_, err := r.Refresh(t.Context())
	require.Error(t, err, "Refresh must refuse when production rows reach an unmaskable platform table column")

	errMsg := err.Error()
	require.Contains(t, errMsg, "auth.afci_test_unmaskable", "error must name the platform table")
	require.Contains(t, errMsg, "production rows", "error must say production rows reached the table")
	require.Contains(t, errMsg, "production_data", "error must name the unmaskable column")
}

// Text there was refused too, because text that cannot be NULL was copied. It is
// replaced now, so the run goes on, and none of the real text is left.
func TestSupabaseBranchGolden_ProductionTextReachingAPlatformTableIsReplaced(t *testing.T) {
	r := newBranchRig(t, rigOptions{ExtraBranchSQL: platformTableWithARowForEachUser("production_data text", "NEW.email")})
	if r == nil {
		return
	}
	defer func() { _ = r.prov.Close() }()
	r.WriteMaskingRules(supabaseDecisions())

	_, err := r.Refresh(t.Context())
	require.NoError(t, err)
	real := map[string]bool{}
	for _, row := range r.Query("prod", `SELECT email FROM auth.users WHERE email IS NOT NULL`) {
		real[toString(row[0])] = true
	}
	require.NotEmpty(t, real)
	kept := r.Query("branch", `SELECT production_data FROM auth.afci_test_unmaskable`)
	require.Len(t, kept, len(real), "the control: the rows did reach the table")
	for _, row := range kept {
		require.False(t, real[toString(row[0])], "a real address is in the copy")
	}
}

// contains is a simple substring check without strings.Contains to avoid import if not needed.
// (strings.Contains is used elsewhere in the file; keeping this local for clarity.)
func contains(s, substr string) bool {
	return len(s) >= len(substr) && (s == substr || len(substr) == 0 || findSubstring(s, substr))
}

func findSubstring(s, substr string) bool {
	for i := 0; i <= len(s)-len(substr); i++ {
		if s[i:i+len(substr)] == substr {
			return true
		}
	}
	return false
}

func toString(v any) string {
	switch val := v.(type) {
	case string:
		return val
	case []byte:
		return string(val)
	case [16]uint8:
		return fmt.Sprintf("%02x%02x%02x%02x-%02x%02x-%02x%02x-%02x%02x-%02x%02x%02x%02x%02x%02x",
			val[0], val[1], val[2], val[3], val[4], val[5], val[6], val[7], val[8], val[9], val[10], val[11], val[12], val[13], val[14], val[15])
	default:
		return fmt.Sprintf("%v", val)
	}
}
