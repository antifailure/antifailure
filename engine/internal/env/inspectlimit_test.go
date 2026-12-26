package env

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/uiinspect"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A process that never ends, started the way invokeRunner starts the runner.
func neverEnds(ctx context.Context) ([]byte, error) {
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, "sleep", "600")
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// requireNotJudged reads the answer the way the engine reads any runner's, and
// wants a run that is not a pass and that lists the inspection as unfinished.
func requireNotJudged(t *testing.T, out []byte) {
	t.Helper()
	var doc struct {
		UI json.RawMessage `json:"ui"`
	}
	require.NoError(t, json.Unmarshal(out, &doc))
	rep, err := uiinspect.Decode(doc.UI)
	require.NoError(t, err)
	require.NotNil(t, rep)
	require.Equal(t, "blocked", rep.Verdict)
	require.Contains(t, rep.Detail, "the interface was not judged")
	require.Equal(t, []string{
		"The inspection of the interface stopped before the end",
		"Did not finish the inspection. What it had found by then is lost.",
	}, uiinspect.Unfinished(rep))
}

func TestAnInspectionThatNeverEndsIsEndedAndSaysSo(t *testing.T) {
	began := time.Now()
	out, err := endAfter(t.Context(), 300*time.Millisecond, neverEnds)
	require.Less(t, time.Since(began), 30*time.Second)
	require.NoError(t, err)
	requireNotJudged(t, out)
}

func TestAnInspectionThatEndsKeepsItsAnswer(t *testing.T) {
	out, err := endAfter(t.Context(), time.Minute, func(context.Context) ([]byte, error) { return []byte("report"), nil })
	require.NoError(t, err)
	require.Equal(t, "report", string(out))

	own := errors.New("the runner is missing")
	_, err = endAfter(t.Context(), time.Minute, func(context.Context) ([]byte, error) { return nil, own })
	require.Equal(t, own, err, "a failure of its own was reported as being too slow")
}

func TestAPersonWhoStopsAnInspectionIsNotToldItWasTooSlow(t *testing.T) {
	ctx, stop := context.WithCancel(t.Context())
	time.AfterFunc(100*time.Millisecond, stop)
	_, err := endAfter(ctx, time.Minute, neverEnds)
	require.Error(t, err)
	require.NotContains(t, err.Error(), "had not ended")
}

// Through invokeRunner, so that the limit cannot be written and called by nobody.
func TestTheRunnerOfAnInspectionIsGivenTheLimitAndAnyOtherIsNot(t *testing.T) {
	entry := filepath.Join(t.TempDir(), "main.ts")
	require.NoError(t, os.WriteFile(entry, []byte("setInterval(() => {}, 1000);\n"), 0o600))
	o, err := New(Options{Root: t.TempDir(), Branch: "main", Clock: clock.New(), Redactor: redact.New(), Manifest: &schema.Manifest{Name: "app"}})
	require.NoError(t, err)
	was := inspectionPatience
	inspectionPatience = time.Second
	t.Cleanup(func() { inspectionPatience = was })

	out, err := o.invokeRunner(t.Context(), entry, jobDocument{Artifacts: t.TempDir(), UI: &uiDoc{MaxMs: 100}})
	require.NoError(t, err)
	requireNotJudged(t, out)

	short, stop := context.WithTimeout(t.Context(), 4*time.Second)
	defer stop()
	_, err = o.invokeRunner(short, entry, jobDocument{Artifacts: t.TempDir()})
	require.Error(t, err)
	require.NotContains(t, err.Error(), "the interface was not judged", "a job with no inspection was given its limit")
	require.Error(t, short.Err(), "it was ended before the caller asked")
}

// A runner that is told to stop closes its browser. One that was killed outright
// could not, and a child that held its output held the engine as well.
func TestARunnerThatIsStoppedCanCleanUpAndCannotHoldTheEngine(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows has no signal to ask with, so a runner there is killed")
	}
	left := filepath.Join(t.TempDir(), "cleaned")
	entry := filepath.Join(t.TempDir(), "main.ts")
	require.NoError(t, os.WriteFile(entry, []byte(`
import { spawn } from 'node:child_process';
import { writeFileSync } from 'node:fs';
spawn('sleep', ['90'], { stdio: 'inherit' });
process.on('SIGTERM', () => { writeFileSync(`+"`"+left+"`"+`, 'yes'); process.exit(0); });
setInterval(() => {}, 1000);
`), 0o600))
	o, err := New(Options{Root: t.TempDir(), Branch: "main", Clock: clock.New(), Redactor: redact.New(), Manifest: &schema.Manifest{Name: "app"}})
	require.NoError(t, err)
	ctx, stop := context.WithTimeout(t.Context(), 4*time.Second)
	defer stop()
	began := time.Now()
	_, err = o.invokeRunner(ctx, entry, jobDocument{Artifacts: t.TempDir()})
	require.Error(t, err)
	require.FileExists(t, left, "it was killed before it could close anything")
	require.Less(t, time.Since(began), 4*time.Second+runnerGrace+10*time.Second)
}

func TestTheLimitIsBehindTheRunnersOwn(t *testing.T) {
	// The runner stops itself five minutes after its time at the latest.
	for _, given := range []time.Duration{time.Minute, 3 * time.Minute, time.Hour} {
		var until time.Time
		_, err := withinInspectionLimit(t.Context(), given, func(ctx context.Context) ([]byte, error) {
			until, _ = ctx.Deadline()
			return nil, nil
		})
		require.NoError(t, err)
		require.Greater(t, time.Until(until), given+10*time.Minute)
	}
}
