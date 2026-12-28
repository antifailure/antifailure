package servicehealth

import (
	"cmp"
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

var t0 = time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)

func at(seconds float64) time.Time { return t0.Add(time.Duration(seconds * float64(time.Second))) }

type logLine struct {
	at   float64
	text string
}

// fake is a runtime whose state a test changes between looks.
type fake struct {
	clock    float64
	in       []provider.ServiceInstance
	logs     map[string][]logLine
	previous map[string][]logLine
	listErr  error
	logErr   map[string]error
}

func newFake(in ...provider.ServiceInstance) *fake {
	return &fake{in: in, logs: map[string][]logLine{}, previous: map[string][]logLine{}, logErr: map[string]error{}}
}

func (f *fake) now() time.Time { return at(f.clock) }

func (f *fake) ServiceInstances(context.Context, string) ([]provider.ServiceInstance, error) {
	return f.in, f.listErr
}

func (f *fake) ServiceLog(_ context.Context, _ string, in provider.ServiceInstance, ended bool,
	pos provider.LogPosition, line func(time.Time, string) error,
) (provider.LogPosition, error) {
	if err := f.logErr[in.ID]; err != nil {
		return pos, err
	}
	from := f.logs
	if ended && in.Running {
		from = f.previous
	}
	for _, l := range from[in.ID] {
		if at(l.at).After(pos.Out) {
			pos.Out = at(l.at)
			if err := line(at(l.at), l.text); err != nil {
				return pos, err
			}
		}
	}
	return pos, nil
}

func running(service, kind string) provider.ServiceInstance {
	return provider.ServiceInstance{Service: service, Kind: kind, ID: service, Name: service, Running: true, StartedAt: t0}
}

func ended(service, kind string, code int, when float64) provider.ServiceInstance {
	in := running(service, kind)
	in.Running = false
	in.Ended = &provider.ServiceEnd{ExitCode: code, StartedAt: t0, At: at(when)}
	return in
}

func restarted(service, kind string, code, times int, when float64) provider.ServiceInstance {
	in := ended(service, kind, code, when)
	in.Running, in.Restarts = true, times
	return in
}

// story is a service that runs at the first look and is then what became of it.
func story(t *testing.T, after provider.ServiceInstance, lines ...logLine) Reading {
	t.Helper()
	f := newFake(running(after.Service, after.Kind))
	w := Watch(f, "env", f.now, redact.New().String)
	w.Look(context.Background(), Repeated)
	f.clock, f.in = 30, []provider.ServiceInstance{after}
	f.logs[after.ID] = lines
	w.Look(context.Background(), Repeated)
	return w.Reading()
}

func rules(r Reading) []string {
	out := []string{}
	for _, e := range r.Events {
		out = append(out, e.Rule)
	}
	return out
}

func TestHowAServiceEnded(t *testing.T) {
	oom := func(code int) provider.ServiceInstance {
		in := ended("s", "worker", code, 5)
		in.Ended.OutOfMemory = true
		return in
	}
	for name, c := range map[string]struct {
		in   provider.ServiceInstance
		want []string
	}{
		"exit 1":                     {ended("s", "worker", 1, 5), []string{RuleCrashed}},
		"a segmentation fault":       {ended("s", "web", 139, 5), []string{RuleCrashed}},
		"exit 0 of a worker":         {ended("s", "worker", 0, 5), []string{RuleStopped}},
		"exit 0 of a web service":    {ended("s", "web", 0, 5), []string{RuleStopped}},
		"exit 0 of a cron job":       {ended("s", "cron", 0, 5), []string{}},
		"exit 3 of a cron job":       {ended("s", "cron", 3, 5), []string{RuleCrashed}},
		"killed and not back":        {ended("s", "worker", 137, 5), []string{RuleStopped}},
		"told to stop and not back":  {ended("s", "web", 143, 5), []string{RuleStopped}},
		"a cron job that was killed": {ended("s", "cron", 137, 5), []string{}},
		"killed for its memory":      {oom(137), []string{RuleOutOfMemory}},
		"out of memory and exit 1":   {oom(1), []string{RuleOutOfMemory}},
		"started again after a 1":    {restarted("s", "worker", 1, 2, 5), []string{RuleCrashed}},
		"started again after a 143":  {restarted("s", "worker", 143, 1, 5), []string{}},
		"still running":              {running("s", "worker"), []string{}},
	} {
		t.Run(name, func(t *testing.T) { require.Equal(t, c.want, rules(story(t, c.in))) })
	}
}

