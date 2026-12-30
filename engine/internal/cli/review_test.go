package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/env"
	"github.com/antifailure/antifailure/engine/internal/modelcall"
	"github.com/antifailure/antifailure/engine/internal/modelcall/modelcalltest"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/review"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// noRing models a machine with no credential store, so the only key a chain can
// find is the one the environment provides. It keeps reviewClient's test off the
// developer's real keychain.
type noRing struct{}

func (noRing) Get(string, string) (string, error) { return "", secrets.ErrKeyringUnavailable }
func (noRing) Set(string, string, string) error   { return secrets.ErrKeyringUnavailable }
func (noRing) Delete(string, string) error        { return secrets.ErrKeyringUnavailable }

// fakeReviewReader hands the reviewer a profile and code files without an
// environment, the same way fakeReader does for the security collector.
type fakeReviewReader struct {
	profile    *change.Profile
	changeErr  error
	codeFiles  []change.File
	codeErr    error
	changedErr error
	repoErr    error
	content    map[string]string
	changed    bool
	codeCalled bool
	secret     string
	unknown    []string
}

// RegisterSecrets stands in for the secrets that a manifest names.
func (f *fakeReviewReader) RegisterSecrets(_ context.Context, known *redact.Redactor) []string {
	if known != nil {
		known.Register(f.secret)
	}
	return f.unknown
}

func (f *fakeReviewReader) Change(context.Context, env.ChangeOptions) (*change.Profile, error) {
	f.changed = true
	return f.profile, f.changeErr
}

func (f *fakeReviewReader) CodeFiles(context.Context, env.ChangeOptions) ([]change.File, error) {
	f.codeCalled = true
	return f.codeFiles, f.codeErr
}

// ChangedFiles are the files to review and no others.
func (f *fakeReviewReader) ChangedFiles(context.Context, env.ChangeOptions) ([]change.File, error) {
	return f.codeFiles, f.changedErr
}

// FileContent stands in for git show, returning canned head side content per
// path so the reviewer's whole file context can be exercised without a
// checkout. A path with no canned content returns ok=false, the same absence a
// deleted file produces, so the added lines fallback is testable too. Several files are read
// at the same time, so it writes nothing down.
func (f *fakeReviewReader) FileContent(_ context.Context, _, path string) (string, bool, error) {
	c, ok := f.content[path]
	return c, ok, nil
}

// RepoReader reads a commit without files, so nothing was there before the change.
func (f *fakeReviewReader) RepoReader(context.Context, env.ChangeOptions) (func(string, bool) (string, bool, error), error) {
	return func(string, bool) (string, bool, error) { return "", false, nil }, f.repoErr
}

// fakeReviewClient is a model the collector can drive without a network.
type fakeReviewClient struct {
	reply string
	err   error
	// t is set by a test that reads what the model was asked.
	t testing.TB
	// The parts of a large change are asked about at the same time. gotUser is what all
	// of them were shown.
	mu      sync.Mutex
	called  bool
	gotUser string
}

func (c *fakeReviewClient) Complete(_ context.Context, prompt modelcall.Safe) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.called = true
	if c.t != nil {
		_, user := modelcalltest.Read(c.t, prompt)
		c.gotUser += user
	}
	return c.reply, c.err
}

func docsProfile() *change.Profile {
	return &change.Profile{
		Files: 1,
		Facts: []change.Fact{
			{Path: "README.md", Surface: change.SurfaceDocs, Rule: "path.docs", Evidence: "it is documentation"},
		},
	}
}

func reviewCodeFiles() []change.File {
	return []change.File{{
		Path: "app/pay.go", Status: change.StatusModified, Added: 1,
		AddedLines: []change.AddedLine{{N: 42, Text: "for i < len(items)"}},
	}}
}

// reviewContent is the head side content the fake reader hands back for the code
// file reviewCodeFiles names, with the added line where it says, so the collector's whole file context path runs
// the way git show would feed it, without a fallback note for a missing file.
func reviewContent() map[string]string {
	return map[string]string{"app/pay.go": "package app\n\nfunc pay(items []int) {" + strings.Repeat("\n", 39) + "for i < len(items)\n}\n"}
}

const oneReviewFinding = `[{"category":"correctness","file":"app/pay.go","line":42,` +
	`"title":"off by one","explanation":"stops one short","suggested_fix":"use <="}]`

