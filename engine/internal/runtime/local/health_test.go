package local_test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/moby/moby/api/types/events"
	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/conformance"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/servicehealth"
	"github.com/antifailure/antifailure/engine/internal/servicehealth/healthtest"
)

func TestAServiceThatFailsIsToldFromOneThatWasStopped(t *testing.T) {
	r := requireRuntime(t)
	id := envID(t, r, "health")
	saidWhenRed(t, id, "hungry")
	healthtest.Run(t, r, id, conformance.DefaultShellImage, behaves, false, func() string { return askDocker(t, id, "hungry").rule() })

	// Docker does not name every memory kill, and the engine passes on what Docker
	// says. So the kill is repeated until Docker has named one, and that one has to
	// be told as out of memory.
	round := 0
	answers := untilNamed(askDocker(t, id, "hungry"), func() dockerAnswer {
		round++
		var answer dockerAnswer
		require.True(t, t.Run(fmt.Sprintf("again %d", round), func(t *testing.T) {
			id := envID(t, r, fmt.Sprintf("hungry%d", round))
			saidWhenRed(t, id, "hungry")
			healthtest.Alone(t, r, id, healthtest.Hungry(conformance.DefaultShellImage, behaves), nil,
				func() string { return askDocker(t, id, "hungry").rule() })
			answer = askDocker(t, id, "hungry")
		}))
		return answer
	})
	for _, a := range answers {
		t.Log(a)
	}
	require.True(t, answers[len(answers)-1].OutOfMemory, "Docker named none of %d memory kills, so nothing shows that the engine passes it on", len(answers))
}

// A kill from outside has the exit code of a memory kill, and Docker does not blame
// memory for it. The engine must not either.
func TestAServiceKilledFromOutsideIsNotOutOfMemory(t *testing.T) {
	r := requireRuntime(t)
	id := envID(t, r, "killed")
	saidWhenRed(t, id, "hungry")
	// It would take too much memory too, but it is killed long before that.
	spec := healthtest.Hungry(conformance.DefaultShellImage, 15*time.Minute)
	healthtest.Alone(t, r, id, spec, func() {
		cli, err := dockerutil.Client()
		require.NoError(t, err)
		defer func() { _ = cli.Close() }()
		_, err = cli.ContainerKill(context.Background(), askDocker(t, id, "hungry").ID, client.ContainerKillOptions{Signal: "KILL"})
		require.NoError(t, err)
	}, func() string { return servicehealth.RuleStopped })
	answer := askDocker(t, id, "hungry")
	require.False(t, answer.OutOfMemory, answer)
	require.Equal(t, 137, answer.ExitCode, answer)
}

// behaves is how long a service behaves before it ends.
const behaves = 15 * time.Second

// mostKills is how often a memory kill is repeated until Docker names one.
const mostKills = 5

// dockerAnswer is what Docker itself says about a container, without the engine.
type dockerAnswer struct {
	ID          string
	OutOfMemory bool
	ExitCode    int
	Status      string
	Started     string
	Finished    string
}

func (a dockerAnswer) String() string {
	return fmt.Sprintf("state of %.12s: OOMKilled=%v exit code=%d status=%s started=%s finished=%s",
		a.ID, a.OutOfMemory, a.ExitCode, a.Status, a.Started, a.Finished)
}

// rule is the one rule the engine has to give a service that was killed for memory,
// when this is all that Docker says about it. An answer that fits no such kill gives
// a text that no engine says, so the test is red.
func (a dockerAnswer) rule() string {
	switch {
	case a.OutOfMemory:
		return servicehealth.RuleOutOfMemory
	case a.ExitCode == 137:
		return servicehealth.RuleStopped
	}
	return "was not killed, " + a.String()
}

// untilNamed repeats a memory kill until Docker has named one, and gives every answer.
func untilNamed(first dockerAnswer, again func() dockerAnswer) []dockerAnswer {
	answers := []dockerAnswer{first}
	for len(answers) <= mostKills && !answers[len(answers)-1].OutOfMemory {
		answers = append(answers, again())
	}
	return answers
}

func TestWhatDockerSaysDecidesWhatIsExpected(t *testing.T) {
	for name, tc := range map[string]struct {
		says dockerAnswer
		want string
	}{
		"named":                    {dockerAnswer{OutOfMemory: true, ExitCode: 137}, servicehealth.RuleOutOfMemory},
		"named, with its own code": {dockerAnswer{OutOfMemory: true, ExitCode: 1}, servicehealth.RuleOutOfMemory},
		"killed and not named":     {dockerAnswer{ExitCode: 137}, servicehealth.RuleStopped},
		"told to stop":             {dockerAnswer{ExitCode: 143}, "was not killed"},
		"a code of its own":        {dockerAnswer{ExitCode: 1}, "was not killed"},
		"still running":            {dockerAnswer{Status: "running"}, "was not killed"},
	} {
		t.Run(name, func(t *testing.T) {
			got, _, _ := strings.Cut(tc.says.rule(), ",")
			require.Equal(t, tc.want, got)
		})
	}
}

