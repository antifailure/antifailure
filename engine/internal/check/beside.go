package check

import (
	"context"
	"sync"
)

// Notes on a check that failed while others ran and was then run alone.
const (
	notePassedAlone = "failed while other checks ran and passed when it ran again alone, and that second answer counts"
	noteFailedAlone = "failed while other checks ran and failed again when it ran alone"
)

// runBeside runs the checks marked beside at the same time, at most AtOnce of
// them, and the others one after another in their order, as they run without it.
// A check does not wait for a beside one that is listed before it.
//
// The project says which checks may do this. Nothing here works it out: a check
// that reads what another one writes gives a wrong answer, and there is no safe
// way to see that from outside.
//
// A beside check that fails is run once more when every other has ended, and that
// answer counts. The failure may be a port two of them wanted.
func (r *Runner) runBeside(ctx context.Context, specs []Spec) []Result {
	results := make([]Result, len(specs))
	run := func(i int) { results[i] = r.inTurn(ctx, specs[i:i+1])[0] }
	var ordered, beside []int
	for i, s := range specs {
		if s.Beside {
			beside = append(beside, i)
		} else {
			ordered = append(ordered, i)
		}
	}

	slots := make(chan struct{}, r.AtOnce)
	var wg sync.WaitGroup
	start := func(work func()) {
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			work()
		}()
	}
	if len(ordered) > 0 {
		start(func() {
			for _, i := range ordered {
				run(i)
			}
		})
	}
	for _, i := range beside {
		start(func() { run(i) })
	}
	wg.Wait()

	for _, i := range beside {
		if results[i].Verdict != VerdictFail || len(specs) == 1 || ctx.Err() != nil {
			continue
		}
		first := results[i]
		run(i)
		switch results[i].Verdict {
		case VerdictPass:
			results[i].Note = notePassedAlone
		case VerdictFail:
			results[i].Note = noteFailedAlone
		default:
			// The run was stopped during the second one, so the first answer is the
			// only one there is.
			results[i] = first
		}
	}
	return results
}
