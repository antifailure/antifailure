package check

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// runner is a Runner rooted at a fresh directory, with the helper environment
// and the redaction the orchestrator would apply.
func runner(t *testing.T) *Runner {
	t.Helper()
	return &Runner{
		Root: t.TempDir(),
		Env:  helperEnv,
	}
}

// one runs a single spec and returns its result, so each case reads as one
// outcome.
func one(t *testing.T, r *Runner, s Spec) Result {
	t.Helper()
	res := r.Run(context.Background(), []Spec{s})
	require.Len(t, res, 1)
	return res[0]
}

func TestRun_ExitZeroPasses(t *testing.T) {
	res := one(t, runner(t), helperSpec("unit", 0, "exit", "0"))
	require.Equal(t, VerdictPass, res.Verdict)
	require.Equal(t, 0, res.ExitCode)
	require.Empty(t, res.Detail)
}

func TestRun_ExpectedNonZeroPasses(t *testing.T) {
	res := one(t, runner(t), helperSpec("guard", 3, "exit", "3"))
	require.Equal(t, VerdictPass, res.Verdict, "a check that expects status 3 and gets it has passed")
	require.Equal(t, 3, res.ExitCode)
}

func TestRun_UnexpectedStatusFailsWithItsOwnWords(t *testing.T) {
	res := one(t, runner(t), helperSpec("unit", 0, "exit", "2"))
	require.Equal(t, VerdictFail, res.Verdict)
	require.Equal(t, 2, res.ExitCode)
	require.True(t, strings.HasPrefix(res.Detail, "exited 2, expected 0"), res.Detail)
}

// The secret is put in the output and removed by the redactor before it is
// stored, in the detail and in the output alike.
func TestRun_OutputIsRedactedBeforeItIsStored(t *testing.T) {
	r := runner(t)
	r.Redact = func(s string) string { return strings.ReplaceAll(s, "SECRET-VALUE-123", "[redacted]") }
	res := one(t, r, helperSpec("leaky", 0, "secret"))
	require.Equal(t, VerdictFail, res.Verdict)
	require.NotContains(t, res.Detail, "SECRET-VALUE-123")
	require.NotContains(t, res.Output, "SECRET-VALUE-123")
	require.Contains(t, res.Output, "[redacted]", "the tail is still shown in Output, with the secret removed")
	require.Contains(t, res.Output, "[redacted]")
}

// Arguments are handed over as a list. Each one arrives as exactly one argument
// with its spaces, quotes and metacharacters intact, so nothing is a shell.
func TestRun_ArgumentsArriveAsOneArgvEntryEach(t *testing.T) {
	args := []string{"space separated", `"quoted"`, "; rm -rf /", "$(id)", "a|b && c", ""}
	spec := helperSpec("argv", 0, "argv")
	spec.Args = append(spec.Args, args...)
	res := one(t, runner(t), spec)
	require.Equal(t, VerdictPass, res.Verdict, res.Detail)

	var got []string
	require.NoError(t, json.Unmarshal([]byte(res.Output), &got))
	require.Equal(t, args, got, "each argument is one entry, exactly as written")
}

func TestRun_CommandNotFoundIsBlocked(t *testing.T) {
	spec := Spec{Name: "missing", Command: "af-no-such-binary-anywhere", Timeout: time.Minute}
	res := one(t, runner(t), spec)
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.Contains(t, res.Detail, "not found on PATH")
	require.Contains(t, res.Detail, "af-no-such-binary-anywhere")
}

func TestRun_WorkingDirectoryOutsideTheRootIsBlocked(t *testing.T) {
	r := runner(t)
	spec := helperSpec("escape", 0, "exit", "0")
	spec.Cwd = "../elsewhere"
	res := one(t, r, spec)
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.Contains(t, res.Detail, "outside the repository")
}

func TestRun_AbsoluteWorkingDirectoryIsBlocked(t *testing.T) {
	spec := helperSpec("absolute", 0, "exit", "0")
	spec.Cwd = os.TempDir()
	res := one(t, runner(t), spec)
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.Contains(t, res.Detail, "outside the repository")
}

// A link inside the repository that points at the rest of the disk stays inside
// by its name and is refused once it is followed.
func TestRun_SymlinkOutOfTheRootIsBlocked(t *testing.T) {
	outside := t.TempDir()
	r := runner(t)
	require.NoError(t, os.Symlink(outside, filepath.Join(r.Root, "linked")))
	spec := helperSpec("symlink", 0, "exit", "0")
	spec.Cwd = "linked"
	res := one(t, r, spec)
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.Contains(t, res.Detail, "outside the repository")
}

func TestRun_MissingWorkingDirectoryIsBlocked(t *testing.T) {
	spec := helperSpec("missing-dir", 0, "exit", "0")
	spec.Cwd = "does/not/exist"
	res := one(t, runner(t), spec)
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.Contains(t, res.Detail, "does not exist")
}