func TestReviewFindings_EmitsFindingsForACodeChange(t *testing.T) {
	reader := &fakeReviewReader{profile: codeProfile(), codeFiles: reviewCodeFiles(), content: reviewContent()}
	client := &fakeReviewClient{reply: oneReviewFinding}
	run := report.Run{}

	got := reviewFindings(context.Background(), testEnv(), reader, client,
		report.Configure(nil), &run, "")

	require.True(t, reader.changed, "the reviewer reads the change to decide whether to run")
	require.True(t, reader.codeCalled, "a code change makes the reviewer read the code diff")
	require.True(t, client.called, "the model is asked to review the code change")
	require.Len(t, got, 1)
	require.Equal(t, "review.correctness", got[0].Rule)
	require.Equal(t, report.LevelWarn, got[0].Level, "the finding defaults to warn, the advisory level for a probabilistic reviewer")
	require.Equal(t, "app/pay.go:42", got[0].Where)
}

func TestReviewFindings_TheLevelComesFromPolicyNotThisCollector(t *testing.T) {
	reader := &fakeReviewReader{profile: codeProfile(), codeFiles: reviewCodeFiles(), content: reviewContent()}
	client := &fakeReviewClient{reply: oneReviewFinding}
	run := report.Run{}
	// A project that raised the reviewer to fail gets fail, which proves the
	// level is read from the gate and never hard-coded in the collector.
	gate := report.Configure(&schema.Policy{Review: schema.PolicyFail})

	got := reviewFindings(context.Background(), testEnv(), reader, client, gate, &run, "")

	require.Len(t, got, 1)
	require.Equal(t, report.LevelFail, got[0].Level,
		"the manifest raised review to fail, so the finding is a fail")
}

func TestReviewFindings_ADocsOnlyChangeRunsNothingAndPaysNothing(t *testing.T) {
	reader := &fakeReviewReader{profile: docsProfile(), codeFiles: reviewCodeFiles()}
	client := &fakeReviewClient{reply: oneReviewFinding}
	run := report.Run{}

	got := reviewFindings(context.Background(), testEnv(), reader, client,
		report.Configure(nil), &run, "")

	require.Nil(t, got, "a docs-only change touches no code surface, so no review runs")
	require.False(t, reader.codeCalled, "a docs-only change never reads the code diff")
	require.False(t, client.called, "a docs-only change never calls the model")
	require.Empty(t, run.Notes, "nothing happened, so nothing is noted")
}

func TestReviewFindings_NoModelKeyIsAnHonestSkipNote(t *testing.T) {
	reader := &fakeReviewReader{profile: codeProfile(), codeFiles: reviewCodeFiles()}
	run := report.Run{}

	// A nil client is the collector's no-key signal.
	got := reviewFindings(context.Background(), testEnv(), reader, nil,
		report.Configure(nil), &run, "")

	require.Nil(t, got, "with no model to call the reviewer produces no finding")
	require.Len(t, run.Notes, 1, "the skip is named, so 'no key' is never a silent clean pass")
	require.Contains(t, run.Notes[0], "code review skipped: no model key configured")
	require.False(t, reader.codeCalled, "the skip is decided before the code diff is read")
}

func TestReviewFindings_AChangeThatCannotBeReadIsANoteNotAFailure(t *testing.T) {
	reader := &fakeReviewReader{changeErr: errors.New("no base ref")}
	client := &fakeReviewClient{reply: oneReviewFinding}
	run := report.Run{}

	got := reviewFindings(context.Background(), testEnv(), reader, client,
		report.Configure(nil), &run, "")

	require.Nil(t, got, "a diff we could not read is not evidence about the change")
	require.Len(t, run.Notes, 1)
	require.Contains(t, run.Notes[0], "could not read the change")
	require.False(t, client.called, "no model runs against a change we could not classify")
}

func TestReviewFindings_ACodeDiffThatCannotBeReadIsANote(t *testing.T) {
	reader := &fakeReviewReader{profile: codeProfile(), codeErr: errors.New("git blew up")}
	client := &fakeReviewClient{reply: oneReviewFinding}
	run := report.Run{}

	got := reviewFindings(context.Background(), testEnv(), reader, client,
		report.Configure(nil), &run, "")

	require.Nil(t, got)
	require.Len(t, run.Notes, 1)
	require.Contains(t, run.Notes[0], "could not read the code diff")
	require.False(t, client.called, "with no diff to review the model is not called")
}