func TestTheOrderThingsHappenIn(t *testing.T) {
	ctx := context.Background()
	t.Run("ended before anybody looked", func(t *testing.T) {
		f := newFake(ended("s", "worker", 1, 1))
		f.logs["s"] = []logLine{{0.5, "no queue"}}
		w := Watch(f, "env", f.now, redact.New().String)
		w.Look(ctx, Repeated)
		w.Look(ctx, Repeated)
		r := w.Reading()
		require.Equal(t, []string{RuleCrashed}, rules(r), "one end is one event, however often it is seen")
		require.Equal(t, []string{"no queue"}, r.Events[0].Lines)
	})
	t.Run("restarted while the environment came up", func(t *testing.T) {
		f := newFake(restarted("s", "worker", 1, 3, 1))
		w := Watch(f, "env", f.now, redact.New().String)
		w.Look(ctx, Repeated)
		w.Look(ctx, Repeated)
		require.Empty(t, w.Reading().Events)
		f.in = []provider.ServiceInstance{restarted("s", "worker", 1, 5, 9)}
		w.Look(ctx, Repeated)
		require.Equal(t, 2, w.Reading().Events[0].Restarts, "only the restarts since the start")
	})
	t.Run("what it wrote before the start is not judged", func(t *testing.T) {
		f := newFake(running("s", "web"))
		f.logs["s"] = []logLine{{1, "[FATAL] warming up"}, {2, "panic: early"}}
		w := Watch(f, "env", f.now, redact.New().String)
		w.Look(ctx, Repeated)
		f.logs["s"] = append(f.logs["s"], logLine{3, "goroutine 1 [running]:"})
		w.Look(ctx, Repeated)
		require.Empty(t, w.Reading().Events)
		f.logs["s"] = append(f.logs["s"], logLine{4, "[FATAL] for real"})
		w.Look(ctx, Repeated)
		w.Look(ctx, Repeated)
		require.Equal(t, []string{RuleLogged}, rules(w.Reading()), "and a line is read once")
	})
	t.Run("a crash and its trace on two sides of a look", func(t *testing.T) {
		f := newFake(running("s", "web"))
		w := Watch(f, "env", f.now, redact.New().String)
		w.Look(ctx, Repeated)
		f.logs["s"] = []logLine{{1, "panic: late"}}
		w.Look(ctx, Repeated)
		f.logs["s"] = append(f.logs["s"], logLine{2, "goroutine 1 [running]:"})
		w.Look(ctx, Repeated)
		require.Equal(t, []string{"panic: late"}, w.Reading().Events[0].Lines)
	})
	t.Run("the run before a restart is read for its last lines", func(t *testing.T) {
		f := newFake(running("s", "worker"))
		w := Watch(f, "env", f.now, redact.New().String)
		w.Look(ctx, Repeated)
		f.in = []provider.ServiceInstance{restarted("s", "worker", 2, 1, 5)}
		f.previous["s"] = []logLine{{4.9, "panic: gone"}, {4.95, "goroutine 1 [running]:"}}
		f.logs["s"] = []logLine{{6, "hello again"}, {7, "[FATAL] later"}}
		w.Look(ctx, Repeated)
		r := w.Reading()
		require.Equal(t, []string{RuleLogged, RuleCrashed, RuleLogged}, rules(r))
		require.Equal(t, []string{"panic: gone", "goroutine 1 [running]:"}, r.Events[1].Lines)
		require.Zero(t, r.Events[0].Count, "the end tells it")
		require.Equal(t, 1, r.Events[2].Count)
	})
	t.Run("seen after it ended and before it was started again", func(t *testing.T) {
		f := newFake(running("s", "worker"))
		w := Watch(f, "env", f.now, redact.New().String)
		w.Look(ctx, Repeated)
		f.in = []provider.ServiceInstance{ended("s", "worker", 1, 5)}
		w.Look(ctx, Repeated)
		f.in = []provider.ServiceInstance{restarted("s", "worker", 1, 1, 5)}
		f.previous["s"] = []logLine{{4.9, "[FATAL] read late"}}
		w.Look(ctx, Repeated)
		r := w.Reading()
		require.Equal(t, []string{RuleCrashed, RuleLogged}, rules(r), "one end")
		require.Equal(t, 1, r.Events[0].Restarts)
	})
	t.Run("a logged crash long before the end is its own", func(t *testing.T) {
		r := story(t, ended("s", "worker", 1, 20), logLine{3, "[FATAL] one"})
		require.Equal(t, 1, r.Events[0].Count)
		found, _ := Findings(r, nil, gate(report.LevelFail))
		require.Len(t, found, 2)
	})
	t.Run("a crash that ended with 0 is still told", func(t *testing.T) {
		found, notes := Findings(story(t, ended("s", "worker", 0, 5), logLine{4.9, "uncaughtException: no"}), nil, gate(report.LevelFail))
		require.Len(t, found, 1)
		require.Equal(t, RuleLogged, found[0].Rule)
		require.Len(t, notes, 1)
	})
}

// Docker can say that a service has ended before it says that memory was why.
func TestMemoryIsBlamedWhenTheRuntimeSaysSoLater(t *testing.T) {
	ctx := context.Background()
	for _, kind := range []string{"worker", "cron"} {
		t.Run(kind, func(t *testing.T) {
			f := newFake(running("s", kind))
			w := Watch(f, "env", f.now, redact.New().String)
			w.Look(ctx, Repeated)
			f.in = []provider.ServiceInstance{ended("s", kind, 137, 5)}
			f.logs["s"] = []logLine{{4, "one more row"}}
			w.Look(ctx, Loaded)
			require.NotContains(t, rules(w.Reading()), RuleOutOfMemory, "nobody has said so yet")

			f.in[0].Ended.OutOfMemory = true
			w.Look(ctx, Alone)
			w.Look(ctx, Alone)
			r := w.Reading()
			require.Equal(t, []string{RuleOutOfMemory}, rules(r), "one end is told once")
			require.Equal(t, Loaded, r.Events[0].Part, "it ended while load ran")
			require.Equal(t, 1, r.Events[0].Count)
			require.Equal(t, []string{"one more row"}, r.Events[0].Lines)
			require.False(t, r.Events[0].Unexplained)
		})
	}
	for kind, want := range map[string][]string{"worker": {RuleStopped}, "cron": {}} {
		t.Run("never said of a "+kind, func(t *testing.T) {
			f := newFake(running("s", kind))
			w := Watch(f, "env", f.now, redact.New().String)
			w.Look(ctx, Repeated)
			f.in = []provider.ServiceInstance{ended("s", kind, 137, 5)}
			w.Look(ctx, Repeated)
			w.Look(ctx, Repeated)
			require.Equal(t, want, rules(w.Reading()), "a kill alone does not blame memory")
		})
	}
}