func TestRun_WorkingDirectoryInsideTheRootRuns(t *testing.T) {
	r := runner(t)
	require.NoError(t, os.MkdirAll(filepath.Join(r.Root, "web"), 0o755))
	spec := helperSpec("inside", 0, "exit", "0")
	spec.Cwd = "web"
	res := one(t, r, spec)
	require.Equal(t, VerdictPass, res.Verdict, res.Detail)
}

// Output past the bounds keeps the start and the end and says how much it
// dropped, so the failure at the end is never the part that is cut.
func TestRun_OversizedOutputKeepsTheHeadAndTheTailWithAMarker(t *testing.T) {
	res := one(t, runner(t), helperSpec("big", 0, "big"))
	require.Equal(t, VerdictPass, res.Verdict)
	require.True(t, strings.HasPrefix(res.Output, "HEADMARK"))
	require.True(t, strings.HasSuffix(res.Output, "TAILMARK"))
	require.Contains(t, res.Output, "bytes not shown")
	require.Less(t, len(res.Output), 10<<10, "the stored excerpt is bounded, not the 200 KB the command printed")
}

func TestOutput_ShortOutputComesBackWhole(t *testing.T) {
	var o Output
	_, err := o.Write([]byte("short line\n"))
	require.NoError(t, err)
	require.Equal(t, "short line\n", o.String())
	require.NotContains(t, o.String(), "not shown")
}

// Writes in pieces of every size, through the boundary between the head and the
// tail, must give the same bounded excerpt as one write of the same bytes.
func TestOutput_ChunkingDoesNotChangeWhatIsKept(t *testing.T) {
	data := []byte(strings.Repeat("0123456789", 3000)) // 30000 bytes
	var whole Output
	_, _ = whole.Write(data)
	for _, chunk := range []int{1, 7, 1023, 1024, 1025, 4096} {
		var o Output
		for i := 0; i < len(data); i += chunk {
			end := min(i+chunk, len(data))
			_, _ = o.Write(data[i:end])
		}
		require.Equal(t, whole.String(), o.String(), "chunk size %d", chunk)
	}
}

// The ordering table: the verdicts come back in the order the checks were
// declared, whatever each one reached.
func TestRun_ResultsComeBackInDeclaredOrder(t *testing.T) {
	r := runner(t)
	missing := Spec{Name: "C", Command: "af-no-such-binary-anywhere", Timeout: time.Minute}
	specs := []Spec{
		helperSpec("A", 0, "exit", "0"),
		helperSpec("B", 0, "exit", "1"),
		missing,
		helperSpec("D", 0, "exit", "0"),
	}
	res := r.Run(context.Background(), specs)
	var got []string
	for _, x := range res {
		got = append(got, x.Name+"="+x.Verdict)
	}
	require.Equal(t, []string{"A=pass", "B=fail", "C=blocked", "D=pass"}, got)
}

// Checks run one after another: a later check sees the effects of an earlier one
// and never overlaps it. The record file is written in the order they ran.
func TestRun_ChecksRunSequentiallyInDeclaredOrder(t *testing.T) {
	r := runner(t)
	record := filepath.Join(t.TempDir(), "order.txt")
	var specs []Spec
	for _, name := range []string{"first", "second", "third"} {
		specs = append(specs, helperSpec(name, 0, "record", record, name))
	}
	for _, res := range r.Run(context.Background(), specs) {
		require.Equal(t, VerdictPass, res.Verdict, res.Detail)
	}
	data, err := os.ReadFile(record)
	require.NoError(t, err)
	require.Equal(t, "first\nsecond\nthird\n", string(data))
}

// The caller stopping the run blocks the check that was running and every check
// after it. None of the later ones runs, and the report says so.
func TestRun_CallerCancelBlocksTheRunningCheckAndEveryLaterOne(t *testing.T) {
	r := runner(t)
	record := filepath.Join(t.TempDir(), "ran.txt")
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(300 * time.Millisecond)
		cancel()
	}()
	specs := []Spec{
		helperSpec("slow", 0, "sleep", "30s"),
		helperSpec("later", 0, "record", record, "later"),
	}
	res := r.Run(ctx, specs)
	require.Len(t, res, 2)
	for _, x := range res {
		require.Equal(t, VerdictBlocked, x.Verdict, x.Name)
		require.Equal(t, "was not run: context canceled", x.Detail, x.Name)
	}
	_, err := os.Stat(record)
	require.True(t, errors.Is(err, os.ErrNotExist), "the later check must not have run")
}

func TestRun_CancelledBeforeTheStartBlocksEverything(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res := runner(t).Run(ctx, []Spec{helperSpec("a", 0, "exit", "0"), helperSpec("b", 0, "exit", "0")})
	for _, x := range res {
		require.Equal(t, VerdictBlocked, x.Verdict)
		require.Equal(t, "was not run: context canceled", x.Detail)
	}
}

// Service checks without an environment are blocked, not failed: the check was
// declared but there is nothing to run it in.
func TestRun_ServiceCheckWithNoEnvironmentIsBlocked(t *testing.T) {
	spec := helperSpec("svc", 0, "exit", "0")
	spec.Service = "api"
	res := one(t, runner(t), spec)
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.Equal(t, "service checks need a running environment", res.Detail)
}