func TestReviewFindings_AModelErrorIsANoteNotAFinding(t *testing.T) {
	reader := &fakeReviewReader{profile: codeProfile(), codeFiles: reviewCodeFiles(), content: reviewContent()}
	client := &fakeReviewClient{err: errors.New("the provider timed out")}
	run := report.Run{}

	got := reviewFindings(context.Background(), testEnv(), reader, client,
		report.Configure(nil), &run, "")

	require.Empty(t, got, "a call that could not complete reaches no verdict")
	require.Len(t, run.Notes, 1)
	require.Contains(t, run.Notes[0], "could not complete")
}

// The note is posted to the pull request, so the provider's own words never go
// in it: only a fixed sentence and the HTTP status. The whole error, with any
// key in it redacted, goes to stderr for the job's log.
func TestReviewFindings_AModelErrorKeepsTheProvidersWordsOutOfTheReport(t *testing.T) {
	reader := &fakeReviewReader{profile: codeProfile(), codeFiles: reviewCodeFiles(), content: reviewContent()}
	// Put together at run time, because the credential scan reads this file
	// too and cannot tell a made-up key from a live one.
	key := "sk-" + "ant-" + "api03-" + strings.Repeat("Q", 40)
	client := &fakeReviewClient{err: fmt.Errorf("provider said: overloaded, retry with %s: %w",
		key, &review.StatusError{Status: 529})}
	run := report.Run{}
	var stderr bytes.Buffer
	e := testEnv()
	e.Out = NewOutput(io.Discard, &stderr)

	got := reviewFindings(context.Background(), e, reader, client, report.Configure(nil), &run, "")

	require.Empty(t, got)
	require.Equal(t, []string{review.FailureNote(&review.StatusError{Status: 529})}, run.Notes)
	require.Contains(t, run.Notes[0], "with HTTP 529")
	for _, n := range run.Notes {
		require.NotContains(t, n, "overloaded", "the provider's words reached the report")
		require.NotContains(t, n, key)
	}
	require.Contains(t, stderr.String(), "overloaded", "the log lost the detail")
	require.NotContains(t, stderr.String(), key, "the log carried the key unredacted")
}

func TestProfileTouchesCode(t *testing.T) {
	t.Parallel()
	surfaces := []struct {
		surface change.Surface
		want    bool
	}{
		{change.SurfaceCode, true},
		{change.SurfaceAuth, true},
		{change.SurfaceSchema, true},
		{change.SurfaceDocs, false},
		{change.SurfaceConfig, false},
	}
	for _, s := range surfaces {
		p := &change.Profile{Facts: []change.Fact{{Path: "x", Surface: s.surface}}}
		require.Equalf(t, s.want, profileTouchesCode(p), "surface %q", s.surface)
	}
	require.False(t, profileTouchesCode(nil), "a nil profile touches no code")
}

// TestReviewFindings_FiresEndToEndThroughTheRealClient is the collector-level
// proof that the reviewer actually fires: a key in the environment is resolved
// by reviewClient into the real ProviderClient, reviewFindings drives it against
// a change carrying a planted bug, the client posts over real HTTP to a fake
// provider, and the model's answer comes back as a finding in run.Findings. The
// only fake is the provider itself; the key resolution, the client, the guarded
// HTTP path, the parse and the mapping are all the shipping code.
func TestReviewFindings_FiresEndToEndThroughTheRealClient(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/messages", r.URL.Path)
		require.Contains(t, r.Header.Get("x-api-key"), "sk-ant")
		body, _ := json.Marshal(map[string]any{
			"content": []map[string]string{{"type": "text", "text": planted}},
		})
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	// A real Env whose environment carries a key and points the provider at the
	// fake server. reviewClient resolves this exactly as af ci does.
	e := &Env{
		Getenv: func(k string) string {
			return map[string]string{
				"ANTHROPIC_API_KEY":  "sk-ant-e2e",
				"ANTHROPIC_BASE_URL": srv.URL,
			}[k]
		},
		WorkDir: t.TempDir(), Ring: noRing{}, Clock: clock.New(), Redactor: redact.New(),
	}
	client := reviewClient(context.Background(), e)
	require.NotNil(t, client, "a key in the environment resolves into a real client")

	reader := &fakeReviewReader{profile: codeProfile(), codeFiles: []change.File{{
		Path: "app/orders.go", Status: change.StatusModified, Added: 1,
		AddedLines: []change.AddedLine{{N: 7, Text: "return items[len(items)]"}},
	}}, content: map[string]string{
		"app/orders.go": "package app\n\nfunc last(items []int) int {\n\tif len(items) == 0 {\n\t\treturn 0\n\t}\n\treturn items[len(items)]\n}\n",
	}}
	run := report.Run{}

	got := reviewFindings(context.Background(), e, reader, client, report.Configure(nil), &run, "")

	require.Len(t, got, 1, "the planted bug comes back as a finding through the whole real path")
	require.Equal(t, "review.correctness", got[0].Rule)
	require.Equal(t, "app/orders.go:7", got[0].Where)
	require.Equal(t, report.LevelWarn, got[0].Level)
}

