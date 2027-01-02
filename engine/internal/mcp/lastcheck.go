package mcp

import (
	"context"
	"errors"
	"io/fs"
	"strconv"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/lastrun"
	"github.com/antifailure/antifailure/engine/internal/report"
)

// readLastCheck finds the last finished check of this branch, whoever ran it.
// current says that the code is still what it was about.
type readLastCheck func(ctx context.Context) (rec lastrun.Record, current bool, err error)

func (f *orchestratorFactory) lastCheck(ctx context.Context) (lastrun.Record, bool, error) {
	o, err := f.build()
	if err != nil {
		return lastrun.Record{}, false, err
	}
	rec, err := lastrun.Load(f.project.Root, o.EnvID())
	// Reports already live under a private key for this checkout. Reading
	// an older report must never select that ID for a live environment.
	if errors.Is(err, fs.ErrNotExist) {
		if old := env.EnvID(f.project.Manifest.Name, o.Branch()); old != o.EnvID() {
			rec, err = lastrun.Load(f.project.Root, old)
		}
	}
	if err != nil {
		return rec, false, err
	}
	return rec, rec.Current(ctx, f.project.Root), nil
}

const (
	codeChanged = "The code has changed since this check, so it says nothing about the code as it is now. Call check_change."
	startACheck = " This is not a pass. Call check_change."
)

// lastCheckResult is the answer of get_rehearsal_run without a run_id.
func lastCheckResult(ctx context.Context, read readLastCheck, cursor string) (*Result, *Fault) {
	if read == nil {
		return nil, faultf(FaultUnsupported, "This server cannot look for the last check. Pass a run_id.")
	}
	rec, current, err := read(ctx)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, faultf(FaultRunNotFound, "No check has finished for this branch in this checkout."+startACheck)
	case errors.Is(err, lastrun.ErrNotKept):
		return nil, faultf(FaultSafetyUnavailable, "This machine could not keep the last result, so nobody knows what it was."+startACheck)
	case err != nil:
		return nil, &Fault{Code: FaultSafetyUnavailable, wrapped: err,
			Detail: "The last result could not be read, so nobody knows what it was." + startACheck}
	}
	native, body := describeChange(rec.Run, nil)
	detail := body.Detail.(changeAnswer)
	by, _ := safeIdentifierWords(rec.Command)
	detail.From = &checkedBy{Command: by, Finished: rec.Finished.UTC().Format("2006-01-02T15:04:05Z"), Current: current}
	// The copy can be gone by now, and the address with it.
	if !rec.Up {
		detail.CopyLeftRunning, detail.URL = false, ""
	}
	if !current {
		if native != report.VerdictFail {
			native = report.VerdictUnverified
		}
		if detail.MayMerge == report.MayMergeYes {
			detail.MayMerge = report.MayMergeUnknown
		}
		detail.Next = []string{codeChanged}
		body.Summary = codeChanged + " It ended with: " + detail.Why
	}
	body.Detail = detail
	// The last check can change between pages. Refuse a cursor from the previous one.
	evidence, fault := boundEvidence(strconv.FormatInt(rec.Finished.UnixNano(), 10), body.Findings.more, cursor)
	if fault != nil {
		return nil, fault
	}
	return &Result{
		Kind: "last_check", Tool: "check_change", Status: StatusFinished,
		Verdict: verdictFor(native), NativeVerdict: native, Summary: body.Summary,
		Findings: body.Findings, Metrics: body.Metrics, Detail: encodeDetail(detail),
		Evidence: evidence,
	}, nil
}

// checkedBy says which check an answer without a run_id is about.
type checkedBy struct {
	Command  string `json:"command"`
	Finished string `json:"finished_at"`
	// Current says that the code is still what was checked.
	Current bool `json:"about_the_code_as_it_is_now"`
}

// safeIdentifierWords repeats a command of this program.
func safeIdentifierWords(command string) (string, bool) {
	if ownCommand.MatchString(command) {
		return command, true
	}
	return heldBack, false
}