func TestWhatCouldNotBeReadIsSaid(t *testing.T) {
	ctx := context.Background()
	f := newFake(running("a", "web"), running("b", "worker"))
	f.logErr["a"] = errors.New("gone")
	w := Watch(f, "env", f.now, redact.New().String)
	w.Look(ctx, Repeated)
	f.in[1] = ended("b", "worker", 1, 5)
	w.Look(ctx, Repeated)
	r := w.Reading()
	require.Len(t, r.Unread, 1, "said once")
	require.Contains(t, r.Unread[0].What, "The log of the a service could not be read")
	require.Equal(t, "gone", r.Unread[0].Why)
	require.True(t, r.Unread[0].Foreign, "the runtime said it, and not we")
	require.Equal(t, []string{RuleCrashed}, rules(r), "one log does not hide another service")

	broken := newFake()
	broken.listErr = errors.New("no daemon")
	w = Watch(broken, "env", broken.now, redact.New().String)
	w.Look(ctx, Repeated)
	require.Contains(t, w.Reading().Unread[0].Why, "no daemon")
	require.True(t, w.Reading().Unread[0].Foreign)
	broken.listErr, broken.in = nil, []provider.ServiceInstance{restarted("s", "worker", 1, 4, 1)}
	w.Look(ctx, Repeated)
	require.Empty(t, w.Reading().Events, "the first look that works is the start")
}

func TestAHugeLogIsCutAndReadOn(t *testing.T) {
	f := newFake(running("s", "web"))
	w := Watch(f, "env", f.now, redact.New().String)
	w.limit = 1 << 20
	w.Look(context.Background(), Repeated)
	big := strings.Repeat("x", 1<<18)
	for i := range 5 {
		f.logs["s"] = append(f.logs["s"], logLine{float64(i + 1), big})
	}
	f.logs["s"] = append(f.logs["s"], logLine{70, "[FATAL] at the end"})
	w.Look(context.Background(), Repeated)
	require.Empty(t, w.Reading().Events)
	require.Contains(t, w.Reading().Unread[0].Why, "more than 1 MB")
	require.False(t, w.Reading().Unread[0].Foreign, "our own words may go anywhere")
	require.Equal(t, map[string]bool{"s": true}, w.Reading().Services)
	found, _ := Findings(w.Reading(), nil, report.Policy{ServiceCrash: report.LevelFail, Unevaluated: report.LevelFail})
	require.Len(t, found, 1)
	require.Equal(t, report.LevelWarn, found[0].Level, "it was read, and a lot of log is no crash")
	require.True(t, found[0].NotChecked)
	require.Contains(t, found[0].Title, "Not all of the log")
	f.logErr["s"] = errors.New("gone")
	w.Look(context.Background(), Repeated)
	require.Len(t, w.Reading().Unread, 2, "a log nobody could read is still said")
	delete(f.logErr, "s")
	w.Look(context.Background(), Repeated)
	require.Equal(t, []string{RuleLogged}, rules(w.Reading()))
}

func TestComparedWithTheBase(t *testing.T) {
	died := func() Reading { return story(t, ended("s", "worker", 1, 5), logLine{4, "bye"}) }
	logged := func(line string) Reading { return story(t, running("s", "web"), logLine{4, line}) }
	quiet := Reading{Watched: time.Minute}
	alone := died()
	alone.Events[0].Part = Alone
	both := died()
	both.Events = append(both.Events, alone.Events[0])
	loaded := died()
	loaded.Events[0].Part = Loaded

	for name, c := range map[string]struct {
		change Reading
		base   *Reading
		level  report.Level
		says   string
	}{
		"the base kept running":                {died(), &quiet, report.LevelFail, "The base branch did not do this."},
		"no base":                              {died(), nil, report.LevelFail, "was not measured"},
		"a base not watched as long":           {died(), &Reading{Watched: 2 * time.Second}, report.LevelFail, "watched for only 2s"},
		"the base dies too":                    {died(), ptr(died()), report.LevelWarn, "as it does on the base branch"},
		"the base dies too, with new settings": {died(), ptr(withSettings(died())), report.LevelFail, "but it ran with the settings of this change, and x is different"},
		"the base dies too, in the same image": {died(), ptr(withImage(died(), "s")), report.LevelFail, "set external: true"},
		"another service has an image":         {died(), ptr(withImage(died(), "other")), report.LevelWarn, "as it does on the base branch"},
		"a new line":                           {logged("[FATAL] a"), ptr(logged("[FATAL] b")), report.LevelFail, "did not do this"},
		"the same line with other numbers": {logged("[FATAL] job 17 at 0xc000 failed"),
			ptr(logged("[FATAL] job 4 at 0xd1 failed")), report.LevelWarn, "as it does on the base branch"},
		"a base whose log was not read":     {logged("[FATAL] a"), &Reading{Watched: time.Minute, Unread: []Unread{{Service: "s"}}}, report.LevelWarn, "could not be read"},
		"a base nobody could list":          {logged("[FATAL] a"), &Reading{Watched: time.Minute, Unread: []Unread{{}}}, report.LevelWarn, "could not be read"},
		"another service's log on the base": {logged("[FATAL] a"), &Reading{Watched: time.Minute, Unread: []Unread{{Service: "other"}}}, report.LevelFail, "did not do this"},
		"a part the base does not get":      {alone, &quiet, report.LevelWarn, "was not driven through that part"},
		"while load ran beside it":          {loaded, &quiet, report.LevelWarn, "Load was running at the time"},
		"in a repeated part and in another": {both, &quiet, report.LevelFail, "did not do this"},
	} {
		t.Run(name, func(t *testing.T) {
			found, notes := Findings(c.change, c.base, gate(report.LevelFail))
			require.Len(t, found, 1)
			require.Empty(t, notes)
			require.Equal(t, c.level, found[0].Level)
			require.Contains(t, found[0].Title+" "+found[0].Detail, c.says)
			require.True(t, found[0].FromPage, "a log line is not markup")
			require.Equal(t, "s", found[0].Where)
		})
	}

	found, notes := Findings(died(), nil, gate(report.LevelIgnore))
	require.Empty(t, found)
	require.Empty(t, notes)
	found, _ = Findings(died(), nil, gate(report.LevelWarn))
	require.Equal(t, report.LevelWarn, found[0].Level)
}

