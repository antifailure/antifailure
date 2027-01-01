package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/env"
	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/verify"
	"github.com/antifailure/antifailure/engine/pkg/provider"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// The JSON every verifying command prints, and the error it exits with. Four
// commands used to build the document by hand and index Findings[0] on any
// unclean report, which on a report whose only problem is a skipped column
// is an index out of range.

func codeOf(t *testing.T, err error) aferrors.Code {
	t.Helper()
	var coded *aferrors.Error
	require.True(t, errors.As(err, &coded), "%v carries no code", err)
	return coded.Code()
}

func TestVerifyJSON_CarriesTheUnreadAndUnruledColumns(t *testing.T) {
	t.Parallel()
	doc := verifyJSON(verify.Report{
		Tables: 2, Columns: 9, RowsSampled: 40, SampleSize: 2000,
		Unread: []verify.UnreadColumn{{
			Schema: "public", Table: "provider_keys", Column: "ciphertext", Type: "bytea",
			Reason: "not readable by the scanner: bytea", Ruled: true,
		}},
		Unruled: []string{"public.runs.kind"},
	})
	require.True(t, doc.Clean)
	require.Equal(t, 1, doc.UnruledCount)
	require.Equal(t, []string{"public.runs.kind"}, doc.Unruled)
	require.Len(t, doc.Unread, 1)
	require.Equal(t, "public.provider_keys", doc.Unread[0].Table)
	require.Equal(t, "bytea", doc.Unread[0].Type)
	require.True(t, doc.Unread[0].Ruled)
}

func TestVerifyFailure_AnUnreadSecretGetsItsOwnCode(t *testing.T) {
	t.Parallel()
	err := verifyFailure(verify.Report{Findings: []verify.Finding{{
		Schema: "public", Table: "sso_connection_secrets", Column: "sp_private_key",
		Detector: verify.DetectorUnreadSensitive, Example: "bytea",
	}}})
	require.Error(t, err)
	require.Equal(t, aferrors.AFMSK013, codeOf(t, err))
	require.Contains(t, err.Error(), "public.sso_connection_secrets.sp_private_key (bytea)")
}

func TestVerifyFailure_AFindingKeepsTheDetectorCode(t *testing.T) {
	t.Parallel()
	err := verifyFailure(verify.Report{Findings: []verify.Finding{{
		Schema: "public", Table: "billing_customers", Column: "stripe_customer_id",
		Detector: "provider-identifier", Example: "cus*****Hib", Rows: 12,
	}}})
	require.Equal(t, aferrors.AFMSK002, codeOf(t, err))
}

func TestVerifyFailure_ASkipAloneDoesNotPanic(t *testing.T) {
	t.Parallel()
	err := verifyFailure(verify.Report{Skipped: []string{"public.blobs.payload: permission denied"}})
	require.Equal(t, aferrors.AFMSK011, codeOf(t, err))
	require.Contains(t, err.Error(), "public.blobs.payload")
	require.NoError(t, verifyFailure(verify.Report{}))
}

func TestScanOutput(t *testing.T) {
	for _, c := range []struct {
		name string
		rep  verify.Report
		why  string
	}{
		{"no text", verify.Report{Tables: 1}, "Nothing to scan. The database copy has no text columns."},
		{"no rows", verify.Report{Tables: 1, Columns: 2}, "Nothing to scan. No rows were read from the text columns."},
		{"read", verify.Report{Tables: 1, Columns: 2, RowsSampled: 3}, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			rep := c.rep
			rep.Scanner, rep.FinishedAt = "af-verify", time.Unix(1, 0)
			var printed bytes.Buffer
			e := testEnv()
			e.Out = NewOutput(&printed, &printed)
			e.Out.Width = 140
			run := report.Run{Workflows: []report.Workflow{{Name: "open", Verdict: report.VerdictPass}}}
			run.Verification = reportScan(e, &run, rep)
			require.Empty(t, run.Notes)
			require.Nil(t, maskingFinding(run.Verification, defaultGate()))
			require.NoError(t, ciExit(run))
			require.NoError(t, verifyFailure(rep))
			doc := refreshJSON(e, &env.GoldenResult{Verified: true, Report: rep}, nil)
			require.True(t, doc.Verified)
			checkJSON := func(value any, clean, columns, rows string) {
				t.Helper()
				data, err := json.Marshal(value)
				require.NoError(t, err)
				var fields map[string]any
				require.NoError(t, json.Unmarshal(data, &fields))
				require.Equal(t, true, fields[clean])
				require.Equal(t, float64(rep.Columns), fields[columns])
				require.Equal(t, float64(rep.RowsSampled), fields[rows])
			}
			checkJSON(run.Verification, "Clean", "Columns", "RowsSampled")
			checkJSON(doc.Verify, "clean", "columns", "rows_sampled")
			check := func(got, success string) {
				t.Helper()
				if c.why == "" {
					require.Contains(t, got, success)
					require.NotContains(t, got, "Nothing to scan")
					return
				}
				require.Contains(t, got, c.why)
				require.NotContains(t, got, success)
				require.NotContains(t, got, "did not pass")
			}
			check(printed.String(), "scan passed")
			if c.why != "" {
				require.Equal(t, "  "+c.why+"\n", printed.String())
			}
			check(run.Markdown(), "passed the scan")
			for _, label := range []string{"clean", "verified"} {
				printed.Reset()
				printScan(e, rep, label)
				check(printed.String(), label)
				if c.why != "" {
					require.NotContains(t, printed.String(), SymbolOK+" ")
				}
				require.Contains(t, printed.String(), "columns copied unchanged")
			}
			raw, err := json.Marshal(verify.Attestation{Report: rep})
			require.NoError(t, err)
			g := provider.GoldenVersion{Verified: true, Attestation: string(raw)}
			state := goldenScanState(e, g.Verified, rep)
			stage := goldenState(e, &schema.Manifest{Database: &schema.Database{}}, t.TempDir(), goldenFinding{checked: true, usable: &g})
			if c.why == "" {
				require.Equal(t, "verified", state)
			} else {
				require.Equal(t, "nothing to scan", state)
				require.Contains(t, stage.detail, c.why)
			}
		})
	}
}

func TestScanRefusalsOutrankEmptyCounts(t *testing.T) {
	for _, rep := range []verify.Report{
		{Skipped: []string{"public.orders.note: permission denied"}},
		{Findings: []verify.Finding{{Table: "users", Column: "token", Detector: verify.DetectorUnreadSensitive}}},
	} {
		v, _ := verificationOf(rep)
		require.False(t, v.Clean)
		require.False(t, verifyJSON(rep).Clean)
		require.Empty(t, v.NothingToScan())
		require.Empty(t, rep.NothingToScan())
		require.NotNil(t, maskingFinding(v, defaultGate()))
		require.Error(t, verifyFailure(rep))
		require.Contains(t, (report.Run{Verification: v}).Markdown(), "did not pass the scan")
	}
}
