package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/masking"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

func TestMigrationAtStart(t *testing.T) {
	const file = "migrations/0002.sql:7"
	const nulls = `column "region" of relation "orders" contains null values`
	const unique = `duplicate key value violates unique constraint "orders_region_key"`
	const secret = "test-private-row"
	const masked = "users.bio was replaced, because no rule names it"
	exit := func(status, msg string) error {
		return aferrors.Coded(aferrors.AFRUN005, "service", "web migration",
			"code", status+"\npsql:"+file+": ERROR:  "+msg+"\nDETAIL: Key (region)=("+secret+") already exists.")
	}
	base := func(transform string) env.MigrationBase {
		return env.MigrationBase{Golden: "gv_test", Columns: []masking.Assignment{{
			Table: masking.Table{Schema: "public", Name: "orders"}, Column: masking.ColumnInfo{Name: "region"}, Transform: transform,
		}}}
	}
	plain := base("")
	failed := exit("3", nulls)
	const noExit = "did not show"
	const elsewhere = "no word about a migration"
	const unreliable = "without a reliable database result"
	for _, tc := range []struct {
		name   string
		head   error
		base   env.MigrationBase
		tried  bool
		reason string
	}{
		{"head fails and base starts", failed, base("preserve"), true, ""},
		{"both fail", failed, env.MigrationBase{Reason: "The version before this change also failed to start."}, true, "also failed"},
		{"base unavailable", failed, env.MigrationBase{}, true, "Could not start the version"},
		{"different copy", failed, env.MigrationBase{Golden: "other", Columns: plain.Columns}, true, "same masked copy"},
		{"nullify introduced nulls", failed, base("nullify"), true, "public.orders.region"},
		{"replacement kept nulls", failed, base("empty_string"), true, ""},
		{"not replaced", failed, plain, true, ""},
		{"unique kept", exit("1", unique), base("string_remap"), true, ""},
		{"unique lost", exit("1", unique), base("empty_string"), true, "may break uniqueness"},
		{"constraint absent", exit("1", unique), env.MigrationBase{Golden: "gv_test"}, true, "Could not match orders_region_key"},
		{"unknown error", exit("1", "migration refused"), plain, false, "did not identify"},
		{"build", aferrors.Coded(aferrors.AFRUN040, "detail", "build failed: "+nulls), plain, false, elsewhere},
		{"pull", aferrors.Coded(aferrors.AFRUN040, "detail", "could not pull"), plain, false, elsewhere},
		{"service exited", aferrors.Coded(aferrors.AFRUN005, "service", "web", "code", "1\nERROR: "+nulls), plain, false, elsewhere},
		{"interrupted", fmt.Errorf("%w: %w", failed, context.Canceled), plain, false, elsewhere},
		{"timeout", aferrors.Coded(aferrors.AFRUN004, "service", "web migration"), plain, false, noExit},
		{"command timed out", exit("124", nulls), plain, false, unreliable},
		{"killed", exit("137", nulls), plain, false, unreliable},
		{"disk full", exit("1", nulls+"\nNo space left on device"), plain, true, ""},
		{"tool timeout", exit("1", nulls+"\nError: timeout"), plain, true, ""},
		{"fatal after error", exit("1", nulls+" (SQLSTATE 23502)\nFATAL: connection closed"), plain, true, ""},
		{"unconfirmed", exit("1", "SQLSTATE 53100"), plain, false, "stricter"},
		{"starting", exit("1", "FATAL: database system is starting up"), plain, false, unreliable},
		{"lost connection", exit("2", nulls+"\nconnection lost"), plain, true, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			fake := func() *fakeCopy {
				f := newFakeCopy("migrations/0002.sql")
				f.m.Services[0].Migrate = "sh migrate.sh"
				f.failedStart = &env.Result{Golden: "gv_test", NewDatabase: true, Made: true}
				f.upErr, f.migrationBase, f.maskedNote = tc.head, tc.base, masked
				return f
			}
			f, local := fake(), fake()
			var printed bytes.Buffer
			e := checkEnv(t, &printed)
			e.Getenv = func(k string) string {
				if k == "CI" {
					return "true"
				}
				return ""
			}
			ci, files, err := ciReport(t, e, f)
			text, test, testErr := afTest(t, context.Background(), local, CheckOptions{})
			files["af test"], files["af ci"] = text, printed.String()
			printed.Reset()
			e.Out.Format = FormatJSON
			testJSONErr := finishTest(e, local.m, test)
			var doc testDocument
			require.NoError(t, json.Unmarshal(printed.Bytes(), &doc), printed.String())
			files["test.json"] = printed.String()
			proved := tc.reason == ""
			want, code := report.MayMergeUnknown, aferrors.ExitFailure
			if proved {
				want, code = report.MayMergeNo, aferrors.ExitCodeOf(aferrors.Coded(aferrors.AFDB031))
				files["last run"] = kept(t, e)
			}
			for _, got := range []error{err, testErr, testJSONErr} {
				require.Equal(t, code, exitOf(got))
			}
			require.Equal(t, ci.Run.Answer().Says, doc.Answer)
			if errors.Is(tc.head, context.Canceled) {
				require.NotContains(t, text, doc.Answer, "nobody asked for an answer")
			} else {
				require.Contains(t, text, doc.Answer)
			}
			require.Equal(t, code, exitOf(ciEnd(e, ci)))
			printed.Reset()
			writeReport(e, ci.Run, "", "")
			require.True(t, json.Valid(printed.Bytes()))
			require.NotContains(t, printed.String(), secret)
			require.Equal(t, tc.tried, local.didIt("migration-base"))
			require.Equal(t, tc.tried, f.didIt("migration-base"))
			if tc.tried {
				require.Equal(t, "gv_test", f.seenGolden)
				require.Less(t, slices.Index(f.calls, "up"), slices.Index(f.calls, "migration-base"))
				require.Less(t, slices.Index(f.calls, "migration-base"), slices.Index(f.calls, "down"))
			}
			for _, out := range []*checked{ci, test} {
				r := reportFor(out)
				require.Equal(t, want, r.Answer().MayMerge)
				require.Equal(t, proved, couldNotCheck(out) == nil)
				require.Equal(t, !proved, slices.Contains(out.Run.Notes, masked), "masking can be the reason until the comparison says no")
				i := slices.IndexFunc(r.Findings, func(f report.Finding) bool { return f.Rule == ruleMigrationFailed })
				if !proved {
					require.Equal(t, -1, i)
					if tc.reason == elsewhere {
						require.NotContains(t, strings.Join(r.Notes, " "), noExit)
					} else {
						require.Contains(t, strings.Join(r.Notes, " "), tc.reason)
					}
					require.NotEmpty(t, r.Stopped)
					continue
				}
				require.Empty(t, r.Stopped)
				require.Empty(t, r.Environment)
				require.NotEqual(t, -1, i)
				finding := r.Findings[i]
				require.Equal(t, report.LevelFail, finding.Level)
				require.Equal(t, file, finding.Where)
				require.Contains(t, tc.head.Error(), strings.TrimPrefix(finding.Detail, "ERROR: "))
				if strings.Contains(finding.Detail, "unique") {
					require.Contains(t, finding.Fix, "duplicate")
				} else {
					require.Contains(t, finding.Fix, "NOT NULL")
				}
			}
			for what, body := range files {
				require.NotContains(t, body, secret, what)
				if !proved {
					require.NotContains(t, body, ruleMigrationFailed, what)
					require.NotContains(t, body, "Not ready to merge", what)
					continue
				}
				require.Contains(t, body, "0002.sql", what)
				require.NotContains(t, body, "Could not tell if this is ready", what)
				require.NotContains(t, body, "af mask", what)
				require.NotContains(t, body, "because no rule names", what)
			}
			if proved {
				require.Contains(t, files["comment"], "Not ready to merge")
				require.Contains(t, files["comment"], "ERROR:")
				require.Contains(t, files["report.json"], `"answer": "not_ready"`)
				require.Contains(t, files["history of the checks"], `"result":"fail"`)
				require.Contains(t, files["history of the checks"], `"name":"migration_failed"`)
				require.Contains(t, files["history of the checks"], `"Complete":true`)
				require.NotContains(t, files["comment"], "nothing about your app was checked")
			} else if tc.reason == elsewhere {
				require.NotContains(t, files["comment"], noExit)
				require.NotContains(t, files["test.json"], noExit)
			} else {
				require.Contains(t, strings.ReplaceAll(files["comment"], `\_`, "_"), tc.reason)
				require.Contains(t, files["test.json"], tc.reason)
			}
		})
	}
}