func withImage(r Reading, service string) Reading {
	r.Published = []string{service}
	return r
}

func withSettings(r Reading) Reading {
	r.Settings = "x is different"
	return r
}

// Docker sometimes ends a container at its memory limit and never says so. The
// same end then has a reason on one side and none on the other.
func TestAMemoryKillWithoutItsNameIsNotBlamedOnTheChange(t *testing.T) {
	end := func(code int, memory bool) Reading {
		in := ended("s", "worker", code, 5)
		in.Ended.OutOfMemory = memory
		return story(t, in)
	}
	named, nameless := end(137, true), end(137, false)
	require.Equal(t, []string{RuleOutOfMemory}, rules(named))
	require.Equal(t, []string{RuleStopped}, rules(nameless))
	elsewhere := end(137, true)
	elsewhere.Events[0].Service = "other"
	short := end(137, true)
	short.Watched = 2 * time.Second
	stuck := end(137, true)
	stuck.DroveLess = "a workflow did not finish"
	aside := end(137, false)
	aside.Events[0].Part = Alone
	quiet := Reading{Watched: time.Minute}

	const mayBeOlder = "so this may be older than the change."
	for name, c := range map[string]struct {
		change, base Reading
		level        report.Level
		notChecked   bool
		says         string
	}{
		"only the base has the reason": {nameless, named, report.LevelWarn, false,
			"On the base branch it ran out of memory and ended with the same exit code, " + mayBeOlder},
		"only the change has the reason": {named, nameless, report.LevelWarn, false,
			"On the base branch it was killed with the same exit code and no reason was given, " + mayBeOlder},
		"a base that ended early":     {nameless, short, report.LevelWarn, false, "On the base branch it ran out of memory"},
		"a base that was driven less": {nameless, stuck, report.LevelWarn, true, "On the base branch it ran out of memory"},
		"a part the base does not get": {aside, named, report.LevelWarn, true,
			"was not driven through that part"},
		"both have the reason":           {named, named, report.LevelWarn, false, "as it does on the base branch"},
		"neither has it":                 {nameless, nameless, report.LevelWarn, false, "as it does on the base branch"},
		"a kill and a base that lives":   {nameless, quiet, report.LevelFail, false, "The base branch did not do this."},
		"memory and a base that lives":   {named, quiet, report.LevelFail, false, "The base branch did not do this."},
		"another service on the base":    {nameless, elsewhere, report.LevelFail, false, "The base branch did not do this."},
		"told to stop, which is no kill": {end(143, false), named, report.LevelFail, false, "The base branch did not do this."},
		"memory with a code of its own":  {nameless, end(1, true), report.LevelFail, false, "The base branch did not do this."},
		"a crash with a code of its own": {end(1, false), named, report.LevelFail, false, "The base branch did not do this."},
	} {
		t.Run(name, func(t *testing.T) {
			found, notes := Findings(c.change, &c.base, gate(report.LevelFail))
			require.Len(t, found, 1)
			require.Empty(t, notes)
			require.Equal(t, c.level, found[0].Level)
			require.Equal(t, c.notChecked, found[0].NotChecked)
			said := found[0].Title + " " + found[0].Detail
			require.Contains(t, said, c.says)
			fails := c.level == report.LevelFail
			require.Equal(t, fails, found[0].NewHere)
			require.Equal(t, fails, strings.Contains(said, "did not do this"))
		})
	}
}

func TestAServiceThatFinished(t *testing.T) {
	quiet := &Reading{Watched: time.Minute}
	stopped := func(kind string) Reading { return story(t, ended("s", kind, 0, 5)) }
	onBase := func(rule string, code int) *Reading {
		return &Reading{Watched: time.Minute, Events: []Event{{Service: "s", Rule: rule, ExitCode: code, Count: 1}}}
	}
	for name, c := range map[string]struct {
		kind            string
		base            *Reading
		findings, notes int
	}{
		"a worker the base keeps running":                   {"worker", quiet, 1, 0},
		"a worker with nothing to compare":                  {"worker", nil, 0, 1},
		"a worker that finishes on the base too":            {"worker", ptr(stopped("worker")), 0, 1},
		"a web service with nothing to compare":             {"web", nil, 1, 0},
		"a worker that finishes with new settings":          {"worker", ptr(withSettings(stopped("worker"))), 0, 1},
		"a web service that finishes with new settings too": {"web", ptr(withSettings(stopped("web"))), 1, 0},
		// The change repaired it.
		"a worker that crashes on the base":        {"worker", onBase(RuleCrashed, 1), 0, 1},
		"a worker out of memory on the base":       {"worker", onBase(RuleOutOfMemory, 137), 0, 1},
		"a worker killed on the base":              {"worker", onBase(RuleStopped, 137), 0, 1},
		"a web service that crashes on the base":   {"web", onBase(RuleCrashed, 1), 0, 1},
		"a worker that lives and logs on the base": {"worker", onBase(RuleLogged, 0), 1, 0},
		// A job the change adds has no past, and one that takes long outlives the base.
		"a worker the base does not have":      {"worker", &Reading{Watched: time.Minute, Services: map[string]bool{"api": true}}, 0, 1},
		"a web service the base does not have": {"web", &Reading{Watched: time.Minute, Services: map[string]bool{"api": true}}, 1, 0},
		"a worker the base has and keeps":      {"worker", &Reading{Watched: time.Minute, Services: map[string]bool{"s": true}}, 1, 0},
		"a worker that outlives the base":      {"worker", &Reading{Watched: time.Second}, 0, 1},
	} {
		t.Run(name, func(t *testing.T) {
			found, notes := Findings(stopped(c.kind), c.base, gate(report.LevelFail))
			require.Len(t, found, c.findings)
			require.Len(t, notes, c.notes)
		})
	}
}

