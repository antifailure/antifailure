package env

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/runtime/logline"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

// oneWorker is a worker and its log, in the pieces Docker wrote it in.
type oneWorker struct {
	pieces []string
	dead   bool
	logErr error
}

var workerBegan = time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

func (w *oneWorker) ServiceInstances(context.Context, string) ([]provider.ServiceInstance, error) {
	in := provider.ServiceInstance{Service: "worker", Kind: "worker", ID: "w", Name: "worker", Running: !w.dead, StartedAt: workerBegan}
	if w.dead {
		in.Ended = &provider.ServiceEnd{ExitCode: 1, StartedAt: workerBegan, At: workerBegan.Add(time.Second)}
	}
	return []provider.ServiceInstance{in}, nil
}

func (w *oneWorker) ServiceLog(_ context.Context, _ string, in provider.ServiceInstance, _ bool,
	from provider.LogPosition, line func(time.Time, string) error,
) (provider.LogPosition, error) {
	if w.logErr != nil {
		return from, w.logErr
	}
	var log bytes.Buffer
	for i, piece := range w.pieces {
		text := workerBegan.Add(time.Duration(i+1)*time.Millisecond).Format(time.RFC3339Nano) + " " + piece
		head := make([]byte, 8)
		head[0] = 1
		binary.BigEndian.PutUint32(head[4:], uint32(len(text)))
		log.Write(head)
		log.WriteString(text)
	}
	return logline.ReadDocker(&log, from, !in.Running, line)
}

// said is all that a reader of the run gets: the finding, the JSON output and the
// comment on the pull request.
func said(t *testing.T, w *ServiceWatch) string {
	t.Helper()
	findings, notes := servicehealth.Findings(w.Reading(), nil, report.Configure(nil))
	require.Len(t, findings, 1)
	run := report.Run{Findings: findings, Notes: notes}
	out, err := json.Marshal(run)
	require.NoError(t, err)
	return findings[0].Title + "\n" + findings[0].Detail + "\n" + string(out) + "\n" + run.Markdown()
}

// Nothing in this process looked a value up before the services are watched, as in
// af test on a copy that af up started.
func TestAServiceThatPrintsItsKeyAndDiesDoesNotPutItInTheReport(t *testing.T) {
	watched := func(t *testing.T, key string, src *oneWorker) (*Orchestrator, *ServiceWatch) {
		o := leakOrchestrator(t, secrets.NewChain(secrets.NewProvidedSource("test", map[string]string{"SIGNING": key})))
		return o, o.watchThrough(context.Background(), src, func() {})
	}
	for name, c := range map[string]struct{ key, line, shown string }{
		"a key of five characters":           {"q7Kz2", "q7Kz2", "[redacted]"},
		"a key of six characters":            {"8k2qz1", "8k2qz1", "[redacted]"},
		"with a colour code in it":           {"8k2qz1", "8k2\x1b[31mqz1\x1b[0m", "[redacted]"},
		"a long key, that nobody registered": {plantedKey, plantedKey, "[redacted]"},
		"a part of a longer word":            {"8k2qz1", "batch 8k2qz1x lost", "batch 8k2qz1x lost"},
	} {
		check := func(t *testing.T, w *ServiceWatch) {
			got := said(t, w)
			require.Contains(t, got, "It wrote: "+c.shown)
			if c.shown == "[redacted]" {
				require.NotContains(t, got, c.key)
			}
		}
		t.Run(name+", dead at the first look", func(t *testing.T) {
			_, w := watched(t, c.key, &oneWorker{pieces: []string{c.line + "\n"}, dead: true})
			check(t, w)
		})
		t.Run(name+", divided between two looks", func(t *testing.T) {
			for at := 1; at < len(c.line); at++ {
				src := &oneWorker{pieces: []string{c.line[:at]}}
				_, w := watched(t, c.key, src)
				src.pieces, src.dead = append(src.pieces, c.line[at:]+"\n"), true
				w.Look(context.Background(), servicehealth.Repeated)
				check(t, w)
			}
		})
	}

	t.Run("a password that the run learns after the line was read", func(t *testing.T) {
		o, w := watched(t, "8k2qz1", &oneWorker{pieces: []string{"Pw4xyz\n"}, dead: true})
		require.Contains(t, said(t, w), "Pw4xyz", "the control: nobody knows it yet")
		o.learnSecrets(context.Background(), []personaDoc{{Name: "ada", Password: "Pw4xyz"}})
		require.NotContains(t, said(t, w), "Pw4xyz")
	})

	t.Run("the reason a log could not be read", func(t *testing.T) {
		src := &oneWorker{logErr: errors.New("refused for 8k2qz1 and Pw4xyz")}
		o, w := watched(t, "8k2qz1", src)
		require.Equal(t, "refused for [redacted] and Pw4xyz", w.Watcher.Reading().Unread[0].Why, "it is never kept")
		o.learnSecrets(context.Background(), []personaDoc{{Name: "ada", Password: "Pw4xyz"}})
		got := said(t, w)
		require.Contains(t, got, "refused for [redacted] and [redacted]")
		require.False(t, strings.Contains(got, "8k2qz1") || strings.Contains(got, "Pw4xyz"))
	})
}

