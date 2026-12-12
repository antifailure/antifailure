package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"
)

// Three commits, and the builds that name them. oldSHA is the commit the
// current latest was cut from, newSHA is the build under test, and newerSHA is a
// build that finished first and is already serving in some cases.
const (
	repo      = "example/app"
	oldSHA    = "1111111111111111111111111111111111111111"
	newSHA    = "2222222222222222222222222222222222222222"
	newerSHA  = "3333333333333333333333333333333333333333"
	annSHA    = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	oldTag    = "build-20261211-100000-1111111"
	newTag    = "build-20261212-100000-2222222"
	newerTag  = "build-20261212-110000-3333333"
	testToken = "test-token-not-real"
)

// reply is one canned answer from the fake. A route with several replies gives
// them in order, and the last one repeats, which is how a test makes the
// latest change between two reads.
type reply struct {
	status int
	body   string
}

// fakeGitHub is a stand-in for the GitHub endpoints promote uses. It records
// every request it receives, so a test can assert both the decision and the
// exact set of writes, and it fails any request it was not told about.
type fakeGitHub struct {
	srv      *httptest.Server
	mu       sync.Mutex
	routes   map[string][]reply
	hits     map[string]int
	reads    []string
	writes   []string
	auth     []string
	unrouted []string
}

func newFakeGitHub(t *testing.T) *fakeGitHub {
	t.Helper()
	f := &fakeGitHub{routes: map[string][]reply{}, hits: map[string]int{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.srv.Close)
	return f
}

// on registers replies for a key of the form "METHOD /path", or
// "METHOD /path?query" when the query matters.
func (f *fakeGitHub) on(key string, replies ...reply) {
	f.routes[key] = replies
}

func (f *fakeGitHub) serve(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	defer f.mu.Unlock()

	key := r.Method + " " + r.URL.Path
	if r.URL.RawQuery != "" {
		if _, ok := f.routes[key+"?"+r.URL.RawQuery]; ok {
			key += "?" + r.URL.RawQuery
		}
	}
	f.auth = append(f.auth, r.Header.Get("Authorization"))
	if r.Method == http.MethodGet {
		f.reads = append(f.reads, key)
	} else {
		entry := key
		if len(raw) > 0 {
			entry += " " + string(raw)
		}
		f.writes = append(f.writes, entry)
	}

	replies, ok := f.routes[key]
	if !ok {
		f.unrouted = append(f.unrouted, key)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"message":"the test did not route this request"}`)
		return
	}
	i := f.hits[key]
	f.hits[key]++
	if i >= len(replies) {
		i = len(replies) - 1
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(replies[i].status)
	_, _ = io.WriteString(w, replies[i].body)
}

// runPromote runs the command against the fake, with the token set the way a
// workflow sets it.
func runPromote(t *testing.T, f *fakeGitHub, args ...string) (int, string, string) {
	t.Helper()
	t.Setenv("GH_TOKEN", testToken)
	t.Setenv("GITHUB_TOKEN", "")
	var out, errb bytes.Buffer
	code := run(append(args, "-repo", repo, "-api", f.srv.URL), &out, &errb)
	return code, out.String(), errb.String()
}

func applyLive(sha, tag string, extra ...string) []string {
	return append([]string{"apply", "-sha", sha, "-tag", tag, "-channel", "live"}, extra...)
}

func applyTest(sha, tag string) []string {
	return []string{"apply", "-sha", sha, "-tag", tag, "-channel", "test", "-move-tag", "v1"}
}

// Helpers that build the answers GitHub gives. Keeping them here means a test
// reads as the scenario, not as a page of JSON.

func ok() reply { return reply{http.StatusOK, `{}`} }

func notFound() reply {
	return reply{http.StatusNotFound, `{"message":"Not Found"}`}
}

func release(id int64, tag string, draft bool) reply {
	b, _ := json.Marshal(Release{ID: id, Tag: tag, Draft: draft, Prerelease: !draft, CreatedAt: time.Now()})
	return reply{http.StatusOK, string(b)}
}

func commitRef(sha string) reply {
	return reply{http.StatusOK, fmt.Sprintf(`{"object":{"sha":%q,"type":"commit"}}`, sha)}
}

func annotatedRef(tagObjectSHA string) reply {
	return reply{http.StatusOK, fmt.Sprintf(`{"object":{"sha":%q,"type":"tag"}}`, tagObjectSHA)}
}

func compare(status string) reply {
	return reply{http.StatusOK, fmt.Sprintf(`{"status":%q}`, status)}
}

// latestAt sets the latest release to a build and makes its tag point at sha.
func latestAt(f *fakeGitHub, id int64, tag, sha string) {
	f.on("GET /repos/"+repo+"/releases/latest", release(id, tag, false))
	f.on("GET /repos/"+repo+"/git/ref/tags/"+tag, commitRef(sha))
}

func noLatest(f *fakeGitHub) {
	f.on("GET /repos/"+repo+"/releases/latest", notFound())
}

func compareTo(f *fakeGitHub, base, head, status string) {
	f.on("GET /repos/"+repo+"/compare/"+base+"..."+head, compare(status))
}

// promoteWrites registers the answers a successful promotion of newTag needs:
// the release to publish and the tag to move.
func promoteWrites(f *fakeGitHub, releaseID int64) {
	f.on("GET /repos/"+repo+"/releases/tags/"+newTag, release(releaseID, newTag, false))
	f.on(fmt.Sprintf("PATCH /repos/%s/releases/%d", repo, releaseID), ok())
	f.on("PATCH /repos/"+repo+"/git/refs/tags/v1", ok())
}

func releasePatch(id int64) string {
	return fmt.Sprintf(`PATCH /repos/%s/releases/%d {"draft":false,"make_latest":"true","prerelease":false}`, repo, id)
}

func tagPatch(sha string) string {
	return fmt.Sprintf(`PATCH /repos/%s/git/refs/tags/v1 {"force":true,"sha":%q}`, repo, sha)
}

func assertWrites(t *testing.T, f *fakeGitHub, want ...string) {
	t.Helper()
	if len(f.writes) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(f.writes, want) {
		t.Fatalf("writes\n  got  %q\n  want %q", f.writes, want)
	}
}

func assertNoWrites(t *testing.T, f *fakeGitHub) {
	t.Helper()
	assertWrites(t, f)
}

func assertNothingUnrouted(t *testing.T, f *fakeGitHub) {
	t.Helper()
	if len(f.unrouted) > 0 {
		t.Fatalf("the command asked for answers the test did not set up: %q", f.unrouted)
	}
}

func assertExit(t *testing.T, got, want int, stderr string) {
	t.Helper()
	if got != want {
		t.Fatalf("exit %d, want %d. stderr: %s", got, want, stderr)
	}
}

// (a) There is no latest release yet. The build is promoted, and there is no
// compare call because there is nothing to compare against.
func TestApplyPromotesWhenThereIsNoLatest(t *testing.T) {
	f := newFakeGitHub(t)
	noLatest(f)
	promoteWrites(f, 77)

	code, out, errb := runPromote(t, f, applyLive(newSHA, newTag, "-move-tag", "v1")...)
	assertExit(t, code, 0, errb)
	if !strings.Contains(out, "decision=PROMOTE") {
		t.Fatalf("no PROMOTE in output: %s", out)
	}
	assertWrites(t, f, releasePatch(77), tagPatch(newSHA))
	assertNothingUnrouted(t, f)
}

// (b) The current latest is an older commit and the build is ahead of it. The
// build is promoted and the moving tag follows.
func TestApplyPromotesAheadOfOlderLatestAndMovesTag(t *testing.T) {
	f := newFakeGitHub(t)
	latestAt(f, 50, oldTag, oldSHA)
	compareTo(f, oldSHA, newSHA, "ahead")
	promoteWrites(f, 77)

	code, out, errb := runPromote(t, f, applyLive(newSHA, newTag, "-move-tag", "v1")...)
	assertExit(t, code, 0, errb)
	if !strings.Contains(out, "decision=PROMOTE") || !strings.Contains(out, "promoted "+newTag) {
		t.Fatalf("output does not show a promotion: %s", out)
	}
	assertWrites(t, f, releasePatch(77), tagPatch(newSHA))
	assertNothingUnrouted(t, f)
}

// (c) The latest was cut from this very commit. Nothing is published again. The
// moving tag is still set, which is idempotent, and that is the only write.
func TestApplyAlreadyLiveOnlyEnsuresTheMovedTag(t *testing.T) {
	f := newFakeGitHub(t)
	latestAt(f, 50, newTag, newSHA)
	compareTo(f, newSHA, newSHA, "identical")
	f.on("PATCH /repos/"+repo+"/git/refs/tags/v1", ok())

	code, out, errb := runPromote(t, f, applyLive(newSHA, newTag, "-move-tag", "v1")...)
	assertExit(t, code, 0, errb)
	if !strings.Contains(out, "decision=ALREADY_LIVE") {
		t.Fatalf("no ALREADY_LIVE in output: %s", out)
	}
	assertWrites(t, f, tagPatch(newSHA))
	assertNothingUnrouted(t, f)
}

// (c, second half) Already live with no moved tag asked for has nothing to do.
func TestApplyAlreadyLiveWithoutMovedTagWritesNothing(t *testing.T) {
	f := newFakeGitHub(t)
	latestAt(f, 50, newTag, newSHA)
	compareTo(f, newSHA, newSHA, "identical")

	code, _, errb := runPromote(t, f, applyLive(newSHA, newTag)...)
	assertExit(t, code, 0, errb)
	assertNoWrites(t, f)
}

// (d) A newer build is already serving. This build is skipped, and skipping is
// a clean exit, not a failure.
func TestApplySkipsWhenNewerBuildIsLive(t *testing.T) {
	f := newFakeGitHub(t)
	latestAt(f, 60, newerTag, newerSHA)
	compareTo(f, newerSHA, newSHA, "behind")

	code, out, errb := runPromote(t, f, applyLive(newSHA, newTag, "-move-tag", "v1")...)
	assertExit(t, code, 0, errb)
	if !strings.Contains(out, "decision=SKIP_NEWER_LIVE") {
		t.Fatalf("no SKIP_NEWER_LIVE in output: %s", out)
	}
	assertNoWrites(t, f)
	assertNothingUnrouted(t, f)
}

// (e) The build and the latest diverged. Nothing is written and the command
// fails, because a linear main cannot produce this and somebody must look.
func TestApplyRefusesDivergedWithoutWriting(t *testing.T) {
	f := newFakeGitHub(t)
	latestAt(f, 50, oldTag, oldSHA)
	compareTo(f, oldSHA, newSHA, "diverged")

	code, out, errb := runPromote(t, f, applyLive(newSHA, newTag, "-move-tag", "v1")...)
	assertExit(t, code, 1, errb)
	if !strings.Contains(out, "decision=REFUSE_DIVERGED") {
		t.Fatalf("no REFUSE_DIVERGED in output: %s", out)
	}
	assertNoWrites(t, f)
}

// (f) The latest changes between the decision and the write. The second read
// differs, so the command decides again against the NEW latest. The final
// outcome follows that newer latest, which here is a skip.
func TestApplyRedecidesWhenLatestMovesUnderIt(t *testing.T) {
	f := newFakeGitHub(t)
	f.on("GET /repos/"+repo+"/releases/latest",
		release(50, oldTag, false),   // first read, what decide saw
		release(60, newerTag, false), // second read, a newer build went live meanwhile
	)
	f.on("GET /repos/"+repo+"/git/ref/tags/"+oldTag, commitRef(oldSHA))
	f.on("GET /repos/"+repo+"/git/ref/tags/"+newerTag, commitRef(newerSHA))
	compareTo(f, oldSHA, newSHA, "ahead")
	compareTo(f, newerSHA, newSHA, "behind")
	promoteWrites(f, 77)

	code, out, errb := runPromote(t, f, applyLive(newSHA, newTag, "-move-tag", "v1")...)
	assertExit(t, code, 0, errb)
	if !strings.Contains(out, "moved from "+oldTag+" to "+newerTag) {
		t.Fatalf("the moved latest was not reported: %s", out)
	}
	if !strings.Contains(out, "decision=SKIP_NEWER_LIVE") {
		t.Fatalf("the second decision did not follow the new latest: %s", out)
	}
	assertNoWrites(t, f)
	assertNothingUnrouted(t, f)
}

// (f, other direction) The latest was missing at first and then appears as an
// older build. The second decision is an ahead, so the build is promoted, and
// the release is written once, after the answer settled.
func TestApplyRedecidesAndPromotesAgainstNewLatest(t *testing.T) {
	f := newFakeGitHub(t)
	f.on("GET /repos/"+repo+"/releases/latest",
		notFound(),
		release(50, oldTag, false),
	)
	f.on("GET /repos/"+repo+"/git/ref/tags/"+oldTag, commitRef(oldSHA))
	compareTo(f, oldSHA, newSHA, "ahead")
	promoteWrites(f, 77)

	code, out, errb := runPromote(t, f, applyLive(newSHA, newTag, "-move-tag", "v1")...)
	assertExit(t, code, 0, errb)
	if !strings.Contains(out, "moved from no latest release to "+oldTag) {
		t.Fatalf("the moved latest was not reported: %s", out)
	}
	assertWrites(t, f, releasePatch(77), tagPatch(newSHA))
}

// The latest keeps moving on every read. After three tries the command gives up
// and writes nothing, because a promotion that cannot settle must not happen.
func TestApplyGivesUpAfterThreeMovingReads(t *testing.T) {
	f := newFakeGitHub(t)
	f.on("GET /repos/"+repo+"/releases/latest",
		release(50, oldTag, false), release(60, newerTag, false),
		release(50, oldTag, false), release(60, newerTag, false),
		release(50, oldTag, false), release(60, newerTag, false),
	)
	f.on("GET /repos/"+repo+"/git/ref/tags/"+oldTag, commitRef(oldSHA))
	f.on("GET /repos/"+repo+"/git/ref/tags/"+newerTag, commitRef(newerSHA))
	compareTo(f, oldSHA, newSHA, "ahead")
	compareTo(f, newerSHA, newSHA, "ahead")
	promoteWrites(f, 77)

	code, _, errb := runPromote(t, f, applyLive(newSHA, newTag, "-move-tag", "v1")...)
	assertExit(t, code, 1, errb)
	if !strings.Contains(errb, "kept changing") {
		t.Fatalf("no explanation of the give up: %s", errb)
	}
	assertNoWrites(t, f)
}

// (g) The test channel never writes, whatever the decision. Each row gets every
// write route registered, so a write would be recorded and fail the row.
func TestTestChannelNeverWrites(t *testing.T) {
	cases := []struct {
		name      string
		setup     func(f *fakeGitHub)
		wantExit  int
		wantLines []string
	}{
		{
			name:      "no latest would promote",
			setup:     func(f *fakeGitHub) { noLatest(f) },
			wantExit:  0,
			wantLines: []string{"decision=PROMOTE", "would promote " + newTag},
		},
		{
			name: "ahead would promote",
			setup: func(f *fakeGitHub) {
				latestAt(f, 50, oldTag, oldSHA)
				compareTo(f, oldSHA, newSHA, "ahead")
			},
			wantExit:  0,
			wantLines: []string{"decision=PROMOTE", "would promote " + newTag},
		},
		{
			name: "identical is already live",
			setup: func(f *fakeGitHub) {
				latestAt(f, 50, newTag, newSHA)
				compareTo(f, newSHA, newSHA, "identical")
			},
			wantExit:  0,
			wantLines: []string{"decision=ALREADY_LIVE"},
		},
		{
			name: "behind is skipped",
			setup: func(f *fakeGitHub) {
				latestAt(f, 60, newerTag, newerSHA)
				compareTo(f, newerSHA, newSHA, "behind")
			},
			wantExit:  0,
			wantLines: []string{"decision=SKIP_NEWER_LIVE"},
		},
		{
			name: "diverged is refused",
			setup: func(f *fakeGitHub) {
				latestAt(f, 50, oldTag, oldSHA)
				compareTo(f, oldSHA, newSHA, "diverged")
			},
			wantExit:  1,
			wantLines: []string{"decision=REFUSE_DIVERGED"},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeGitHub(t)
			c.setup(f)
			// Every write the live path could make is routed, so a write is
			// recorded rather than refused by the fake.
			promoteWrites(f, 77)
			f.on("PATCH /repos/"+repo+"/git/refs/tags/v1", ok())

			code, out, errb := runPromote(t, f, applyTest(newSHA, newTag)...)
			assertExit(t, code, c.wantExit, errb)
			for _, line := range c.wantLines {
				if !strings.Contains(out, line) {
					t.Fatalf("output missing %q: %s", line, out)
				}
			}
			assertNoWrites(t, f)
		})
	}
}

// (h) The release for the tag is missing, or is still a draft. Both fail, and
// neither writes anything.
func TestApplyFailsWhenReleaseIsMissingOrDraft(t *testing.T) {
	cases := []struct {
		name  string
		setup func(f *fakeGitHub)
		want  string
	}{
		{
			name: "release for the tag does not exist",
			setup: func(f *fakeGitHub) {
				f.on("GET /repos/"+repo+"/releases/tags/"+newTag, notFound())
			},
			want: "no release is named",
		},
		{
			name: "release is still a draft",
			setup: func(f *fakeGitHub) {
				f.on("GET /repos/"+repo+"/releases/tags/"+newTag, release(77, newTag, true))
			},
			want: "still a draft",
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newFakeGitHub(t)
			noLatest(f)
			// The write routes go first, so the row's own answer for the release
			// lookup replaces the success the helper would otherwise give.
			promoteWrites(f, 77)
			c.setup(f)

			code, _, errb := runPromote(t, f, applyLive(newSHA, newTag, "-move-tag", "v1")...)
			assertExit(t, code, 1, errb)
			if !strings.Contains(errb, c.want) {
				t.Fatalf("stderr %q does not say %q", errb, c.want)
			}
			assertNoWrites(t, f)
		})
	}
}

// (i) The latest's tag is an annotated tag. The commit is read through the tag
// object, and the compare uses that commit, not the tag object's sha.
func TestApplyDereferencesAnnotatedTag(t *testing.T) {
	f := newFakeGitHub(t)
	f.on("GET /repos/"+repo+"/releases/latest", release(50, oldTag, false))
	f.on("GET /repos/"+repo+"/git/ref/tags/"+oldTag, annotatedRef(annSHA))
	f.on("GET /repos/"+repo+"/git/tags/"+annSHA, reply{http.StatusOK,
		fmt.Sprintf(`{"sha":%q,"object":{"sha":%q,"type":"commit"}}`, annSHA, oldSHA)})
	compareTo(f, oldSHA, newSHA, "ahead")
	promoteWrites(f, 77)

	code, _, errb := runPromote(t, f, applyLive(newSHA, newTag, "-move-tag", "v1")...)
	assertExit(t, code, 0, errb)
	if !contains(f.reads, "GET /repos/"+repo+"/compare/"+oldSHA+"..."+newSHA) {
		t.Fatalf("the compare did not use the dereferenced commit; reads were %q", f.reads)
	}
	assertWrites(t, f, releasePatch(77), tagPatch(newSHA))
	assertNothingUnrouted(t, f)
}

// The moving tag does not exist yet. GitHub's 404 on the update leads to a
// create, and the create is the only extra write.
func TestApplyCreatesMovedTagWhenAbsent(t *testing.T) {
	f := newFakeGitHub(t)
	noLatest(f)
	f.on("GET /repos/"+repo+"/releases/tags/"+newTag, release(77, newTag, false))
	f.on("PATCH /repos/"+repo+"/releases/77", ok())
	f.on("PATCH /repos/"+repo+"/git/refs/tags/v1", notFound())
	f.on("POST /repos/"+repo+"/git/refs", ok())

	code, _, errb := runPromote(t, f, applyLive(newSHA, newTag, "-move-tag", "v1")...)
	assertExit(t, code, 0, errb)
	assertWrites(t, f,
		releasePatch(77),
		tagPatch(newSHA),
		fmt.Sprintf(`POST /repos/%s/git/refs {"ref":"refs/tags/v1","sha":%q}`, repo, newSHA),
	)
}

// Without -move-tag only the release is written.
func TestApplyWithoutMovedTagOnlyPublishes(t *testing.T) {
	f := newFakeGitHub(t)
	noLatest(f)
	f.on("GET /repos/"+repo+"/releases/tags/"+newTag, release(77, newTag, false))
	f.on(fmt.Sprintf("PATCH /repos/%s/releases/77", repo), ok())

	code, _, errb := runPromote(t, f, applyLive(newSHA, newTag)...)
	assertExit(t, code, 0, errb)
	assertWrites(t, f, releasePatch(77))
}

// The decide subcommand reports and never writes, whatever it finds.
func TestDecideCommandReportsOnly(t *testing.T) {
	f := newFakeGitHub(t)
	latestAt(f, 50, oldTag, oldSHA)
	compareTo(f, oldSHA, newSHA, "ahead")

	code, out, errb := runPromote(t, f, "decide", "-sha", newSHA, "-tag", newTag)
	assertExit(t, code, 0, errb)
	if !strings.HasPrefix(out, "decision=PROMOTE\n") {
		t.Fatalf("output %q does not start with the decision", out)
	}
	assertNoWrites(t, f)
}

// The token is refused before any request is sent, with a message that says
// what to set. GH_TOKEN wins over GITHUB_TOKEN when both are set.
func TestTokenIsRequiredAndGHTokenWins(t *testing.T) {
	f := newFakeGitHub(t)
	noLatest(f)

	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	var out, errb bytes.Buffer
	code := run([]string{"decide", "-repo", repo, "-api", f.srv.URL, "-sha", newSHA, "-tag", newTag}, &out, &errb)
	assertExit(t, code, 1, errb.String())
	if !strings.Contains(errb.String(), "GH_TOKEN") {
		t.Fatalf("the refusal does not name the variable to set: %s", errb.String())
	}
	if len(f.reads) != 0 {
		t.Fatalf("a request was sent without a token: %q", f.reads)
	}

	t.Setenv("GITHUB_TOKEN", "fallback-token-not-real")
	t.Setenv("GH_TOKEN", "")
	out.Reset()
	errb.Reset()
	if code := run([]string{"decide", "-repo", repo, "-api", f.srv.URL, "-sha", newSHA, "-tag", newTag}, &out, &errb); code != 0 {
		t.Fatalf("GITHUB_TOKEN alone was refused: %s", errb.String())
	}
	if got := f.auth[len(f.auth)-1]; got != "Bearer fallback-token-not-real" {
		t.Fatalf("GITHUB_TOKEN not used: %q", got)
	}

	t.Setenv("GH_TOKEN", "preferred-token-not-real")
	out.Reset()
	errb.Reset()
	if code := run([]string{"decide", "-repo", repo, "-api", f.srv.URL, "-sha", newSHA, "-tag", newTag}, &out, &errb); code != 0 {
		t.Fatalf("GH_TOKEN was refused: %s", errb.String())
	}
	if got := f.auth[len(f.auth)-1]; got != "Bearer preferred-token-not-real" {
		t.Fatalf("GH_TOKEN did not win: %q", got)
	}
}

func TestUsageErrorsWriteNothing(t *testing.T) {
	f := newFakeGitHub(t)
	cases := []struct {
		name string
		args []string
		want int
	}{
		{"no command", nil, 2},
		{"unknown command", []string{"publish"}, 2},
		{"bad repository", []string{"decide", "-repo", "no-slash", "-sha", newSHA, "-tag", newTag}, 2},
		{"short sha", []string{"decide", "-repo", repo, "-sha", "abc", "-tag", newTag}, 2},
		{"bad tag", []string{"decide", "-repo", repo, "-sha", newSHA, "-tag", "v1.10.0"}, 2},
		{"missing channel", []string{"apply", "-repo", repo, "-sha", newSHA, "-tag", newTag}, 2},
		{"unknown channel", []string{"apply", "-repo", repo, "-sha", newSHA, "-tag", newTag, "-channel", "beta"}, 2},
		{"move tag with spaces", []string{"apply", "-repo", repo, "-sha", newSHA, "-tag", newTag, "-channel", "live", "-move-tag", "v 1"}, 2},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("GH_TOKEN", testToken)
			var out, errb bytes.Buffer
			args := append(append([]string{}, c.args...), "-api", f.srv.URL)
			if got := run(args, &out, &errb); got != c.want {
				t.Fatalf("exit %d, want %d (stderr %q)", got, c.want, errb.String())
			}
		})
	}
	assertNoWrites(t, f)
	if len(f.reads) != 0 {
		t.Fatalf("a usage error still sent %q", f.reads)
	}
}

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}
	return false
}