func TestTheReportStaysShort(t *testing.T) {
	var lines []logLine
	for i := range 40 {
		lines = append(lines, logLine{float64(i) / 10, "[FATAL] " + strings.Repeat(string(rune('a'+i%20)), 300)})
	}
	found, _ := Findings(story(t, running("s", "web"), lines...), nil, gate(report.LevelFail))
	require.Len(t, found, 1)
	require.Equal(t, 40, found[0].Count)
	require.Less(t, len([]rune(found[0].Says())), 500)
}

func TestAKilledServiceThatIsReplacedIsNothing(t *testing.T) {
	ctx := context.Background()
	f := newFake(running("s", "worker"))
	w := Watch(f, "env", f.now, redact.New().String)
	w.Look(ctx, Repeated)
	f.in = []provider.ServiceInstance{ended("s", "worker", 137, 5)}
	w.Look(ctx, Repeated)
	require.Equal(t, []string{RuleStopped}, rules(w.Reading()))
	found, _ := Findings(w.Reading(), &Reading{Watched: time.Minute}, gate(report.LevelFail))
	require.Contains(t, found[0].Title, "was killed (exit code 137) and did not come back")
	require.Contains(t, found[0].Detail, "at its memory limit ends with this code too")
	require.Equal(t, report.LevelFail, found[0].Level)

	f.in = []provider.ServiceInstance{restarted("s", "worker", 137, 1, 5)}
	w.Look(ctx, Repeated)
	require.Empty(t, w.Reading().Events, "started again in place")

	other := running("s", "worker")
	other.ID = "s2"
	f.in = []provider.ServiceInstance{ended("s", "worker", 143, 9), other}
	w.Look(ctx, Repeated)
	require.Empty(t, w.Reading().Events, "another copy took its place")
}

// A pod that ends again between the listing and the read has lost the log of the
// run before. The end is known and its reason is not.
func TestAnEndWithoutItsLogIsComparedByWhatIsKnown(t *testing.T) {
	gone := func(code int) Reading {
		f := newFake(running("s", "worker"))
		w := Watch(f, "env", f.now, redact.New().String)
		w.Look(context.Background(), Repeated)
		f.clock, f.in = 30, []provider.ServiceInstance{ended("s", "worker", code, 5)}
		f.logErr["s"] = provider.ErrRunGone
		w.Look(context.Background(), Repeated)
		return w.Reading()
	}
	known := story(t, ended("s", "worker", 1, 5), logLine{4, "Error: no queue"})
	require.Empty(t, gone(1).Unread, "an end that was seen is not something nobody looked at")
	for name, c := range map[string]struct {
		change, base Reading
		level        report.Level
	}{
		"the change's reason is not known": {gone(1), known, report.LevelWarn},
		"the base's reason is not known":   {known, gone(1), report.LevelWarn},
		"another exit code":                {gone(2), known, report.LevelFail},
		"the base does not end":            {gone(1), Reading{Watched: time.Minute}, report.LevelFail},
	} {
		t.Run(name, func(t *testing.T) {
			found, _ := Findings(c.change, &c.base, gate(report.LevelFail))
			require.Len(t, found, 1)
			require.Equal(t, c.level, found[0].Level)
			require.Equal(t, c.change.Events[0].Unexplained, strings.Contains(found[0].Detail,
				"The last lines of its log could not be read, so the reason can be missing here."))
		})
	}
}

// What a service that ends does to the check, in each part of the run.
func TestAnEndIsBlamedOnlyWhereTheBaseWasAsked(t *testing.T) {
	quiet := &Reading{Watched: time.Minute}
	same := story(t, ended("s", "worker", 1, 5), logLine{4, "Error: a"})
	for name, c := range map[string]struct {
		part       Part
		base       *Reading
		level      report.Level
		notChecked bool
	}{
		"1 the base went through it and did not end": {Repeated, quiet, report.LevelFail, false},
		"2 the base ended the same way":              {Repeated, &same, report.LevelWarn, false},
		"2 the same way, in a part of its own":       {Alone, &same, report.LevelWarn, false},
		"3 the base was not driven through it":       {Alone, quiet, report.LevelWarn, true},
		"3 the base did not get the load":            {Loaded, quiet, report.LevelWarn, true},
		"4 no base, in the workflows":                {Repeated, nil, report.LevelFail, false},
		"4 no base, in the workflows with load":      {Loaded, nil, report.LevelFail, false},
		"4 no base, in load or a check after them":   {Alone, nil, report.LevelWarn, true},
	} {
		t.Run(name, func(t *testing.T) {
			r := story(t, ended("s", "worker", 1, 5), logLine{4, "Error: a"})
			r.Events[0].Part = c.part
			found, _ := Findings(r, c.base, gate(report.LevelFail))
			require.Len(t, found, 1)
			require.Equal(t, c.level, found[0].Level)
			require.Equal(t, c.notChecked, found[0].NotChecked)
		})
	}
	logged := story(t, running("s", "web"), logLine{4, "[FATAL] a"})
	for _, part := range []Part{Loaded, Alone} {
		logged.Events[0].Part = part
		found, _ := Findings(logged, quiet, gate(report.LevelFail))
		require.Equal(t, report.LevelWarn, found[0].Level)
		require.False(t, found[0].NotChecked, "a logged crash there is a warning and no more")
	}
}

func TestACopyThatIsGoneIsSaid(t *testing.T) {
	ctx := context.Background()
	f := newFake(running("s", "web"))
	w := Watch(f, "env", f.now, redact.New().String)
	w.Look(ctx, Repeated)
	other := running("s", "web")
	other.ID = "s2"
	f.in = []provider.ServiceInstance{other}
	f.logs["s2"] = []logLine{{3, "[FATAL] in the new one"}}
	w.Look(ctx, Repeated)
	r := w.Reading()
	require.Len(t, r.Unread, 1)
	require.Contains(t, r.Unread[0].What, "removed or replaced")
	require.Equal(t, []string{RuleLogged}, rules(r), "the new copy is followed from its first line")
}

