package env

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/egress"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
)

// The application as it was before the change, asked about what was found.
//
// A page can hold twenty defects that are years old. One changed comment used to
// be stopped for all of them. So what would stop a change is looked for once more
// in an environment built from the commit the change began at, with the same
// masked copy, by the same checks. It is started only when something would stop
// the change, and it is gone before the inspection is handed over.

const (
	// beforeSuffix names the environment, for `af down --branch` by hand.
	beforeSuffix = " (before the change)"
	// askingTime is the longest the questions of one web service may take, the
	// start of the environment not counted.
	askingTime = 2 * time.Minute
	// beforeLives bounds the environment for the reaper, if this process dies.
	beforeLives = time.Hour
)

// targetBranch is that environment. It is started for the first question and kept
// for the next web service.
type targetBranch struct {
	of   *Orchestrator
	opts TestOptions

	begun  bool
	env    *Orchestrator
	remove func()
	// notCompared is why no comparison would be fair, and failed why there is no
	// environment to ask. The first says nothing of any finding. The second leaves
	// each of them without an answer.
	notCompared string
	failed      string
	last        *uiinspect.Report
	// again is how long the second looks at the change took, for the progress line.
	again time.Duration
	// aside is when the questions about wrong answers began. Which hosts the target branch
	// asks for after that is in no report.
	aside time.Time
}

// ask writes into each of those findings what the target branch says of it.
func (t *targetBranch) ask(
	ctx context.Context, service string, routes []coverage.Route, rep *uiinspect.Report, blocking []int,
) {
	t.last = rep
	if !t.begun {
		t.begun = true
		t.start(ctx)
	}
	if t.notCompared != "" {
		// It can name a file, and whoever opens the pull request chose that name.
		rep.NotCompared = t.of.hide(printable(t.notCompared))
		return
	}
	var asks []uiinspect.Question
	for _, i := range blocking {
		if len(rep.Findings[i].Ask) > 0 {
			asks = append(asks, uiinspect.Ask(rep, i))
		}
	}
	answers, why := map[string]uiinspect.Answer{}, t.failed
	if why == "" && len(asks) > 0 {
		t.of.progress(fmt.Sprintf("asking the target branch about %d of the findings", len(asks)))
		var err error
		began := time.Now()
		t.again = 0
		if answers, err = t.questions(ctx, service, routes, asks); err != nil {
			why = "it could not be asked"
			t.of.progress("the target branch could not be asked: " + t.of.hide(err.Error()))
		}
		t.of.progress(fmt.Sprintf("the questions took %s, and beside them %s went into looking at this change again",
			time.Since(began).Round(time.Second), t.again.Round(time.Second)))
	}
	if why == "" {
		why = "it cannot be looked for a second time"
	}
	for _, i := range blocking {
		a, ok := answers[strconv.Itoa(i)]
		if !ok {
			a = uiinspect.Answer{Before: uiinspect.BeforeUnknown, Why: why}
		}
		a.Why = t.of.hide(a.Why)
		rep.Findings[i].Before = &a
	}
}

// printable writes what does not print as a mark, so that a name stays on its line.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsPrint(r) {
			return r
		}
		return '?'
	}, s)
}

// start brings the environment up, or says why there is none.
func (t *targetBranch) start(ctx context.Context) {
	from, why := t.of.sameSetup(ctx)
	if why != "" {
		t.notCompared = why
		return
	}
	golden := t.of.opts.PinGolden
	if golden == "" && t.of.opts.Manifest.HasPostgres() {
		is, err := t.of.RunningCopy(ctx)
		if err != nil || is.Golden == "" {
			t.failed = "the copy of the database this ran on could not be told"
			return
		}
		golden = is.Golden
	}
	tree, clean, err := t.of.baselineTree(ctx, from)
	if err != nil {
		t.failed = "its files could not be read"
		return
	}
	opts := t.of.baselineOptions(tree, golden, beforeSuffix)
	opts.Getenv = cacheReadOnly(opts.Getenv)
	opts.Progress = func(line string) { t.of.progress("target branch: " + line) }
	env, err := New(opts)
	if err != nil {
		clean()
		t.failed = "it could not be set up"
		return
	}
	env.MarkEphemeral(beforeLives)
	if command := t.of.personaCommand(); command != "" {
		var cleanPersonas func()
		env.personaTree, env.seedPath, cleanPersonas, err = t.of.oldTree(ctx, from, command)
		if err != nil {
			clean()
			t.failed = "its test users could not be made: " + ShortCause(err)
			return
		}
		cleanBuild := clean
		clean = func() { cleanBuild(); cleanPersonas() }
	}
	t.env = env
	t.remove = clean
	up, err := env.Up(ctx)
	switch {
	case err != nil:
		t.failed = "it did not start"
		t.of.progress("the target branch did not start: " + t.of.hide(err.Error()))
	case up.URL == "":
		t.failed = "it started without an address"
	}
}