func TestMigrationStartPolicy(t *testing.T) {
	for _, level := range []schema.PolicyLevel{"warn", "ignore"} {
		f := newFakeCopy("migrations/0002.sql")
		f.m.Policy = &schema.Policy{MigrationFailed: level, WorkflowsUnverified: "warn"}
		f.m.Services[0].Migrate = "migrate"
		f.failedStart = &env.Result{Golden: "gv_test", NewDatabase: true, Made: true}
		f.upErr = aferrors.Coded(aferrors.AFRUN005, "service", "web migration", "code", "1\n"+`PostgresError: column "region" of relation "orders" contains null values`)
		f.migrationBase = env.MigrationBase{Golden: "gv_test", Columns: []masking.Assignment{{Transform: "preserve"}}}
		out, err := afCI(t, t.Context(), f)
		require.NoError(t, err)
		require.Equal(t, report.MayMergeUnknown, out.Run.Answer().MayMerge)
		require.True(t, slices.ContainsFunc(out.Run.Findings, func(f report.Finding) bool { return f.Rule == ruleMigrationFailed && f.Level == report.Level(level) }))
	}
}

func TestMigrationStartupReport(t *testing.T) {
	const file = "migrations/0002_change.sql:1"
	const syntax = `syntax error at or near "private-row"`
	const unique = `could not create unique index "orders_email_key"`
	const note = "Two addresses that differ only in capital letters count as equal in the copy."
	const width = "value too long for type character varying(12)"
	const overflow = "numeric field overflow"
	for _, tc := range []struct {
		name, message, transform, detail string
		base, fail                       bool
	}{
		{"schema", `relation "orders" already exists`, "", "already exists", true, true},
		{"syntax", syntax, "", "syntax error", true, true},
		{"syntax without base", syntax, "", "syntax error", false, false},
		{"schema without base", `column "old" does not exist`, "", "does not exist", false, false},
		{"email key", unique, "email", note, true, true},
		{"other key", unique, "preserve", unique, true, true},
		{"length kept", width, "free_text", width, true, true},
		{"length lost", width, "email", "orders.item", true, false},
		{"numeric copied", overflow, "preserve", overflow, true, true},
		{"numeric changed", overflow, "numeric_noise", "orders.item", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			makeCopy := func() *fakeCopy {
				f := newFakeCopy("migrations/0002_change.sql")
				f.m.Services[0].Migrate = "sh migrate.sh"
				f.failedStart = &env.Result{Golden: "gv_test", NewDatabase: true, Made: true}
				f.upErr = aferrors.Coded(aferrors.AFRUN005, "service", "web migration", "code",
					"3\nNOTICE: relation \"schema_migrations\" already exists, skipping\npsql:"+file+": ERROR:  "+tc.message+"\nDETAIL: private-row")
				if tc.base {
					f.migrationBase.Golden = "gv_test"
				}
				if tc.transform != "" {
					f.migrationBase.Columns = []masking.Assignment{{Table: masking.Table{Schema: "public", Name: "orders"}, Column: masking.ColumnInfo{Name: "item", Type: "text"}, Transform: tc.transform}}
				}
				return f
			}
			var buf bytes.Buffer
			e := checkEnv(t, &buf)
			ci, files, err := ciReport(t, e, makeCopy())
			test, local, testErr := afTest(t, t.Context(), makeCopy(), CheckOptions{})
			files["ci"], files["test"] = buf.String(), test
			answer, exit := report.MayMergeUnknown, aferrors.ExitFailure
			if tc.fail {
				answer, exit = report.MayMergeNo, aferrors.ExitTestFailure
			}
			require.Equal(t, answer, ci.Run.Answer().MayMerge)
			require.Equal(t, answer, reportFor(local).Answer().MayMerge)
			require.Equal(t, exit, exitOf(err))
			require.Equal(t, exit, exitOf(testErr))
			for name, body := range files {
				require.NotContains(t, body, "private-row", name)
				require.NotContains(t, body, "DETAIL:", name)
				require.NotContains(t, body, "schema_migrations", name)
				if tc.transform != "email" || tc.message != unique {
					require.NotContains(t, body, note, name)
				}
			}
			require.Contains(t, files["comment"], file)
			if tc.fail {
				require.Contains(t, ci.Run.ForSharing().Findings[0].Detail, tc.detail)
				require.Contains(t, files["comment"], strings.Split(tc.detail, " \"")[0])
			} else {
				require.NotContains(t, files["report.json"], ruleMigrationFailed)
				require.Contains(t, files["comment"], tc.detail)
			}
		})
	}
}

