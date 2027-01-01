package env

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"time"

	"github.com/antifailure/antifailure/engine/internal/coverage"
	"github.com/antifailure/antifailure/engine/internal/runtime/local"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
)

const (
	// refusedTime is the longest the questions about wrong answers of one web service
	// may take, the start of the environment not counted.
	refusedTime = time.Minute
	// refusedLeast is what has to be left of the run for them to be asked at all, and
	// refusedMost the longest all of them take, with the start.
	refusedLeast = 4 * time.Minute
	refusedMost  = 10 * time.Minute
)

// refusedContext is the time they get: half of what is left, so that the rest of the run
// has the other half. ok is false when that is too little.
func refusedContext(ctx context.Context) (asking context.Context, done context.CancelFunc, ok bool) {
	most := refusedMost
	if end, has := ctx.Deadline(); has {
		left := time.Until(end)
		if left < refusedLeast {
			return nil, func() {}, false
		}
		most = min(most, left/2)
	}
	asking, done = context.WithTimeout(ctx, most)
	return asking, done, true
}

// untilAside are the calls the target branch made before it was asked about wrong answers.
// The report names a host only when the target branch asked for it by itself.
func (t *targetBranch) untilAside(ds []local.Decision) []local.Decision {
	if t.aside.IsZero() {
		return ds
	}
	return slices.DeleteFunc(slices.Clone(ds), func(d local.Decision) bool { return !d.At.Before(t.aside) })
}

// askRefused asks the version before the change whether it refused the wrong answers the
// change took. Only a refusal it was seen to make reaches the report. Whatever else
// happens here is a line of the progress, and nothing else.
func (t *targetBranch) askRefused(
	ctx context.Context, service string, routes []coverage.Route, rep *uiinspect.Report, taken []int,
) {
	if t.last == nil {
		t.last = rep
	}
	if t.aside.IsZero() {
		t.aside = time.Now()
	}
	if !t.begun {
		t.begun = true
		t.start(ctx)
	}
	if t.notCompared != "" || t.failed != "" || t.env == nil {
		return
	}
	var asks []uiinspect.Question
	for _, i := range taken {
		asks = append(asks, uiinspect.Question{Key: strconv.Itoa(i), Ask: rep.Taken[i].Ask})
	}
	t.of.progress(fmt.Sprintf("asking the target branch whether it refused %d of the wrong answers this change takes", len(asks)))
	job, err := t.env.inspectionJob(ctx, t.opts, service, routes)
	if err != nil {
		t.of.progress("the target branch was not asked about them: " + t.of.hide(err.Error()))
		return
	}
	job.Workflows, job.Terminal, job.Diversity, job.Live = nil, nil, nil, ""
	job.UI = &uiDoc{Seed: inspectionSeed, MaxMs: refusedTime.Milliseconds(), Refusals: asks}
	// The runner keeps its own time. This is for one that does not come back.
	here, done := context.WithTimeout(ctx, refusedTime+time.Minute)
	defer done()
	out, err := t.env.invokeRunner(here, t.opts.RunnerPath, job)
	if err != nil {
		t.of.progress("the target branch did not answer about them: " + t.of.hide(err.Error()))
		return
	}
	var result struct {
		UI json.RawMessage `json:"ui"`
	}
	if json.Unmarshal(out, &result) != nil {
		return
	}
	answers := uiinspect.DecodeAnswers(result.UI)
	for _, i := range taken {
		if a, ok := answers[strconv.Itoa(i)]; ok {
			a.Why = t.of.hide(a.Why)
			rep.WasRefused(i, a)
		}
	}
}