const planted = `[{"category":"correctness","severity":"high","file":"app/orders.go","line":7,` +
	`"title":"index out of range on the last element","explanation":"items[len(items)] is one past the end",` +
	`"suggested_fix":"use items[len(items)-1]"}]`

func TestReviewClient_ResolvesAKeyIntoAClientAndIsNilWithout(t *testing.T) {
	t.Parallel()
	// deadRing models a machine with no keyring, so the only key is the one the
	// environment provides. With a key, reviewClient returns a real client; with
	// none, it returns nil, which is the collector's skip signal.
	withKey := &Env{
		Getenv:  func(k string) string { return map[string]string{"ANTHROPIC_API_KEY": "sk-ant-test"}[k] },
		WorkDir: t.TempDir(), Ring: noRing{}, Clock: clock.New(), Redactor: redact.New(),
	}
	require.NotNil(t, reviewClient(context.Background(), withKey),
		"a resolvable key produces a client the collector can call")

	noKey := &Env{
		Getenv:  func(string) string { return "" },
		WorkDir: t.TempDir(), Ring: noRing{}, Clock: clock.New(), Redactor: redact.New(),
	}
	require.Nil(t, reviewClient(context.Background(), noKey),
		"no key resolves to a nil client, which the collector turns into an honest skip note")
}

// The reviewer's notes hold names of files, and a name can hold a secret.
func TestReviewFindings_ANoteDoesNotShowASecretInAName(t *testing.T) {
	r := redact.New()
	r.Register("hunter2-hunter2")
	files := reviewCodeFiles()
	files[0].Path = "app/hunter2-hunter2.go"
	run := report.Run{}
	reviewFindings(context.Background(), &Env{Redactor: r, Getenv: func(string) string { return "" }}, &fakeReviewReader{profile: codeProfile(), codeFiles: files},
		&fakeReviewClient{reply: "[]"}, report.Configure(nil), &run, "")
	require.Len(t, run.Notes, 1)
	require.Contains(t, run.Notes[0], "could not read the full contents of app/")
	require.NotContains(t, run.Notes[0], "hunter2")
}

// A secret that begins in one name and ends in another would take the names
// between them out of the line.
func TestReviewFindings_ANameCannotTakeAnotherOutOfTheLine(t *testing.T) {
	var files []change.File
	for i := range review.DefaultCaps.MaxFiles * review.DefaultCaps.MaxParts {
		files = append(files, change.File{Path: fmt.Sprintf("app/%03d.go", i), AddedLines: []change.AddedLine{{N: 1, Text: "x"}}})
	}
	for _, name := range []string{"-----BEGIN PRIVATE KEY-----.go", "-----BZbetween.go", "-----END PRIVATE KEY-----.go"} {
		files = append(files, change.File{Path: "test/" + name, AddedLines: []change.AddedLine{{N: 1, Text: "x"}}, Aside: true, MayWait: true})
	}
	run := report.Run{}
	reviewFindings(context.Background(), testEnv(), &fakeReviewReader{profile: codeProfile(), codeFiles: files},
		&fakeReviewClient{reply: "[]"}, report.Configure(nil), &run, "")
	said := strings.Join(run.Notes, " ")
	require.Contains(t, said, "comes last: test/")
	require.Contains(t, said, "test/-----BZbetween.go")
	require.NotContains(t, said, "BEGIN PRIVATE")
}

