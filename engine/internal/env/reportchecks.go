package env

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"time"

	"github.com/antifailure/antifailure/engine/internal/codehost"
	"github.com/antifailure/antifailure/engine/internal/events"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// CheckRun is one af ci, as its two events name it. The same identifier is on
// both, so the control plane writes one run whichever arrives first, and a run
// that was killed is known by the first one alone.
type CheckRun struct {
	id      string
	started time.Time
	commit  string
	base    string
	// branch is the one the run is recorded under, and head the commit that was
	// checked out when it began. trigger is in trigger.go.
	branch  string
	head    string
	trigger string
}

// ReportChecksStarted says that a run began. Without it a run that is killed
// leaves nothing behind, and the history of its checks closes over the hole.
func (o *Orchestrator) ReportChecksStarted(ctx context.Context, commit, base string) CheckRun {
	run := o.beginChecks(commit, base)
	rs := o.openReporting(ctx)
	if rs == nil {
		return run
	}
	defer closeSession(rs)
	o.event(rs, events.ChecksStarted, "the checks began", o.checkRunFields(run)...)
	return run
}

// beginChecks is what a run knows about itself when it begins.
func (o *Orchestrator) beginChecks(commit, base string) CheckRun {
	run := CheckRun{started: o.opts.Clock.Now(), commit: commit, base: base, branch: o.opts.Branch}
	getenv := o.opts.Getenv
	if getenv == nil {
		getenv = os.Getenv
	}
	// "default" is what a checkout on no branch is called, and pr:42 is the name of
	// an environment. The history of the checks goes by branch.
	unnamed := run.branch == "" || run.branch == codehost.NoBranch || codehost.Read(getenv).NamedAfterNumber(run.branch)
	if built := builtBranch(getenv); built != "" && unnamed {
		run.branch = built
	}
	run.head, run.trigger = CheckedOut(o.opts.Root), Trigger(getenv)
	run.id = runID(run.started, o.envID)
	return run
}

// CompareChecks asks the control plane which problems of this run the base
// branch already has. Nil without an error means that this run reports to no
// control plane, which is an ordinary way to use this tool.
func (o *Orchestrator) CompareChecks(ctx context.Context, run CheckRun, h report.History) (*report.Comparison, error) {
	rs := o.openReporting(ctx)
	if rs == nil {
		return nil, nil
	}
	defer closeSession(rs)
	client := rs.tel.ControlPlane()
	if client == nil {
		return nil, nil
	}
	body, err := o.checkPayload(run, h)
	if err != nil {
		return nil, err
	}
	return client.CompareChecks(ctx, body)
}

// ReportChecks sends what every check said.
//
// One event and not one for each check. The sink drops the oldest events when
// it is over capacity, and a finding whose event was dropped would read as a
// finding that is gone.
func (o *Orchestrator) ReportChecks(ctx context.Context, run CheckRun, h report.History) error {
	body, err := o.checkPayload(run, h)
	if err != nil {
		return err
	}
	rs := o.openReporting(ctx)
	if rs == nil {
		return errors.New("this run is not being recorded")
	}
	defer closeSession(rs)
	o.emitChecks(rs, body, len(h.Checks))
	return nil
}

func (o *Orchestrator) emitChecks(rs *session, body map[string]any, count int) {
	fields := make([]events.Field, 0, len(body))
	for k, v := range body {
		fields = append(fields, events.F(k, v))
	}
	o.event(rs, events.ChecksFinished, fmt.Sprintf("%d checks", count), fields...)
}

func (o *Orchestrator) checkRunFields(run CheckRun) []events.Field {
	fields := slices.DeleteFunc(o.identity(), func(f events.Field) bool { return f.Key == "branch" })
	fields = append(fields,
		events.F("run_id", run.id),
		events.F("started_at", run.started.UTC().Format(time.RFC3339Nano)),
		events.F("trigger", run.trigger))
	if run.branch != "" {
		fields = append(fields, events.F("branch", run.branch))
	}
	if run.head != "" {
		fields = append(fields, events.F("checked_out", run.head))
	}
	if run.commit != "" {
		fields = append(fields, events.F("commit", run.commit))
	}
	if run.base != "" {
		fields = append(fields, events.F("base_branch", run.base))
	}
	return fields
}

// checkPayload is the run in the shape the control plane reads, for the
// question and for the record, so the two cannot describe different runs. It
// goes through JSON because the redactor in front of the control plane reads
// maps and lists, and passes a struct it does not know as it is.
func (o *Orchestrator) checkPayload(run CheckRun, h report.History) (map[string]any, error) {
	state := "complete"
	if !h.Complete {
		state = "incomplete"
	}
	encoded, err := json.Marshal(map[string]any{
		"state": state, "reason": h.Reason, "truncated": h.Truncated,
		"looked": h.Looked, "checks": h.Checks,
	})
	if err != nil {
		return nil, err
	}
	body := map[string]any{}
	if err := json.Unmarshal(encoded, &body); err != nil {
		return nil, err
	}
	for _, f := range o.checkRunFields(run) {
		body[f.Key] = f.Value
	}
	return body, nil
}
