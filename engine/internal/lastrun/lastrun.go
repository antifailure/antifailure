// Package lastrun keeps the last finished check of each branch, so that af
// status and an agent can read the answer without running anything again.
//
// There is one file for each environment name, which is made from the project and
// the branch, in the directory that package userstate gives the checkout. Read and
// write them through this package only.
//
// af test, af ci and the check an agent asks for write the same record. A run of
// named workflows does not answer for the change and is never written. Neither is
// a run that was stopped.
package lastrun

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/gate"
	"github.com/antifailure/antifailure/engine/internal/insights"
	"github.com/antifailure/antifailure/engine/internal/privatefs"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/userstate"
)

// format changes when an older reader would read a record wrongly.
const format = 1

// ErrNotKept says that this machine has nowhere to keep a result, so what Load
// would have found says nothing about the last check.
var ErrNotKept = errors.New("no result was kept")

// notKept leaves the cause out of the chain. On Windows a home that cannot hold
// the record answers "not found", which is what Load says of a branch that was
// never checked.
func notKept(cause error) error { return fmt.Errorf("%w: %s", ErrNotKept, cause.Error()) }

// Part is one part of the check that the change did not need, and why.
type Part struct {
	Check string `json:"check"`
	Why   string `json:"why"`
}

// Record is one finished check.
type Record struct {
	Format int `json:"format"`
	// Command is the one that made it, as "af test".
	Command  string    `json:"command"`
	Finished time.Time `json:"finished"`
	// Code is the change.Fingerprint of the files when the run began. Empty when
	// they could not be read, or were not what was checked.
	Code string `json:"code,omitempty"`
	// Up says the environment was still up when the run ended.
	Up        bool   `json:"up"`
	NotNeeded []Part `json:"not_needed,omitempty"`
	// Run is the report, with secrets already taken out. Read the answer with
	// Run.Answer.
	Run report.Run `json:"run"`
	// FromPage are the findings, by position, whose words a page of the application
	// chose. The report leaves that mark out of its own JSON, and a reader that
	// lost it would treat those words as ours.
	FromPage []int `json:"from_page,omitempty"`
}