func TestANewWayToCrashIsNotTheOldOne(t *testing.T) {
	dies := func(code int, line string) Reading {
		return story(t, ended("s", "worker", code, 5), logLine{1, "started"}, logLine{4, line})
	}
	base := dies(1, "Error: no queue")
	for name, c := range map[string]struct {
		change Reading
		level  report.Level
	}{
		"the same":           {dies(1, "Error: no queue"), report.LevelWarn},
		"another reason":     {dies(1, "TypeError: x is not a function"), report.LevelFail},
		"another exit code":  {dies(2, "Error: no queue"), report.LevelFail},
		"no reason it gives": {dies(1, "bye"), report.LevelFail},
	} {
		t.Run(name, func(t *testing.T) {
			found, _ := Findings(c.change, &base, gate(report.LevelFail))
			require.Len(t, found, 1)
			require.Equal(t, c.level, found[0].Level)
		})
	}
}

// The change crashes as the base does, and once more during the security checks.
// The second is dropped only when a finding that fails the check tells it.
func TestAnOldCrashDoesNotHideOneTheBaseNeverSaw(t *testing.T) {
	r := story(t, ended("s", "worker", 1, 5), logLine{4, "Error: a"})
	base := story(t, ended("s", "worker", 1, 5), logLine{4, "Error: a"})
	other := story(t, ended("s", "worker", 1, 5), logLine{4, "Error: b"}).Events[0]
	other.Part = Alone
	r.Events = append(r.Events, other)
	found, _ := Findings(r, &base, gate(report.LevelFail))
	require.Len(t, found, 2)
}

func TestACrashLoopIsOneEvent(t *testing.T) {
	var lines []logLine
	for i := range 5000 {
		lines = append(lines, logLine{float64(i) / 1000, "[FATAL] job " + strconv.Itoa(i) + " failed"})
	}
	r := story(t, running("s", "web"), lines...)
	require.Len(t, r.Events, 1)
	require.Equal(t, 5000, r.Events[0].Count)
	require.Len(t, r.Events[0].Lines, 1)

	lines = nil
	for i := range 500 {
		lines = append(lines, logLine{float64(i) / 1000, "[FATAL] " + strings.Repeat("ab"[i%2:i%2+1], i/2+1)})
	}
	r = story(t, running("s", "web"), lines...)
	require.Len(t, r.Events, eventLimit)
	require.Contains(t, r.Unread[0].What, "Not every crash")

	r = story(t, ended("s", "web", 1, 5), lines...)
	require.Contains(t, rules(r), RuleCrashed, "the limit is on what it logs, and an end is always kept")
}

func TestWhatNobodyLookedAtFollowsUnevaluated(t *testing.T) {
	r := Reading{Unread: []Unread{{Service: "s", What: "The log of the s service could not be read", Why: "gone"}}}
	for _, level := range []report.Level{report.LevelFail, report.LevelWarn} {
		found, _ := Findings(r, nil, report.Policy{ServiceCrash: report.LevelFail, Unevaluated: level})
		require.Len(t, found, 1)
		require.Equal(t, level, found[0].Level)
		require.True(t, found[0].NotChecked)
		require.Equal(t, RuleNotChecked, found[0].Rule)
	}
	found, notes := Findings(r, nil, report.Policy{ServiceCrash: report.LevelFail, Unevaluated: report.LevelIgnore})
	require.Empty(t, found)
	require.Len(t, notes, 1, "accepted, and still said")
	require.Contains(t, notes[0], "The log of the s service could not be read")
}

const secret = "hunter2-not-a-real-one"

// kept is every word a reading would hand to a report.
func kept(r Reading) string {
	var b strings.Builder
	for _, e := range r.Events {
		b.WriteString(strings.Join(e.Lines, "\n") + "\n" + e.Signature + "\n")
	}
	for _, u := range r.Unread {
		b.WriteString(u.Why + "\n")
	}
	return b.String()
}

func TestNoSecretIsKept(t *testing.T) {
	const body = "MIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC7VJTUt9Us8cKj"
	const three = "first-line-of-it-4711\nsecond-line-of-it-0815\nthird-line-of-it-2323"
	for name, c := range map[string]struct {
		lines []string
		never []string
	}{
		"split by a colour code":  {[]string{"token hunter2-\x1b[31mnot-a-\x1b[0mreal-one"}, []string{"hunter2", "real-one"}},
		"split by a control byte": {[]string{"token hunter2-\x00not-a-\u200breal-one"}, []string{"hunter2", "real-one"}},
		"a whole private key": {[]string{"-----BEGIN PRIVATE KEY-----", body, "c2hvcnQgbGFzdA==", "-----END PRIVATE KEY-----"},
			[]string{body, "c2hvcnQ"}},
		"a private key behind a logger's words": {[]string{"INFO -----BEGIN RSA PRIVATE KEY-----", "INFO " + body, "INFO c2hvcnQgbGFzdA==",
			"INFO -----END RSA PRIVATE KEY-----"}, []string{body, "c2hvcnQ"}},
		"a private key with no end":         {[]string{"-----BEGIN PRIVATE KEY-----", body, "c2hvcnQgbGFzdA=="}, []string{body, "c2hvcnQ"}},
		"the end of a private key":          {[]string{body, "c2hvcnQgbGFzdA==", "-----END PRIVATE KEY-----"}, []string{body, "c2hvcnQ"}},
		"the middle of a private key":       {[]string{body, body}, []string{body}},
		"a registered value of three lines": {strings.Split(three, "\n"), []string{"first-line", "second-line", "third-line"}},
		"across the cut of a long line":     {[]string{strings.Repeat("x", lineLimit-10) + secret}, []string{"hunter2"}},
	} {
		t.Run(name, func(t *testing.T) {
			red := redact.New()
			require.True(t, red.Register(secret))
			require.True(t, red.Register(three))
			f := newFake(running("s", "worker"))
			w := Watch(f, "env", f.now, red.String)
			w.Look(context.Background(), Repeated)
			lines := []logLine{{1, "started"}}
			for i, l := range c.lines {
				lines = append(lines, logLine{2 + float64(i)/10, l})
			}
			f.logs["s"] = append(lines, logLine{4, "TypeError: x is not a function"})
			f.in = []provider.ServiceInstance{ended("s", "worker", 1, 5)}
			w.Look(context.Background(), Repeated)

			// Everything that is held, and not only what an end shows.
			all := kept(w.Reading()) + strings.Join(w.tracks["s"].tail, "\n")
			for _, never := range c.never {
				require.NotContains(t, all, never)
			}
			require.Contains(t, all, "started")
			if name != "a private key with no end" {
				require.Contains(t, w.Reading().Events[0].Lines, "TypeError: x is not a function", "the useful line")
			}
		})
	}
}