// A line is cut after it was cleaned, so no half of a short key is left at the cut.
func TestAShortKeyAtTheCutOfALongLineLeavesNoHalf(t *testing.T) {
	o := leakOrchestrator(t, secrets.NewChain(secrets.NewProvidedSource("test", map[string]string{"SIGNING": "8k2qz1"})))
	w := o.watchThrough(context.Background(), &oneWorker{pieces: []string{strings.Repeat("x ", 998) + "8k2qz1 and on\n"}, dead: true}, func() {})
	lines := w.Reading().Events[0].Lines
	require.Len(t, lines, 1)
	require.True(t, strings.HasSuffix(lines[0], "x [re…"), lines[0][len(lines[0])-20:])
}

// closesAfter is a store that answers for a while and then cannot be read.
type closesAfter struct {
	secrets.Source
	answers int
}

func (c *closesAfter) Lookup(ctx context.Context, name string) (secrets.Value, bool, error) {
	if c.answers--; c.answers < 0 {
		return secrets.Value{}, false, errors.New("the store is closed for 8k2qz1")
	}
	return c.Source.Lookup(ctx, name)
}

// af up could read the value and started the worker with it. The process that writes
// the report cannot, so it does not know what to take out.
func TestNoLineIsQuotedWhenADeclaredValueCouldNotBeRead(t *testing.T) {
	store := &closesAfter{Source: secrets.NewProvidedSource("test", map[string]string{"SIGNING": "8k2qz1", "EXTRA": "7h3tw9"}), answers: 2}
	reading := func() (*ServiceWatch, string) {
		src := &oneWorker{pieces: []string{"Error: no queue\n", "8k2qz1\n"}, dead: true}
		w := leakOrchestrator(t, secrets.NewChain(store)).watchThrough(context.Background(), src, func() {})
		return w, said(t, w)
	}
	_, got := reading()
	require.Contains(t, got, "It wrote: Error: no queue / [redacted]", "the control: both values could be read")

	w, got := reading()
	findings, _ := servicehealth.Findings(w.Reading(), nil, report.Configure(nil))
	require.Equal(t, servicehealth.RuleCrashed, findings[0].Rule)
	require.Equal(t, report.LevelFail, findings[0].Level)
	require.NotContains(t, got, "8k2qz1")
	require.NotContains(t, got, "no queue")
	require.Contains(t, got, "What it wrote is not shown, because no value could be read for EXTRA, SIGNING, so none could be hidden.")
	require.Equal(t, w.Watcher.Reading().Events[0].Signature, w.Reading().Events[0].Signature, "it is compared with the base as before")

	o := &Orchestrator{unreadSecrets: []string{"A", "B", "C", "D", "E"}}
	require.Equal(t, "no value could be read for A, B, C and 2 more, so none could be hidden", o.withheld())
}
