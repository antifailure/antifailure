package main

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/antifailure/antifailure/engine/internal/report"
)

func load() report.Run {
	raw, _ := os.ReadFile("internal/report/zz_render/in.json")
	var r report.Run
	if err := json.Unmarshal(raw, &r); err != nil {
		panic(err)
	}
	for i := range r.Findings {
		r.Findings[i].FromPage = strings.HasPrefix(r.Findings[i].Rule, "ui.")
	}
	return r
}

func warningsOnly(r report.Run) report.Run {
	var kept []report.Finding
	for _, f := range r.Findings {
		if f.Level == report.LevelWarn {
			kept = append(kept, f)
		}
	}
	r.Findings = kept
	return r
}

func main() {
	failing, passing, unknown, unmasked := load(), warningsOnly(load()), load(), warningsOnly(load())
	unmasked.Verification = &report.Verification{Unavailable: "AF-MSK-004 The copy of the database could not be read: connection refused."}
	unknown.Findings = []report.Finding{{Rule: "workflows_unverified", Level: report.LevelFail, Where: "the workflows",
		Title:  "No workflow reached a verdict about the application.",
		Detail: "Every workflow was blocked or proved nothing either way, so this run says nothing about whether the application works.",
		Fix:    "Read the workflow rows for what stopped each one."}}
	for i := range unknown.Workflows {
		w := &unknown.Workflows[i]
		w.Verdict, w.Detail = "blocked", "locator.fill: Timeout 10000ms exceeded. Call log:\n  - waiting for getByLabel(/^(email|email address|e-mail|username or email)$/i).first()"
		w.Steps = []string{"Bring the environment up with af up, then follow these:", "1. Open /", "Expected: Send a sign-in link", "Got: " + w.Detail}
	}
	stopped := report.Run{Environment: failing.Environment, Branch: failing.Branch, Commit: failing.Commit, Declared: 19,
		Stopped: "AF-BLD-003 The image for web did not build.\nnpm error Missing script: \"build\"",
		Findings: []report.Finding{
			{Rule: "security.secret_exposure.key_in_repository", Level: report.LevelFail, Title: "A live key is written in a file in the repository.", Where: "config/example.env", Detail: "Line 3 holds a key.", Fix: "Revoke the key, then remove it from the file."},
			{Rule: "security.secret_exposure.not_checked", Level: report.LevelWarn, Title: "Some files were not checked for leaked keys.", Detail: "1 file could not be read: data/big.bin."}}}
	for name, r := range map[string]report.Run{"failing": failing, "passing": passing, "inconclusive": unknown, "masking-not-verified": unmasked, "failed-start-with-leaked-key": stopped} {
		fmt.Printf("=====%s\n%s", name, r.Comment())
	}
}