func name(environment string) (string, error) {
	if environment == "" || strings.ContainsAny(environment, `/\`) || environment == ".." || environment == "." {
		return "", fmt.Errorf("lastrun: %q is not an environment name", environment)
	}
	return "last-run-" + environment + ".json", nil
}

func place(dir func(string) (string, error), root string) (string, error) {
	at, err := dir(root)
	if err != nil {
		return "", notKept(err)
	}
	return at, nil
}

type savedRecord struct {
	Record
	Classified      bool           `json:"classified"`
	JourneyFailures map[int]string `json:"journey_failures,omitempty"`
}

// Save replaces the record of rec.Run.Environment. root is the directory that
// holds antifailure.yaml. The caller has redacted rec.Run.
func Save(root string, rec Record) error {
	file, err := name(rec.Run.Environment)
	if err != nil {
		return err
	}
	return write(root, file, stored(rec))
}

func stored(rec Record) savedRecord {
	rec.Format, rec.FromPage = format, nil
	for i, f := range rec.Run.Findings {
		if f.FromPage {
			rec.FromPage = append(rec.FromPage, i)
		}
	}
	saved := savedRecord{Record: rec, Classified: true}
	for i, c := range rec.Run.Checks {
		if c.JourneyFailure != "" {
			if saved.JourneyFailures == nil {
				saved.JourneyFailures = make(map[int]string)
			}
			saved.JourneyFailures[i] = c.JourneyFailure
		}
	}
	return saved
}

// SaveRestored keeps the first report of an exhausted decision run. Its
// throwaway environment has a new name each time. Keep that name in a
// small index so readers still get the original, complete record.
func SaveRestored(root, decision string, rec Record) error {
	index := fmt.Sprintf("restored-%x.json", sha256.Sum256([]byte(decision)))
	if dir, err := place(userstate.Path, root); err == nil {
		var previous string
		if data, err := os.ReadFile(filepath.Join(dir, index)); err == nil && json.Unmarshal(data, &previous) == nil {
			if old, err := Load(root, previous); err == nil && sameEvidence(old, rec) {
				return nil
			}
		}
	}
	if err := Save(root, rec); err != nil {
		return err
	}
	// A missing index costs another copy, never the report.
	_ = write(root, index, rec.Run.Environment)
	return nil
}

func sameEvidence(a, b Record) bool {
	// Ignore only the random identity and elapsed times, not the code,
	// phase outcomes, finding classifications or any journey observations.
	normalize := func(r Record) ([]byte, error) {
		r.Finished = time.Time{}
		r.Run.Environment, r.Run.Duration = "", ""
		r.Run.Checks = slices.Clone(r.Run.Checks)
		for i := range r.Run.Checks {
			r.Run.Checks[i].DurationMs = 0
		}
		r.Run.Phases = slices.Clone(r.Run.Phases)
		for i := range r.Run.Phases {
			r.Run.Phases[i].Start, r.Run.Phases[i].Seconds = 0, 0
		}
		return json.Marshal(stored(r))
	}
	left, err := normalize(a)
	if err != nil {
		return false
	}
	right, err := normalize(b)
	return err == nil && bytes.Equal(left, right)
}

// write replaces one record. When it cannot, it removes the old one, which is no
// longer about the last check.
func write(root, file string, what any) error {
	body, err := json.MarshalIndent(what, "", "  ")
	if err != nil {
		return err
	}
	dir, err := place(userstate.Dir, root)
	if err != nil {
		return err
	}
	// Written beside and then renamed. A reader finds the old record or the new
	// one, and never half of one.
	file = filepath.Join(dir, file)
	tmp := fmt.Sprintf("%s.%d", file, os.Getpid())
	if err = privatefs.WriteFile(tmp, append(body, '\n')); err == nil {
		err = privatefs.Replace(tmp, file)
	}
	if err != nil {
		_, _ = os.Remove(tmp), os.Remove(file)
		return notKept(err)
	}
	return nil
}

// Load reads the record of one environment. It is fs.ErrNotExist when nothing has
// finished for that branch in this checkout, and ErrNotKept when nothing could
// have been kept.
func Load(root, environment string) (Record, error) {
	file, err := name(environment)
	if err != nil {
		return Record{}, err
	}
	dir, err := place(userstate.Path, root)
	if err != nil {
		return Record{}, err
	}
	body, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return Record{}, err
	}
	var saved savedRecord
	if err := json.Unmarshal(body, &saved); err != nil {
		return Record{}, fmt.Errorf("the record of the last run is damaged: %w", err)
	}
	rec := saved.Record
	if rec.Format != format || rec.Run.Environment != environment {
		return Record{}, fmt.Errorf("the record of the last run was written by another version, or for another branch")
	}
	for _, i := range rec.FromPage {
		if i < 0 || i >= len(rec.Run.Findings) {
			return Record{}, errors.New("the record of the last run is damaged: it marks a finding it does not have")
		}
		rec.Run.Findings[i].FromPage = true
	}
	for i, failure := range saved.JourneyFailures {
		if i < 0 || i >= len(rec.Run.Checks) {
			return Record{}, errors.New("the record of the last run is damaged: it marks a check it does not have")
		}
		rec.Run.Checks[i].JourneyFailure = failure
	}
	if !saved.Classified {
		rec.restoreRehearsal()
	}
	return rec, nil
}

// Older reports could blame a partial copy both for stopping and for
// differences in its records and plans. Keep the earlier measurements.
func (rec *Record) restoreRehearsal() {
	run := &rec.Run
	changed := false
	for i, f := range run.Findings {
		if f.Rule != gate.RuleMigrationFailed || strings.HasPrefix(f.Title, "The migration hit the ") {
			continue
		}
		if stop := insights.SavedInterruption(f.Detail); stop != "" {
			run.Findings[i] = gate.InterruptedFinding(stop, f.Level)
			changed = true
		}
	}
	if !changed {
		return
	}
	if m := run.Migration; m != nil {
		m.Interrupted = true
		m.RecordNotes, m.RecordsCompared = nil, false
	}
	run.Findings = slices.DeleteFunc(run.Findings, func(f report.Finding) bool {
		switch f.Rule {
		case gate.RuleRecordLoss, gate.RuleRecordRemoval, gate.RuleRecordRewrite, gate.RuleRecordNotChecked, gate.RulePlanRegression:
			return true
		}
		return false
	})
	rec.FromPage = nil
	for i, f := range run.Findings {
		if f.FromPage {
			rec.FromPage = append(rec.FromPage, i)
		}
	}
	if c := run.Conclusion; c != nil {
		run.Conclusion = run.Conclude(report.Policy{CheckFailed: c.CheckFailed, Unevaluated: c.Unevaluated})
	}
}

// Current reports whether the code is still what the record is about. A record
// that is not current is an answer about other code, and has to be shown as one.
func (r Record) Current(ctx context.Context, root string) bool {
	if r.Code == "" {
		return false
	}
	now, err := change.Fingerprint(ctx, root)
	return err == nil && now == r.Code
}

// logStart is since when everything a copy did was done by the containers it runs
// now.
type logStart struct {
	From       time.Time `json:"from"`
	Containers []string  `json:"containers"`
}

func logName(environment string) (string, error) {
	file, err := name(environment)
	return strings.Replace(file, "last-run-", "log-start-", 1), err
}

// SaveLogStart keeps a moment at which none of what ran before still ran, and the
// containers that run since. A later run finds the same containers, and could not
// tell any more that nothing older is left.
func SaveLogStart(root, environment string, from time.Time, containers []string) error {
	file, err := logName(environment)
	if err != nil {
		return err
	}
	return write(root, file, logStart{From: from.UTC(), Containers: containers})
}

// LogStart reads it for a copy that runs containers, the oldest of which was made
// at oldest. Zero means that nothing is known, and then no call may be left out.
//
// The file is not believed. A moment after the oldest container was made would
// leave out calls of code that still runs, and other containers can have made
// calls that the moment knows nothing about.
func LogStart(root, environment string, containers []string, oldest time.Time) time.Time {
	file, err := logName(environment)
	if err != nil || len(containers) == 0 {
		return time.Time{}
	}
	dir, err := place(userstate.Path, root)
	if err != nil {
		return time.Time{}
	}
	body, err := os.ReadFile(filepath.Join(dir, file))
	if err != nil {
		return time.Time{}
	}
	var at logStart
	if json.Unmarshal(body, &at) != nil || at.From.After(oldest) ||
		!slices.Equal(slices.Sorted(slices.Values(at.Containers)), slices.Sorted(slices.Values(containers))) {
		return time.Time{}
	}
	return at.From
}
