package mcp

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
)

// theCopy is what this package asks about a running copy and the code it runs.
type theCopy interface {
	BringUpToDate(context.Context) (*env.UpToDate, error)
	Drifted(context.Context, *env.UpToDate) (env.Drift, error)
	OlderThanCode(context.Context) ([]string, error)
}

// copyDoc says which code an answer is about.
type copyDoc struct {
	// Code is current, older or unknown.
	Code string `json:"code"`
	// Rebuilt are the services that this call replaced, because their code or
	// settings had changed.
	Rebuilt []string `json:"rebuilt"`
	Note    string   `json:"note,omitempty"`
}

const (
	codeCurrent = "current"
	codeOlder   = "older"
	codeUnknown = "unknown"
)

// copyUse is what one call did with the running copy. The factory writes it and the
// place that settles the verdict reads it, so no tool can leave it out of its answer.
type copyUse struct {
	mu   sync.Mutex
	copy theCopy
	then *env.UpToDate
	doc  *copyDoc
	// unproven, when set, is why a pass would not be about the code on disk.
	unproven string
	// asIs is a call that must not rebuild anything.
	asIs bool
}

type copyUseKey struct{}

func withCopyUse(ctx context.Context) (context.Context, *copyUse) {
	use := &copyUse{}
	return context.WithValue(ctx, copyUseKey{}, use), use
}

func copyUseOf(ctx context.Context) *copyUse {
	if use, ok := ctx.Value(copyUseKey{}).(*copyUse); ok {
		return use
	}
	return &copyUse{}
}

// notCurrent is the error of a copy that could not be brought up to date, so nothing
// was tested.
type notCurrent struct{ err error }

func (e *notCurrent) Error() string { return "bringing the copy up to date: " + e.err.Error() }
func (e *notCurrent) Unwrap() error { return e.err }

// errOldSettings is a server that still has the antifailure.yaml it started with.
// Bringing the copy up to date from that would undo what af up made of the new one.
var errOldSettings = errors.New("antifailure.yaml changed after this server started")

// refusal says why a call can never work with this antifailure.yaml, or nil.
type refusal func(*env.Orchestrator) error

// current is build for a tool whose answer is about the running application. It makes
// the copy that is up run the code on disk first. Where no copy is up it starts none,
// and the tool says so in its own words. A call that antifailure.yaml already refuses is
// refused first, because a rebuild takes minutes.
func (f *orchestratorFactory) current(
	ctx context.Context, refuses ...refusal,
) (*env.Orchestrator, error) {
	o, err := f.build()
	if err != nil {
		return nil, err
	}
	return o, bringUpToDate(ctx, o, f.project.settingsChanged, func() error {
		for _, refuse := range refuses {
			if err := refuse(o); err != nil {
				return err
			}
		}
		return nil
	})
}

// The settings come before the refusal, which would otherwise be about the old file.
func bringUpToDate(ctx context.Context, c theCopy, oldSettings func() bool, refused func() error) error {
	if oldSettings() {
		return &notCurrent{errOldSettings}
	}
	if err := refused(); err != nil {
		return err
	}
	then, err := c.BringUpToDate(ctx)
	if errors.Is(err, env.ErrNotUp) {
		return nil
	}
	if err != nil {
		return &notCurrent{err}
	}
	use := copyUseOf(ctx)
	use.mu.Lock()
	defer use.mu.Unlock()
	use.copy, use.then = c, then
	use.doc = &copyDoc{Code: codeCurrent, Rebuilt: safeNames(then.Replaced)}
	return nil
}

// compare fills in the answer of a tool that only reads. It rebuilds nothing.
func (f *orchestratorFactory) compare(ctx context.Context, c theCopy) {
	use := copyUseOf(ctx)
	doc := &copyDoc{Code: codeCurrent, Rebuilt: []string{}}
	older, err := c.OlderThanCode(ctx)
	switch {
	case errors.Is(err, env.ErrNotUp):
		return
	case err != nil:
		_, _ = fmt.Fprintf(f.cfg.Log, "af mcp: comparing the copy with the code: %v\n", err)
		doc.Code = codeUnknown
		doc.Note = "This server could not tell if the running copy has the code that is on disk."
	case len(older) > 0:
		doc.Code = codeOlder
		doc.Note = fmt.Sprintf("The running copy is older than the code on disk: %s changed since. "+
			"This call rebuilt nothing. check_change, or any tool that tests the application, brings "+
			"it up to date.", listed(safeNames(older)))
	}
	use.mu.Lock()
	defer use.mu.Unlock()
	use.doc = doc
}

// noPass keeps a pass from being given, for a reason that starts a sentence.
func (u *copyUse) noPass(why string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.unproven == "" {
		u.unproven = why
	}
}

// unusedAfterRebuild is for a question about data. What this call just started has
// written none.
func (u *copyUse) unusedAfterRebuild() {
	if doc := u.answer(); doc != nil && len(doc.Rebuilt) > 0 {
		u.noPass("The code that runs now has written nothing yet: the rows are from before it was " +
			"replaced. Call run_browser_workflows, then ask again.")
	}
}