// questions sends them to the runner. Only the questions are answered there, so
// what it does to that application is what the checks in question do.
func (t *targetBranch) questions(
	ctx context.Context, service string, routes []coverage.Route, asks []uiinspect.Question,
) (map[string]uiinspect.Answer, error) {
	job, err := t.env.inspectionJob(ctx, t.opts, service, routes)
	if err != nil {
		return nil, err
	}
	doc := uiDoc{Seed: inspectionSeed, MaxMs: askingTime.Milliseconds(), Asks: asks}
	again, stop, err := serveAgain(ctx, t.lookAgain(service, routes))
	if err != nil {
		return nil, err
	}
	defer stop()
	doc.Again = again
	if gate, close := t.env.openOutageGate(ctx); gate != nil {
		defer close()
		doc.Outage = gate
	}
	job.Workflows, job.Terminal, job.Diversity, job.Live = nil, nil, nil, ""
	job.UI = &doc
	out, err := t.env.invokeRunner(ctx, t.opts.RunnerPath, job)
	if err != nil {
		return nil, err
	}
	var result struct {
		UI json.RawMessage `json:"ui"`
	}
	if err := json.Unmarshal(out, &result); err != nil {
		return nil, errors.New("the runner's output could not be read")
	}
	return uiinspect.DecodeAnswers(result.UI), nil
}

// lookAgain looks twice more at the change for what the target branch did not show. A
// check can miss what is there, and one that finds it only now and then would call
// an old defect new. It is a run of its own in the environment of the change, so its
// browser follows the rules of that environment. That environment is still up.
func (t *targetBranch) lookAgain(service string, routes []coverage.Route) func(context.Context, []uiinspect.Question, int64) (json.RawMessage, error) {
	return func(ctx context.Context, asks []uiinspect.Question, maxMs int64) (json.RawMessage, error) {
		t.of.progress(fmt.Sprintf("looking at this change again for %d of the findings", len(asks)))
		began := time.Now()
		defer func() { t.again += time.Since(began) }()
		job, err := t.of.inspectionJob(ctx, t.opts, service, routes)
		if err != nil {
			return nil, err
		}
		doc := uiDoc{Seed: inspectionSeed, MaxMs: maxMs, Asks: asks, Twice: true}
		if gate, close := t.of.openOutageGate(ctx); gate != nil {
			defer close()
			doc.Outage = gate
		}
		job.Workflows, job.Terminal, job.Diversity, job.Live = nil, nil, nil, ""
		job.UI = &doc
		out, err := t.of.invokeRunner(ctx, t.opts.RunnerPath, job)
		if err != nil {
			t.of.progress("this change could not be looked at again: " + t.of.hide(err.Error()))
			return nil, err
		}
		var result struct {
			UI struct {
				Looks json.RawMessage `json:"looks"`
			} `json:"ui"`
		}
		if err := json.Unmarshal(out, &result); err != nil || len(result.UI.Looks) == 0 {
			return nil, errors.New("the runner did not say what it saw")
		}
		return result.UI.Looks, nil
	}
}

// serveAgain answers the runner that asks the target branch, one request at a time.
// The look ends when whoever asked for it has gone.
func serveAgain(
	ctx context.Context, look func(context.Context, []uiinspect.Question, int64) (json.RawMessage, error),
) (*outageDoc, func(), error) {
	ctx, cancel := context.WithCancel(ctx)
	var mu sync.Mutex
	at, end, err := listenToRunner(func(w http.ResponseWriter, r *http.Request) {
		var want struct {
			Asks  []uiinspect.Question `json:"asks"`
			MaxMs int64                `json:"maxMs"`
		}
		if err := json.NewDecoder(r.Body).Decode(&want); err != nil || len(want.Asks) == 0 || want.MaxMs <= 0 {
			http.Error(w, "nothing to look for", http.StatusBadRequest)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		here, done := context.WithTimeout(ctx, min(time.Duration(want.MaxMs)*time.Millisecond+10*time.Second, askingTime))
		defer done()
		defer context.AfterFunc(r.Context(), done)()
		saw, err := look(here, want.Asks, want.MaxMs)
		if err != nil {
			http.Error(w, "it could not be looked at again", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(saw)
	})
	if err != nil {
		cancel()
		return nil, nil, err
	}
	return at, func() {
		cancel()
		end()
		// A look still going on is in the environment that comes next.
		mu.Lock()
		defer mu.Unlock()
	}, nil
}

// close takes the environment down and says on the report what it left.
func (t *targetBranch) close(ctx context.Context) {
	if t.env == nil {
		return
	}
	defer t.remove()
	c, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
	defer cancel()
	// Read before it goes. A log nobody could read lets nothing off.
	if ds, err := t.env.Decisions(ctx, -1); err == nil && t.last != nil {
		t.last.RefusedBefore = egress.Summarise(t.untilAside(ds)).Surprises
	}
	td, err := t.env.Down(c)
	if left := leftBehind(td, err); len(left) > 0 && t.last != nil {
		t.last.Leftover = append(left, Leftover{Line: "to remove it, run this where it ran: " + t.env.finishTeardown(beforeSuffix)})
		t.of.progress("the environment of the target branch was not wholly removed; run this: " + t.env.finishTeardown(beforeSuffix))
	}
}