func TestAMemoryKillIsRepeatedUntilDockerNamesOne(t *testing.T) {
	for name, tc := range map[string]struct {
		// namedAt is the kill that Docker names, counted from 0. -1 is none.
		namedAt, kills int
		named          bool
	}{
		"the first":            {0, 1, true},
		"the second":           {1, 2, true},
		"the last that counts": {mostKills, mostKills + 1, true},
		"none":                 {-1, mostKills + 1, false},
	} {
		t.Run(name, func(t *testing.T) {
			kill := 0
			answers := untilNamed(dockerAnswer{ExitCode: 137, OutOfMemory: tc.namedAt == 0}, func() dockerAnswer {
				kill++
				return dockerAnswer{ExitCode: 137, OutOfMemory: kill == tc.namedAt}
			})
			require.Len(t, answers, tc.kills)
			require.Equal(t, tc.named, answers[len(answers)-1].OutOfMemory)
		})
	}
}

// askDocker asks about the one container of a service.
func askDocker(t *testing.T, envID, service string) dockerAnswer {
	t.Helper()
	cli, err := dockerutil.Client()
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	answers, err := dockerAnswers(ctx, cli, envID, service)
	require.NoError(t, err)
	require.Len(t, answers, 1, "containers of "+service)
	return answers[0]
}

func dockerAnswers(ctx context.Context, cli *client.Client, envID, service string) ([]dockerAnswer, error) {
	list, err := cli.ContainerList(ctx, client.ContainerListOptions{All: true, Filters: dockerutil.EnvFilter(envID)})
	if err != nil {
		return nil, err
	}
	var out []dockerAnswer
	for _, c := range list.Items {
		if c.Labels[dockerutil.LabelService] != service {
			continue
		}
		insp, err := cli.ContainerInspect(ctx, c.ID, client.ContainerInspectOptions{})
		if err != nil {
			return out, err
		}
		s := insp.Container.State
		if s == nil {
			return out, fmt.Errorf("Docker gave no state for %.12s", c.ID)
		}
		out = append(out, dockerAnswer{ID: c.ID, OutOfMemory: s.OOMKilled, ExitCode: s.ExitCode,
			Status: string(s.Status), Started: s.StartedAt, Finished: s.FinishedAt})
	}
	return out, nil
}

// saidWhenRed prints what Docker itself said about a service when the test fails.
// Docker sometimes ends a container at its memory limit and never says so, and
// without its own answer that looks the same as an engine that did not listen.
// It decides nothing. Call it after envID, so that it runs before the environment is gone.
func saidWhenRed(t *testing.T, envID, service string) {
	t.Helper()
	cli, err := dockerutil.Client()
	require.NoError(t, err)
	ctx, stop := context.WithCancel(context.Background())
	// Listened to from the start, because the daemon keeps only its last few
	// events and other tests make many.
	stream := cli.Events(ctx, client.EventsListOptions{Filters: dockerutil.EnvFilter(envID)})
	var mu sync.Mutex
	var heard []string
	note := func(line string) {
		mu.Lock()
		defer mu.Unlock()
		heard = append(heard, line)
	}
	go func() {
		for {
			select {
			case m := <-stream.Messages:
				if m.Type == events.ContainerEventType && m.Actor.Attributes[dockerutil.LabelService] == service {
					line := clockTime(time.Unix(0, m.TimeNano)) + " " + string(m.Action)
					if code := m.Actor.Attributes["exitCode"]; code != "" {
						line += " exit code " + code
					}
					note(line)
				}
			case err := <-stream.Err:
				if ctx.Err() == nil {
					note(clockTime(time.Now()) + " the events stopped here: " + fmt.Sprint(err))
				}
				return
			case <-ctx.Done():
				return
			}
		}
	}()
	t.Cleanup(func() {
		defer func() { stop(); _ = cli.Close() }()
		if !t.Failed() {
			return
		}
		ask, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		out := []string{"what Docker says about " + service + ", asked at " + clockTime(time.Now())}
		out = append(out, dockerState(ask, cli, envID, service)...)
		mu.Lock()
		out = append(out, "events: "+strings.Join(heard, "; "))
		mu.Unlock()
		t.Log(strings.Join(append(out, dockerBuild(ask, cli)...), "\n"))
	})
}

func clockTime(at time.Time) string { return at.UTC().Format("15:04:05.000000") }

func dockerState(ctx context.Context, cli *client.Client, envID, service string) []string {
	answers, err := dockerAnswers(ctx, cli, envID, service)
	var out []string
	for _, a := range answers {
		out = append(out, a.String())
	}
	if err != nil {
		return append(out, "state: not known, "+err.Error())
	}
	if len(out) == 0 {
		return []string{"state: Docker has no container of it"}
	}
	return out
}

func dockerBuild(ctx context.Context, cli *client.Client) []string {
	var out []string
	if info, err := cli.Info(ctx, client.InfoOptions{}); err != nil {
		out = append(out, "cgroup driver: not known, "+err.Error())
	} else {
		out = append(out, fmt.Sprintf("cgroup driver: %s, cgroup version %s, kernel %s",
			info.Info.CgroupDriver, info.Info.CgroupVersion, info.Info.KernelVersion))
	}
	version, err := cli.ServerVersion(ctx, client.ServerVersionOptions{})
	if err != nil {
		return append(out, "versions: not known, "+err.Error())
	}
	parts := []string{"Docker " + version.Version}
	for _, c := range version.Components {
		parts = append(parts, c.Name+" "+c.Version)
	}
	return append(out, "versions: "+strings.Join(parts, ", "))
}
