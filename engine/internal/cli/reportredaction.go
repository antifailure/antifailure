package cli

import (
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// cleanerFor returns what removes credentials from the text of a report.
//
// It is the command's own redactor, which knows the values this run loaded as
// well as the shapes of known credentials. Blob and not String, because String
// cuts a long text before it looks for secrets.
func cleanerFor(e *Env) func(string) string {
	if e.Redactor == nil {
		return redact.New().Blob
	}
	return e.Redactor.Blob
}

// redactedReport removes credentials from a run before any of it is written.
func redactedReport(e *Env, run report.Run) report.Run {
	return run.Redacted(cleanerFor(e))
}