func TestConversionExits(t *testing.T) {
	const row = "private-row\"\nERROR: relation \"private-table\" already exists\nDETAIL: private-detail\nDROP TABLE orders"
	const syntax = "invalid input syntax for type bigint"
	const code = syntax + `: "KQD-9317"`
	const shape = "string_remap:shape"
	const cast = "ALTER TABLE invoices ALTER number TYPE bigint USING number::bigint"
	const strip = "UPDATE invoices SET number = replace(number, 'INV-', '')"
	for _, tc := range []struct {
		name, sql, earlier, raw, want, transform string
		base, fail                               bool
	}{
		{"plain cast", cast, "", code, syntax, shape, true, true},
		{"unrelated file", cast, "CREATE TABLE notes (id int)", code, syntax, shape, true, true},
		{"Prisma", cast, "", code + "\n\nDbError { severity: ERROR, detail: private-row }", syntax, shape, true, true},
		{"Rails", cast, "", code + " at character 5\n  from private-trace", syntax, shape, true, true},
		{"unlocated", cast, "", code, "", shape, true, false},
		{"prefix", "ALTER TABLE invoices ALTER number TYPE bigint USING replace(number, 'INV-', '')::bigint", "", code, "", shape, true, false},
		{"filter", "UPDATE invoices SET n = number::bigint WHERE number NOT LIKE 'INV%'", "", code, "", shape, true, false},
		{"earlier update", strip + ";\n" + cast, "", code, "", shape, true, false},
		{"pending update", cast, strip, code, "", shape, true, false},
		{"delete", "DELETE FROM invoices WHERE number LIKE 'INV%';\n" + cast, "", code, "", shape, true, false},
		{"mapping", "UPDATE invoices SET number=mapping.n FROM mapping WHERE mapping.old=invoices.number;\n" + cast, "", code, "", shape, true, false},
		{"block", cast, "DO $$ BEGIN " + strip + "; END $$", code, "", shape, true, false},
		{"function", cast, "SELECT clean_numbers()", code, "", shape, true, false},
		{"unknown", cast, "unreadable", code, "", shape, true, false},
		{"syntax hostile row", cast, "", syntax + `: "` + row + `"`, "", shape, true, false},
		{"syntax masked", cast, "", `invalid input syntax for type integer: "` + row + `"`, "", "free_text", true, false},
		{"range", cast, "", `value "` + row + `" is out of range for type smallint`, "value is out of range for type smallint", "preserve", true, true},
		{"range masked", cast, "", `value "` + row + `" is out of range for type integer`, "", shape, true, false},
		{"no base", cast, "", `invalid input syntax for type integer: "` + row + `"`, "", "preserve", false, false},
		{"pending index", "CREATE UNIQUE INDEX by_code ON invoices(number)", "", `could not create unique index "by_code"`, "could not create unique index", "preserve", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const file = "migrations/002.sql"
			makeCopy := func() *fakeCopy {
				f := newFakeCopy(file)
				f.m.Services[0].Migrate = "sh migrate.sh"
				f.failedStart = &env.Result{Golden: "gv_test", NewDatabase: true, Made: true}
				if tc.earlier != "" {
					f.migrationSQL.Migrations = append(f.migrationSQL.Migrations, insights.Migration{Path: "migrations/001.sql", SQL: tc.earlier})
				}
				f.migrationSQL.Migrations = append(f.migrationSQL.Migrations, insights.Migration{Path: file, SQL: tc.sql})
				where := fmt.Sprintf("/app/%s:%d", file, 1+strings.Count(tc.sql, "\n"))
				prefix := "psql:" + where + ": ERROR:  "
				switch tc.name {
				case "Prisma":
					prefix = "Error: P3018\nA migration failed to apply.\nDatabase error code: 22P02\nDatabase error:\n" + where + ": ERROR: "
				case "Rails":
					prefix = where + ": ActiveRecord::StatementInvalid: PG::InvalidTextRepresentation: ERROR: "
				case "unlocated":
					prefix = "PG::InvalidTextRepresentation: ERROR: "
				case "pending index":
					prefix = "PG::UniqueViolation: ERROR: "
					f.migrationBase.Where = file + " statement 1"
				}
				f.upErr = aferrors.Coded(aferrors.AFRUN005, "service", "web migration", "code", "3\n"+prefix+tc.raw)
				if tc.base {
					f.migrationBase.Golden = "gv_test"
				}
				f.migrationBase.Columns = []masking.Assignment{{Table: masking.Table{Schema: "public", Name: "invoices"}, Column: masking.ColumnInfo{Name: "number", Type: "text"}, Transform: tc.transform}}
				return f
			}
			var printed bytes.Buffer
			e := checkEnv(t, &printed)
			ci, files, err := ciReport(t, e, makeCopy())
			text, local, testErr := afTest(t, t.Context(), makeCopy(), CheckOptions{})
			files["test"], files["ci"] = text, printed.String()
			printed.Reset()
			e.Out.Format = FormatJSON
			jsonErr := finishTest(e, makeCopy().m, local)
			require.True(t, json.Valid(printed.Bytes()))
			files["test json"] = printed.String()
			answer, exit := report.MayMergeUnknown, aferrors.ExitFailure
			if tc.fail {
				answer, exit = report.MayMergeNo, aferrors.ExitTestFailure
				files["stored result"] = kept(t, e)
				require.Contains(t, files["comment"], tc.want)
				require.Contains(t, files["report.json"], tc.want)
				require.Contains(t, files["test"], tc.want)
				require.Contains(t, files["stored result"], tc.want)
				require.Contains(t, files["comment"], file)
				if tc.name == "pending index" {
					require.Contains(t, files["comment"], "statement 1")
				}
			} else {
				require.NotContains(t, files["report.json"], ruleMigrationFailed)
				for _, out := range []*checked{ci, local} {
					require.Error(t, out.UpErr)
					raw, marshalErr := json.Marshal(ErrorDocument(out.UpErr))
					require.NoError(t, marshalErr)
					files["stored errors"] += string(raw) + out.UpErr.Error() + out.Run.Stopped
				}
			}
			require.Equal(t, answer, ci.Run.Answer().MayMerge)
			require.Equal(t, answer, reportFor(local).Answer().MayMerge)
			for _, got := range []error{err, testErr, jsonErr} {
				require.Equal(t, exit, exitOf(got))
			}
			for name, body := range files {
				require.NotContains(t, body, "KQD-9317", name)
				require.NotContains(t, body, "numbered code", name)
				require.NotContains(t, body, "numbered_code", name)
				require.NotContains(t, body, "private-", name)
				require.NotContains(t, body, "DROP TABLE", name)
				require.NotContains(t, body, "already exists", name)
			}
		})
	}
}