// A key that never ends takes the text of what follows, and not the crash.
func TestAKeyThatNeverEndsHidesNoCrash(t *testing.T) {
	r := story(t, running("s", "web"), logLine{1, "-----BEGIN PRIVATE KEY-----"}, logLine{2, "[FATAL] no queue"})
	require.Equal(t, []string{RuleLogged}, rules(r))
	require.Equal(t, []string{redact.KeyMarker}, r.Events[0].Lines)
}

func TestAnOrdinaryTraceArrivesWhole(t *testing.T) {
	trace := []string{
		"/app/worker.js:12", "TypeError: Cannot read properties of undefined (reading 'id')",
		"    at handle (/app/worker.js:12:19)", "    at process.processTicksAndRejections (node:internal/process/task_queues:105:5)",
		"    at async run (/app/worker.js:30:5)",
	}
	var lines []logLine
	for i, l := range trace {
		lines = append(lines, logLine{4 + float64(i)/100, l})
	}
	r := story(t, ended("s", "worker", 1, 5), lines...)
	require.Equal(t, trace[1], r.Events[0].Lines[0], "the reason comes first")
	require.ElementsMatch(t, trace, r.Events[0].Lines)
}

func gate(crash report.Level) report.Policy {
	return report.Policy{ServiceCrash: crash, Unevaluated: report.LevelFail}
}

func ptr(r Reading) *Reading { return &r }

// streams writes ordinary lines of every service until its time is up. first is
// what a service writes before them, and always is what it writes instead of them.
type streams struct {
	always string
	in     []provider.ServiceInstance
	first  map[string]string
	silent map[string]bool
	short  map[string]bool
	failed error
	begun  func()
}

func (s *streams) ServiceInstances(context.Context, string) ([]provider.ServiceInstance, error) {
	return s.in, nil
}

func (s *streams) ServiceLog(ctx context.Context, _ string, in provider.ServiceInstance, _ bool,
	pos provider.LogPosition, line func(time.Time, string) error,
) (provider.LogPosition, error) {
	for i := 0; ctx.Err() == nil; i++ {
		text := cmp.Or(s.always, "a request was answered")
		if i == 0 && s.first[in.Service] != "" {
			text = s.first[in.Service]
		}
		if !s.silent[in.Service] {
			if err := line(at(float64(i)), text); err != nil {
				return pos, err
			}
		}
		if i == 0 && s.begun != nil {
			s.begun()
		}
		if s.failed != nil {
			return pos, s.failed
		}
		if s.short[in.Service] {
			return pos, nil
		}
		time.Sleep(time.Millisecond)
	}
	return pos, ctx.Err()
}

func TestALogThatTheTimeForOneLookWasTooShortForIsReadInPart(t *testing.T) {
	strict := report.Policy{ServiceCrash: report.LevelFail, Unevaluated: report.LevelFail}
	watch := func(s *streams) *Watcher {
		w := Watch(s, "env", func() time.Time { return t0 }, redact.New().String)
		w.within = 200 * time.Millisecond
		return w
	}
	levels := func(r Reading) map[string]report.Level {
		out := map[string]report.Level{}
		found, _ := Findings(r, nil, strict)
		for _, f := range found {
			out[f.Where+" "+f.Rule] = f.Level
		}
		return out
	}
	both := []provider.ServiceInstance{running("a", "web"), running("b", "web")}

	t.Run("two loud services", func(t *testing.T) {
		w := watch(&streams{in: both})
		w.Look(context.Background(), Repeated)
		r := w.Reading()
		require.Equal(t, map[string]report.Level{
			"a " + RuleNotChecked: report.LevelWarn, "b " + RuleNotChecked: report.LevelWarn,
		}, levels(r), "neither uses up the time of the other")
		require.Contains(t, r.Unread[0].What, "Not all of the log of the a service")
		require.Contains(t, r.Unread[0].Why, "may take 200ms, and the time for this log ran out")
	})
	t.Run("a crash in the part that was read", func(t *testing.T) {
		w := watch(&streams{in: both, first: map[string]string{"b": "[FATAL] no queue"}})
		w.Look(context.Background(), Repeated)
		w.Look(context.Background(), Repeated)
		require.Equal(t, report.LevelFail, levels(w.Reading())["b "+RuleLogged])
	})
	t.Run("a crash on both sides, each read to another line", func(t *testing.T) {
		crash := func(line string, size int) Reading {
			s := &streams{in: []provider.ServiceInstance{ended("a", "worker", 1, 5)}, always: line}
			w := watch(s)
			if size > 0 {
				w.limit, w.within = size, time.Minute
			}
			w.Look(context.Background(), Repeated)
			return w.Reading()
		}
		for name, size := range map[string]int{"out of time": 0, "too big": 10} {
			change, base := crash("Error: no order 7", size), crash("Error: the queue is closed", size)
			found, _ := Findings(change, &base, strict)
			require.Equal(t, RuleCrashed, found[0].Rule, name)
			require.Equal(t, report.LevelWarn, found[0].Level, "%s: the reason was not reached, so it is not a new one", name)
		}
	})
	t.Run("a loud service that was replaced", func(t *testing.T) {
		s := &streams{in: []provider.ServiceInstance{running("a", "web")}}
		w := watch(s)
		w.Look(context.Background(), Repeated)
		s.in = []provider.ServiceInstance{restarted("a", "web", 137, 1, 5)}
		w.Look(context.Background(), Repeated)
		require.Equal(t, map[string]report.Level{"a " + RuleNotChecked: report.LevelWarn}, levels(w.Reading()),
			"the run that ended leaves time for the new one")
	})

	for name, c := range map[string]struct {
		s   *streams
		ctx func() (context.Context, context.CancelFunc)
	}{
		"nobody could read a line of it":  {s: &streams{silent: map[string]bool{"b": true}}},
		"the runtime failed after a line": {s: &streams{failed: errors.New("the daemon went away")}},
		"the run was out of time itself": {s: &streams{}, ctx: func() (context.Context, context.CancelFunc) {
			return context.WithTimeout(context.Background(), 20*time.Millisecond)
		}},
	} {
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			if c.ctx != nil {
				ctx, cancel = c.ctx()
			}
			defer cancel()
			c.s.in = both
			w := watch(c.s)
			w.Look(ctx, Repeated)
			require.Equal(t, report.LevelFail, levels(w.Reading())["b "+RuleNotChecked])
		})
	}
	t.Run("the run was cancelled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		w := watch(&streams{in: both, begun: cancel})
		w.Look(ctx, Repeated)
		require.Equal(t, report.LevelFail, levels(w.Reading())["a "+RuleNotChecked])
	})
}