// fakeService records what it was asked to run and answers with a canned result.
type fakeService struct {
	gotService string
	gotArgv    []string
	gotCwd     string
	gotTimeout time.Duration
	result     ExecResult
	err        error
}

func (f *fakeService) Exec(_ context.Context, service string, argv []string, cwd string, timeout time.Duration) (ExecResult, error) {
	f.gotService, f.gotArgv, f.gotCwd, f.gotTimeout = service, argv, cwd, timeout
	return f.result, f.err
}

// ImageDigest is the digest the fake reports for any service. A test that does
// not set one gets the empty digest, which the cache treats as unknown.
func (f *fakeService) ImageDigest(_ context.Context, _ string) (string, error) {
	return "", nil
}

func TestRun_ServiceCheckGoesThroughTheExecerWithArgvAsWritten(t *testing.T) {
	fake := &fakeService{result: ExecResult{ExitCode: 0, Output: "ok", ImageDigest: "sha256:abc"}}
	r := runner(t)
	r.Service = fake
	spec := Spec{Name: "unit", Command: "npm", Args: []string{"test", "--", "a b"}, Service: "api", Cwd: "app", Timeout: 2 * time.Minute}
	res := one(t, r, spec)
	require.Equal(t, VerdictPass, res.Verdict)
	require.Equal(t, "api", fake.gotService)
	require.Equal(t, []string{"npm", "test", "--", "a b"}, fake.gotArgv)
	require.Equal(t, "app", fake.gotCwd)
	require.Equal(t, 2*time.Minute, fake.gotTimeout)
	require.Equal(t, "sha256:abc", res.ImageDigest)
	require.Equal(t, "api", res.Service)
}

func TestServiceEvidenceUnavailable(t *testing.T) {
	const flag = "--af-evidence-v1"
	for _, tt := range []struct {
		name           string
		args           []string
		exit, expected int
		timeout        bool
		want           string
	}{
		{"record present", []string{flag}, 0, 0, false, VerdictPass},
		{"confirmed missing", []string{flag}, 1, 0, false, VerdictFail},
		{"cannot read", []string{"received", flag}, 2, 0, false, VerdictBlocked},
		{"ordinary command", nil, 2, 0, false, VerdictFail},
		{"not final", []string{flag, "other"}, 2, 0, false, VerdictFail},
		{"expected nonzero", []string{flag}, 2, 2, false, VerdictPass},
		{"timeout", []string{flag}, 2, 0, true, VerdictFail},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := runner(t)
			r.Service = &fakeService{result: ExecResult{ExitCode: tt.exit, TimedOut: tt.timeout}}
			res := one(t, r, Spec{Name: "record", Service: "shop", Command: "inspect", Args: tt.args, ExpectExit: tt.expected})
			require.Equal(t, tt.want, res.Verdict)
			require.Equal(t, tt.exit, res.ExitCode)
		})
	}
}

func TestRun_ServiceCheckNonZeroExitFails(t *testing.T) {
	r := runner(t)
	r.Service = &fakeService{result: ExecResult{ExitCode: 7, Output: "boom"}}
	spec := Spec{Name: "unit", Command: "npm", Service: "api", Timeout: time.Minute}
	res := one(t, r, spec)
	require.Equal(t, VerdictFail, res.Verdict)
	require.Equal(t, 7, res.ExitCode)
	require.Contains(t, res.Detail, "exited 7, expected 0")
	require.NotContains(t, res.Detail, "boom", "printed output stays out of Detail")
	require.Contains(t, res.Output, "boom")
}

// A command the executor reports as timed out is a failure of the check. An
// error from the executor is a gap, and a blocked check.
func TestRun_ServiceTimeoutFailsButAnExecErrorBlocks(t *testing.T) {
	r := runner(t)
	r.Service = &fakeService{result: ExecResult{TimedOut: true}}
	spec := Spec{Name: "slow", Command: "npm", Service: "api", Timeout: time.Second}
	res := one(t, r, spec)
	require.Equal(t, VerdictFail, res.Verdict)
	require.Contains(t, res.Detail, "timed out after 1s")

	r.Service = &fakeService{err: errors.New("container is not running")}
	res = one(t, r, spec)
	require.Equal(t, VerdictBlocked, res.Verdict)
	require.Equal(t, "container is not running", res.Detail)
}

// The Spec built from a manifest check carries the check's timeout, or the
// default when it names none, so a check never runs with a zero timeout.
func TestFromSchema_CarriesTheEffectiveTimeout(t *testing.T) {
	require.Equal(t, 10*time.Minute, FromSchema(checkNamed("unit", "")).Timeout)
	require.Equal(t, 90*time.Second, FromSchema(checkNamed("unit", "90s")).Timeout)
}

func TestDisplayCommand_QuotesWhatNeedsQuoting(t *testing.T) {
	got := displayCommand("npm", []string{"run", "a b", "", `x"y`})
	require.Equal(t, `npm run "a b" "" "x\"y"`, got)
	require.Equal(t, "npm", displayCommand("npm", nil))
}