// The checks are started by the same list that they are given. A source file can
// come behind more files than are classified, and a list of packages too. A script that
// only loses its first line is read by nobody afterwards.
func TestReviewFindings_TheModelIsAskedAboutEverythingTheReviewIsGiven(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(write func(name, text string))
		want   string
	}{
		"a script without its first line": {func(write func(name, text string)) { write("tools/deploy", "check\n") }, "- #!/bin/sh"},
		"behind many other files": {func(write func(name, text string)) {
			for i := range change.MaxFiles {
				write(fmt.Sprintf("a/%04d.md", i), "1\n")
			}
			write("server/pay.js", "pay()\n")
			write("package.json", "{}\n")
		}, "+ 1: pay()"},
		"nothing for the review": {func(write func(name, text string)) { write("a/1.md", "1\n") }, ""},
	} {
		t.Run(name, func(t *testing.T) {
			e, o := inARepository(t, func(write func(name, text string)) { write("tools/deploy", "#!/bin/sh\ncheck\n") }, tc.change)
			client, run := &fakeReviewClient{t: t, reply: "[]"}, report.Run{}
			reviewFindings(context.Background(), e, o, client, report.Configure(nil), &run, "")
			require.Equal(t, tc.want != "", client.called, "%v", run.Notes)
			require.Contains(t, client.gotUser, tc.want)
			profile, err := o.Change(context.Background(), env.ChangeOptions{Getenv: e.Getenv})
			require.NoError(t, err)
			require.Equal(t, name == "behind many other files", profileTouchesDependency(profile))
			require.Equal(t, tc.want != "", profile.Everything, "a list that was cut narrows nothing")
		})
	}
}

// inARepository is a change in a real one, as af ci finds it in a pull request.
func inARepository(t *testing.T, before, after func(write func(name, text string))) (*Env, *env.Orchestrator) {
	t.Helper()
	root := t.TempDir()
	git := func(args ...string) {
		out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.test", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	write := func(name, text string) {
		require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, name)), 0o750))
		require.NoError(t, os.WriteFile(filepath.Join(root, name), []byte(text), 0o600))
	}
	git("init", "-q", "-b", "change")
	before(write)
	git("add", "-A")
	git("commit", "-qm", "base")
	git("update-ref", "refs/remotes/origin/main", "HEAD")
	after(write)
	git("add", "-A")
	git("commit", "-qm", "change")
	e := testEnv()
	e.Getenv = func(k string) string { return map[string]string{"GITHUB_BASE_REF": "main"}[k] }
	o, err := env.New(env.Options{Root: root, Branch: "change", Clock: clock.New(), Redactor: e.Redactor, Getenv: e.Getenv, Manifest: &schema.Manifest{Name: "app"}})
	require.NoError(t, err)
	return e, o
}

// A change that only takes a guard away: the model says so on the line that is gone, and
// what the project set for the review decides if the change can be merged.
func TestReviewFindings_ARemovedGuardIsJudgedByThePolicy(t *testing.T) {
	const guard = "  if (!user.isAdmin) return false;\n"
	for name, tc := range map[string]struct {
		policy          *schema.Policy
		verdict, answer string
	}{
		"as it comes":  {nil, report.VerdictWarn, "Antifailure: Ready to merge"},
		"review: fail": {&schema.Policy{Review: schema.PolicyFail}, report.VerdictFail, "Antifailure: Not ready to merge"},
	} {
		t.Run(name, func(t *testing.T) {
			refund := func(guard string) func(func(name, text string)) {
				return func(write func(name, text string)) {
					write("server/refund.js", "function mayRefund(user) {\n"+guard+"  return true;\n}\n")
				}
			}
			e, o := inARepository(t, refund(guard), refund(""))
			client := &fakeReviewClient{t: t, reply: `[{"category":"security","severity":"high","file":"server/refund.js","line":2,` +
				`"title":"anybody may refund an order","explanation":"x","suggested_fix":"y"}]`}
			run := report.Run{Workflows: []report.Workflow{{Name: "x", Verdict: report.VerdictPass}}, Declared: 1}
			run.Findings = reviewFindings(context.Background(), e, o, client, report.Configure(tc.policy), &run, "")
			require.Contains(t, client.gotUser, "- "+guard+"  2:   return true;")
			require.Len(t, run.Findings, 1, "%v", run.Notes)
			require.Equal(t, "server/refund.js:2", run.Findings[0].Where)
			require.Equal(t, tc.verdict, run.Verdict())
			said := run.Markdown()
			require.Contains(t, said, tc.answer)
			require.Contains(t, said, "anybody may refund an order")
		})
	}
}