// answer is what to tell the caller about the copy, and nil when the call used none.
func (u *copyUse) answer() *copyDoc {
	u.mu.Lock()
	defer u.mu.Unlock()
	return u.doc
}

// said is the note as the end of a summary.
func (u *copyUse) said() string {
	if doc := u.answer(); doc != nil && doc.Note != "" {
		return " " + doc.Note
	}
	return ""
}

// notCurrentFault is for a tool that turns other errors into an answer. This one is a
// refusal, because nothing was looked at.
func notCurrentFault(err error) *Fault {
	var stale *notCurrent
	if !errors.As(err, &stale) {
		return nil
	}
	return &Fault{Code: FaultSafetyUnavailable, Detail: "The running copy could not be brought up to date.",
		Retryable: true, wrapped: err}
}

const askAgain = "Call this tool again for an answer about one version of the code."

// settle compares the copy and the code once more, after the work. It gives back the
// verdict word that may stand, and what to say first. A failure that was seen stays
// one, unless something else replaced the services while the tool looked at them.
func (u *copyUse) settle(ctx context.Context, native string, oldSettings func() bool) (string, *copyDoc, string) {
	u.mu.Lock()
	defer u.mu.Unlock()
	if u.then == nil {
		if u.doc != nil && u.doc.Code != codeCurrent && verdictFor(native) == VerdictPass {
			return report.VerdictUnverified, u.doc, u.doc.Note + " "
		}
		return native, u.doc, ""
	}
	drift, err := u.copy.Drifted(ctx, u.then)
	doc, why, anything := *u.doc, u.unproven, true
	switch {
	case drift.Replaced:
		why, anything = "Something else replaced services of the running copy while this ran, so nobody can "+
			"say which code it tested. "+askAgain, false
		doc.Code = codeUnknown
	case err != nil || oldSettings():
		why = "After the run it could not be shown that the copy still had the code on disk. " + askAgain
		doc.Code = codeUnknown
	case len(drift.Edited) > 0:
		why = fmt.Sprintf("The code of %s was edited while this ran, so this is about the code before "+
			"that edit. %s", listed(safeNames(drift.Edited)), askAgain)
		doc.Code = codeOlder
	}
	doc.Note = why
	pass := verdictFor(native) == VerdictPass
	if why != "" && (pass || !anything) {
		native = report.VerdictUnverified
	}
	first := ""
	if len(doc.Rebuilt) > 0 {
		first = fmt.Sprintf("First brought the copy up to date: %s replaced, because the code or "+
			"settings had changed. ", isAre(doc.Rebuilt))
	}
	if why != "" {
		first += why + " "
	}
	return native, &doc, first
}

// settled is settle for a tool that answers at once and has a verdict of its own.
func (u *copyUse) settled(
	ctx context.Context, p *Project, verdict Verdict, summary string,
) (Verdict, string, *copyDoc) {
	native := report.VerdictUnverified
	switch verdict {
	case VerdictPass:
		native = report.VerdictPass
	case VerdictFail:
		native = report.VerdictFail
	}
	native, doc, first := u.settle(ctx, native, p.settingsChanged)
	return verdictFor(native), first + summary, doc
}

// driven keeps the calls that the code which runs now made. When there are calls and
// none since the newest service started, the code has not been used yet.
func (u *copyUse) driven(all []local.Decision) []local.Decision {
	u.mu.Lock()
	then := u.then
	u.mu.Unlock()
	if then == nil || all == nil {
		return all
	}
	kept := env.DecisionsSince(all, then.Since)
	if len(all) > 0 && len(env.DecisionsSince(kept, then.Copy.Newest)) == 0 {
		u.noPass("The code that runs now has not been used yet: every call in the log was made before " +
			"its newest service started. Call run_browser_workflows, then ask again.")
	}
	return kept
}

// refineCopyFault says that the copy could not be brought up to date, in place of the
// usual causes that each tool lists for its own failures.
func refineCopyFault(f *Fault) *Fault {
	var stale *notCurrent
	// Another command that holds the branch is named in words of its own.
	if f == nil || f.Code == FaultBranchLocked || !errors.As(f.wrapped, &stale) {
		return f
	}
	why := "The running copy could not be brought up to date with the code on disk, so nothing was " +
		"tested and this says nothing about the change. "
	if errors.Is(stale.err, errOldSettings) {
		why += "antifailure.yaml changed after this server started, and the server still has the old " +
			"settings. Restart the server, then call this tool again. check_change reads the new settings " +
			"without a restart."
	} else {
		why += causeWithoutValues(stale.err).sentences() + " Fix that, then call this tool again."
	}
	return &Fault{Code: FaultSafetyUnavailable, Detail: why, Retryable: true, withoutCause: true, wrapped: f.wrapped}
}

func listed(names []string) string {
	if len(names) > 8 {
		names = append(slices.Clone(names[:8]), fmt.Sprintf("%d more", len(names)-8))
	}
	if len(names) < 2 {
		return strings.Join(names, "")
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func isAre(names []string) string {
	if len(names) == 1 {
		return listed(names) + " was"
	}
	return listed(names) + " were"
}
