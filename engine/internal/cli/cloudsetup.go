package cli

import (
	"context"

	"github.com/antifailure/antifailure/engine/internal/cloudchange"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// cloudSetupFindings says what the change to the cloud setup files would do to the
// real thing. Like the search for leaked keys it needs only the files. head is the
// commit to read, and empty for the files as they are on disk.
func cloudSetupFindings(ctx context.Context, e *Env, gate report.Policy, run *report.Run, head string) []report.Finding {
	found, err := cloudchange.Check(ctx, cloudchange.Options{
		Dir: e.WorkDir, Head: head, OnDisk: head == "",
		Base:     func(ctx context.Context) (string, error) { return baseCommit(ctx, e) },
		Manifest: manifestOf(e), Policy: gate,
		Note: func(note string) { run.Notes = append(run.Notes, note) },
	})
	if err != nil {
		run.Notes = append(run.Notes, "the look at the cloud setup files did not finish: "+err.Error())
	}
	return found
}

// manifestOf is the manifest when there is a usable one. Without it the check only
// knows less about the application.
func manifestOf(e *Env) *schema.Manifest {
	path, err := manifest.Find(e.WorkDir)
	if err != nil {
		return nil
	}
	m, err := manifest.Load(path)
	if err != nil {
		return nil
	}
	return m
}