// A password that stands in a file which nobody reviews is hidden in the ones that somebody
// does, or the report holds the change. This is the way of af ci, with a real repository.
func TestReviewFindings_ASecretOfAFileThatIsNotReviewedIsHidden(t *testing.T) {
	t.Parallel()
	modelcalltest.MovedSecrets(t, func(t *testing.T, root string) (string, bool) {
		e := testEnv()
		e.Getenv = func(k string) string { return map[string]string{"GITHUB_BASE_REF": "main"}[k] }
		o, err := env.New(env.Options{Root: root, Branch: "change", Clock: clock.New(), Redactor: e.Redactor, Getenv: e.Getenv, Manifest: &schema.Manifest{Name: "app"}})
		require.NoError(t, err)
		client, run := &fakeReviewClient{t: t, reply: "[]"}, report.Run{}
		reviewFindings(context.Background(), e, o, client, report.Configure(nil), &run, "")
		return client.gotUser, slices.ContainsFunc(run.Notes, report.HoldsBack)
	})
}

// bothSides is the function of a RepoReader as the reader that the test asks for.
type bothSides func(path string, base bool) (string, bool, error)

func (r bothSides) FullFile(_ context.Context, path string) (string, bool, error) {
	return r(path, false)
}

func (r bothSides) OldFile(_ context.Context, path string) (string, bool, error) {
	return r(path, true)
}

// The reviewer reads several files at the same time. Every reader that af ci can have answers
// each call with its own file, of a commit and of what is on disk.
func TestReviewFindings_ItsReadersCanBeCalledSideBySide(t *testing.T) {
	t.Parallel()
	for name, disk := range map[string]bool{"a commit": false, "on disk": true} {
		open := func(t *testing.T, root string) liveTarget {
			o, err := env.New(env.Options{Root: root, Branch: "change", Clock: clock.New(), Manifest: &schema.Manifest{Name: "app"}})
			require.NoError(t, err)
			return liveTarget{Orchestrator: o, workingTree: disk}
		}
		opts := env.ChangeOptions{Base: "main"}
		t.Run(name+", for the reviewer", func(t *testing.T) {
			modelcalltest.ReadSideBySide(t, func(t *testing.T, root string) modelcalltest.Reader {
				return newReviewContext(t.Context(), open(t, root), opts)
			})
		})
		t.Run(name+", of the repository", func(t *testing.T) {
			modelcalltest.ReadSideBySide(t, func(t *testing.T, root string) modelcalltest.Reader {
				read, err := open(t, root).RepoReader(t.Context(), opts)
				require.NoError(t, err)
				return bothSides(read)
			})
		})
	}
}

// Nobody knows which secrets a file had that could not be read, so the change is not ready.
func TestReviewFindings_AFileThatCouldNotBeReadAsItWasHolds(t *testing.T) {
	run := report.Run{}
	reader := &fakeReviewReader{profile: codeProfile(), codeFiles: reviewCodeFiles(), content: reviewContent(), repoErr: errors.New("password=velvetOtter29")}
	reviewFindings(context.Background(), testEnv(), reader, &fakeReviewClient{reply: "[]"}, report.Configure(nil), &run, "")
	require.Len(t, run.Notes, 1)
	require.Contains(t, run.Notes[0], "a changed file could not be searched for secrets")
	require.NotContains(t, run.Notes[0], "velvetOtter29")
	require.True(t, report.HoldsBack(run.Notes[0]))
}