// The time in a bubble stands still between two reads of it, so the run and the look
// can end at the very same moment, on every machine. Which of two timers for one
// moment goes first is drawn there, so each case is asked many times.
func TestALookIsStoppedByTheRunWhenTheRunEndsFirstOrWithIt(t *testing.T) {
	const within = 200 * time.Millisecond
	a, b := running("a", "web"), running("b", "web")
	for name, c := range map[string]struct {
		in   []provider.ServiceInstance
		left time.Duration
		want report.Level
	}{
		"the run is short, two logs": {[]provider.ServiceInstance{a, b}, 20 * time.Millisecond, report.LevelFail},
		"both end at once":           {[]provider.ServiceInstance{a}, within, report.LevelFail},
		"both end at once, two logs": {[]provider.ServiceInstance{a, b}, within, report.LevelFail},
		"the run has a moment more":  {[]provider.ServiceInstance{a}, within + 1, report.LevelWarn},
		"the run goes on, two logs":  {[]provider.ServiceInstance{a, b}, time.Minute, report.LevelWarn},
	} {
		t.Run(name, func(t *testing.T) {
			for range 50 {
				synctest.Test(t, func(t *testing.T) {
					ctx, cancel := context.WithTimeout(t.Context(), c.left)
					defer cancel()
					w := Watch(&streams{in: c.in}, "env", time.Now, redact.New().String)
					w.within = within
					w.Look(ctx, Repeated)
					r := w.Reading()
					found, _ := Findings(r, nil, report.Policy{ServiceCrash: report.LevelFail, Unevaluated: report.LevelFail})
					levels, want := map[string]report.Level{}, map[string]report.Level{}
					for _, f := range found {
						levels[f.Where] = f.Level
					}
					for _, in := range c.in {
						want[in.Service] = c.want
					}
					require.Equal(t, want, levels)
					for _, u := range r.Unread {
						require.False(t, u.Foreign, "the end of a run quotes nobody")
						if c.want == report.LevelFail {
							require.Contains(t, u.Why, "the run ended while it was asked")
							require.NotContains(t, u.Why, "one look", "the run was short, not the look")
						} else {
							require.Contains(t, u.Why, "one look at all services may take 200ms")
						}
					}
				})
			}
		})
	}
	t.Run("a log that says nothing until our time is over", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			w := Watch(&streams{in: []provider.ServiceInstance{a}, silent: map[string]bool{"a": true}}, "env", time.Now, redact.New().String)
			w.Look(t.Context(), Repeated)
			require.Equal(t, []Unread{{
				Service: "a", What: "The log of the a service could not be read, so nobody knows whether it logged a crash",
				Why: "one look at all services may take 1m0s, and that time ran out",
			}}, w.Reading().Unread, "the run goes on, so it did not end")
		})
	})
	t.Run("only the first of two logs is long", func(t *testing.T) {
		for left, want := range map[time.Duration]report.Level{2 * time.Second: report.LevelFail, time.Hour: report.LevelWarn} {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithTimeout(t.Context(), left)
				defer cancel()
				w := Watch(&streams{in: []provider.ServiceInstance{a, b}, short: map[string]bool{"b": true}}, "env", time.Now, redact.New().String)
				w.Look(ctx, Repeated)
				require.NoError(t, ctx.Err(), "the look was over before the run, so only the share can tell")
				found, _ := Findings(w.Reading(), nil, report.Policy{ServiceCrash: report.LevelFail, Unevaluated: report.LevelFail})
				require.Len(t, found, 1)
				require.Equal(t, "a", found[0].Where)
				require.Equal(t, want, found[0].Level, "%s left", left)
			})
		}
	})
	t.Run("the run was cancelled in the middle of a log", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			time.AfterFunc(within/4, cancel)
			w := Watch(&streams{in: []provider.ServiceInstance{a, b}}, "env", time.Now, redact.New().String)
			w.within = within
			w.Look(ctx, Repeated)
			r := w.Reading()
			require.Len(t, r.Unread, 2)
			for _, u := range r.Unread {
				require.Contains(t, u.What, "could not be read")
			}
		})
	})
}
