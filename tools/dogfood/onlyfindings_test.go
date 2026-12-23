package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// On a pull request six kinds of finding about the interface may leave the job
// green for now, because they came and went on the same code. Nothing else may: a run that broke looked at nothing, and lost data is lost data.
func TestOnlyAFindingAboutTheInterfaceIsLetOff(t *testing.T) {
	const record = `{"steps":[{"name":"doctor","exit_code":0},{"name":"ci","exit_code":8},{"name":"oracle","exit_code":0},{"name":"scenarios","exit_code":0}],"swept":true,"events":{"env.destroyed":1},"findings":[]}`
	const report = `{"Findings":[{"Rule":"ui.layout_shift","Level":"fail"},{"Rule":"security.canary_leak.pii_in_response","Level":"warn"}],"Workflows":[{"Name":"w","Verdict":"pass"}],"Checks":[{"Name":"c","Verdict":"pass"}],"Invariants":[{"Name":"i","Held":true}]}`
	type change struct{ file, from, to, says string }
	for name, c := range map[string]change{
		"a finding about the interface":             {},
		"no report to read":                         {"dogfood-report.md", "it found something", "", "left no"},
		"a report cut short":                        {"dogfood-report.json", report, `{"a":`, "cannot be read"},
		"a report without findings":                 {"dogfood-report.json", `"Findings"`, `"Other"`, "cannot be read"},
		"no record":                                 {"dogfood-record.json", record, "", "left no"},
		"a record cut short":                        {"dogfood-record.json", record, `{"steps":[`, "cannot be read"},
		"a record of nothing":                       {"dogfood-record.json", record, `{}`, ""},
		"af crashed":                                {"dogfood-record.json", `"ci","exit_code":8`, `"ci","exit_code":2`, "did not end with a verdict"},
		"af was killed":                             {"dogfood-record.json", `"ci","exit_code":8`, `"ci","exit_code":-1`, "did not end with a verdict"},
		"red with every step passed":                {"dogfood-record.json", `"ci","exit_code":8`, `"ci","exit_code":0`, ""},
		"the oracle found lost data":                {"dogfood-record.json", `"oracle","exit_code":0`, `"oracle","exit_code":8`, "oracle ended with 8"},
		"it ran over its time":                      {"dogfood-record.json", `"exit_code":8`, `"exit_code":8,"over_budget":true`, "longer than it may"},
		"it was not swept":                          {"dogfood-record.json", `"swept":true`, `"swept":false`, "not cleaned up"},
		"nothing says it was destroyed":             {"dogfood-record.json", `"env.destroyed":1`, `"env.ready":1`, "not cleaned up"},
		"it leaked":                                 {"dogfood-record.json", `"env.destroyed":1`, `"env.destroyed":1,"resource.leaked":2`, "left something behind"},
		"it was interrupted":                        {"dogfood-record.json", `"findings":[]`, `"findings":["The run was interrupted."]`, "interrupted"},
		"the oracle did not run":                    {"dogfood-record.json", `{"name":"oracle","exit_code":0},`, ``, "oracle did not run"},
		"the load did not run":                      {"dogfood-record.json", `,{"name":"scenarios","exit_code":0}`, ``, "scenarios did not run"},
		"the harness found fault":                   {"dogfood-record.json", `"findings":[]`, `"findings":["No event log under .antifailure."]`, "No event log"},
		"no word from the harness":                  {"dogfood-record.json", `,"findings":[]`, ``, "says nothing about the run"},
		"the interface was not looked at":           {"dogfood-report.json", `ui.layout_shift`, `ui.unverified`, "was not looked at"},
		"a rule that could not be checked":          {"dogfood-report.json", `"ui.layout_shift","Level":"fail"`, `"ui.layout_shift","Level":"fail","not_checked":true`, "was not looked at"},
		"a finding about security":                  {"dogfood-report.json", `response","Level":"warn"`, `response","Level":"fail"`, "is not known to come and go"},
		"still signed in after signing out":         {"dogfood-report.json", `ui.layout_shift`, `ui.still_signed_in`, "ui.still_signed_in is not known to come and go"},
		"something left behind for the next person": {"dogfood-report.json", `ui.layout_shift`, `ui.left_behind`, "ui.left_behind is not known to come and go"},
		"a limit only the page keeps":               {"dogfood-report.json", `ui.layout_shift`, `ui.limit_only_on_page`, "ui.limit_only_on_page is not known to come and go"},
		"a password in sight":                       {"dogfood-report.json", `ui.layout_shift`, `ui.password_visible`, "ui.password_visible is not known to come and go"},
		"a code nobody checks":                      {"dogfood-report.json", `ui.layout_shift`, `ui.code_not_checked`, "ui.code_not_checked is not known to come and go"},
		"a code given away":                         {"dogfood-report.json", `ui.layout_shift`, `ui.code_disclosed`, "ui.code_disclosed is not known to come and go"},
		"a kind that is new":                        {"dogfood-report.json", `ui.layout_shift`, `ui.something_new`, "ui.something_new is not known to come and go"},
		"red for something unnamed":                 {"dogfood-report.json", `shift","Level":"fail"`, `shift","Level":"warn"`, "not a finding"},
		"a workflow failed":                         {"dogfood-report.json", `"w","Verdict":"pass"`, `"w","Verdict":"fail"`, "the workflow w"},
		"a check failed":                            {"dogfood-report.json", `"c","Verdict":"pass"`, `"c","Verdict":"fail"`, "the check c"},
		"a rule about the data is broken":           {"dogfood-report.json", `"Held":true`, `"Held":false`, "does not hold"},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for f, text := range map[string]string{"dogfood-report.md": "it found something", "dogfood-report.json": report, "dogfood-record.json": record} {
				if f == c.file {
					require.Equal(t, 1, strings.Count(text, c.from), "the change has to land")
					text = strings.Replace(text, c.from, c.to, 1)
				}
				require.NoError(t, os.WriteFile(filepath.Join(dir, f), []byte(text), 0o600))
			}
			out, err := exec.Command("bash", "only-findings.sh", dir).CombinedOutput()
			if c.file == "" {
				require.NoError(t, err, string(out))
				return
			}
			require.Error(t, err, string(out))
			require.Contains(t, string(out), "Dogfood is red")
			require.Contains(t, string(out), c.says)
		})
	}
}

// The record above is typed by hand, and it had a list that the real one left out
// when it was empty. So every clean run with a finding that comes and goes was
// red, and the exception had never once let one off. This one is written by the
// code that writes it in CI.
func TestTheRecordOfARealRunIsUnderstood(t *testing.T) {
	const report = `{"Findings":[{"Rule":"ui.blank_page","Level":"fail"}],"Workflows":[{"Name":"w","Verdict":"pass"}]}`
	said := func(findings []string) (string, error) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "dogfood-report.md"), []byte("it found something"), 0o600))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "dogfood-report.json"), []byte(report), 0o600))
		require.NoError(t, writeRecord(filepath.Join(dir, "dogfood-record.json"), &Run{
			Steps: []Step{{Name: "ci", ExitCode: 8}, {Name: "oracle"}, {Name: "scenarios"}},
			Swept: true, Events: map[string]int{"env.destroyed": 2}, Findings: findings,
		}))
		out, err := exec.Command("bash", "only-findings.sh", dir).CombinedOutput()
		return string(out), err
	}
	out, err := said(nil)
	require.NoError(t, err, out)
	out, err = said([]string{"No event log under .antifailure."})
	require.Error(t, err, out)
	require.Contains(t, out, "No event log")
}