// Without the list of all files nobody knows what to hide, so no model is asked.
func TestReviewFindings_WithoutAllFilesNothingIsSent(t *testing.T) {
	run, client := report.Run{}, &fakeReviewClient{reply: "[]"}
	reader := &fakeReviewReader{profile: codeProfile(), codeFiles: reviewCodeFiles(), changedErr: errors.New("password=velvetOtter29")}
	require.Empty(t, reviewFindings(context.Background(), testEnv(), reader, client, report.Configure(nil), &run, ""))
	require.False(t, client.called)
	require.Len(t, run.Notes, 1)
	require.True(t, report.HoldsBack(run.Notes[0]))
	require.NotContains(t, run.Notes[0], "velvetOtter29")
}

// A value that could not be looked up may stand in the code, and the report says so.
func TestReviewFindings_SaysWhichValueWasNotKnown(t *testing.T) {
	run := report.Run{}
	reader := &fakeReviewReader{profile: codeProfile(), codeFiles: reviewCodeFiles(), unknown: []string{"the value of DB_URL could not be looked up"}}
	reviewFindings(context.Background(), testEnv(), reader, &fakeReviewClient{reply: "[]"}, report.Configure(nil), &run, "")
	require.Contains(t, run.Notes, "the value of DB_URL could not be looked up")
}

// What the run knows to be secret is known before the model is asked, whatever its
// shape: the model's own key and the secrets that the manifest names.
func TestReviewFindings_TheModelNeverGetsASecretThatTheRunKnows(t *testing.T) {
	t.Parallel()
	const key, named = "tulip-field-seventeen", "marigold-orchard-plum"
	var got string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		got = string(raw)
		_, _ = io.WriteString(w, `{"content":[{"type":"text","text":"[]"}]}`)
	}))
	t.Cleanup(srv.Close)
	e := &Env{
		Getenv: func(k string) string {
			return map[string]string{"ANTHROPIC_API_KEY": key, "ANTHROPIC_BASE_URL": srv.URL}[k]
		},
		WorkDir: t.TempDir(), Ring: noRing{}, Clock: clock.New(), Redactor: redact.New(),
	}
	reader := &fakeReviewReader{profile: codeProfile(), codeFiles: reviewCodeFiles(), secret: named, content: map[string]string{
		"app/pay.go": "package app\n\nvar a, b = \"" + key + "\", \"" + named + "\"\n",
	}}
	reviewFindings(context.Background(), e, reader, reviewClient(context.Background(), e), report.Configure(nil), &report.Run{}, "")
	require.Contains(t, got, "var a, b = ", "the control: the file was sent")
	require.NotContains(t, got, key)
	require.NotContains(t, got, named)
}

// firstPartOnly answers for the part with the first file and fails for the others.
type firstPartOnly struct {
	t     *testing.T
	reply string
}

func (c firstPartOnly) Complete(_ context.Context, prompt modelcall.Safe) (string, error) {
	if _, user := modelcalltest.Read(c.t, prompt); strings.Contains(user, "app/000.go") {
		return c.reply, nil
	}
	return "", errors.New("words of the provider")
}

// A large change is asked about in parts. One that fails says so in the report,
// keeps the change from being ready, and takes no finding of the others with it.
func TestReviewFindings_APartThatFailsIsSaidAndTheFindingsStay(t *testing.T) {
	var files []change.File
	for i := range review.DefaultCaps.MaxFiles + 1 {
		files = append(files, change.File{Path: fmt.Sprintf("app/%03d.go", i), AddedLines: []change.AddedLine{{N: 1, Text: "x"}}})
	}
	e, log := testEnv(), &bytes.Buffer{}
	e.Out = NewOutput(log, log)
	run := report.Run{Workflows: []report.Workflow{{Name: "x", Verdict: report.VerdictPass}}, Declared: 1}
	got := reviewFindings(context.Background(), e, &fakeReviewReader{profile: codeProfile(), codeFiles: files},
		firstPartOnly{t, `[{"file":"app/000.go","line":1,"title":"off by one"}]`}, report.Configure(nil), &run, "")
	require.Len(t, got, 1)
	require.Equal(t, "app/000.go:1", got[0].Where)
	said := strings.Join(run.Notes, "\n")
	require.Contains(t, said, "the code review asked the model in 2 parts")
	require.Contains(t, said, "part 2 of 2 of the code review reached no verdict, because the model call failed")
	require.Contains(t, said, "Not reviewed: app/040.go")
	require.NotContains(t, said, "words of the provider")
	require.Contains(t, log.String(), "words of the provider")
	require.Contains(t, run.Markdown(), "Could not tell")
}