func TestCheckConstraintExits(t *testing.T) {
	const file = "migrations/002.sql"
	const message = `check constraint "sensible" of relation "orders" is violated by some row`
	for _, tc := range []struct {
		name, transform string
		need            insights.CheckUse
		base, fail      bool
	}{
		{"unchanged", "preserve", insights.CheckValue, true, true},
		{"kept length", "phone", insights.CheckLength, true, true},
		{"lost length", "email", insights.CheckLength, true, false},
		{"base failed", "phone", insights.CheckLength, false, false},
		{"unread expression", "preserve", 0, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			makeCopy := func() *fakeCopy {
				f := newFakeCopy(file)
				f.m.Services[0].Migrate = "sh migrate.sh"
				f.failedStart = &env.Result{Made: true, NewDatabase: true, Golden: "gv_test"}
				f.upErr = aferrors.Coded(aferrors.AFRUN005, "service", "web migration", "code", "3\npsql:"+file+":2: ERROR:  "+message+"\nDETAIL: private-row")
				if tc.base {
					f.migrationBase.Golden = "gv_test"
				}
				if tc.need != 0 {
					f.migrationBase.Check = map[string]insights.CheckUse{"phone": tc.need}
				}
				f.migrationBase.Columns = []masking.Assignment{{
					Table: masking.Table{Schema: "public", Name: "orders"}, Column: masking.ColumnInfo{Name: "phone", Type: "text"}, Transform: tc.transform,
				}}
				return f
			}
			var printed bytes.Buffer
			e := checkEnv(t, &printed)
			ci, files, ciErr := ciReport(t, e, makeCopy())
			text, local, testErr := afTest(t, t.Context(), makeCopy(), CheckOptions{})
			files["test"], files["ci"] = text, printed.String()
			printed.Reset()
			e.Out.Format = FormatJSON
			jsonErr := finishTest(e, makeCopy().m, local)
			files["test json"] = printed.String()
			require.True(t, json.Valid(printed.Bytes()))
			answer, exit := report.MayMergeUnknown, aferrors.ExitFailure
			if tc.fail {
				answer, exit = report.MayMergeNo, aferrors.ExitTestFailure
				files["saved"] = kept(t, e)
				require.Contains(t, files["comment"], file+":2")
				require.Contains(t, files["comment"], "sensible")
				require.Contains(t, files["report.json"], ruleMigrationFailed)
				require.Contains(t, files["history of the checks"], ruleMigrationFailed)
				require.Contains(t, text, message)
				require.Contains(t, local.Run.Findings[0].Fix, "Update rows")
			} else {
				require.NotContains(t, files["report.json"], ruleMigrationFailed)
				if tc.transform == "email" {
					require.Contains(t, files["comment"], "public.orders.phone")
				}
			}
			for _, err := range []error{ciErr, testErr, jsonErr} {
				require.Equal(t, exit, exitOf(err))
			}
			require.Equal(t, answer, ci.Run.Answer().MayMerge)
			require.Equal(t, answer, reportFor(local).Answer().MayMerge)
			for name, body := range files {
				require.NotContains(t, body, "private-row", name)
			}
		})
	}
}
