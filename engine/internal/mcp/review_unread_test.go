package mcp

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/review"
	"github.com/antifailure/antifailure/engine/pkg/schema"
)

// A coding agent asks for the review itself, so it has to hear of the files that
// the reviewer never saw, the way the report of af ci names them.
func TestReviewChange_NamesWhatNobodyReadAndIsNoCleanBillThen(t *testing.T) {
	const bug = `[{\"category\":\"correctness\",\"file\":\"pay.go\",\"line\":1,\"title\":\"off by one\",\"explanation\":\"x\",\"suggested_fix\":\"y\"}]`
	const unread, test = "What this change does in run.sh was not read by any check: it holds bytes that are not text",
		"not read by the code review, because the name says test: pay_test.go"
	code := map[string]string{"pay.go": "package pay\n", "pay_test.go": "package pay\n"}
	with := func(more map[string]string) map[string]string {
		for name, body := range code {
			more[name] = body
		}
		return more
	}
	// The review has no room for the last three, and a secret would begin in the
	// name of the first and end in that of the last.
	crowded := map[string]string{"test/-----BEGIN PRIVATE KEY-----.go": "x\n", "test/-----BZbetween.go": "x\n", "test/-----END PRIVATE KEY-----.go": "x\n"}
	for i := range review.DefaultCaps.MaxFiles * review.DefaultCaps.MaxParts {
		crowded[fmt.Sprintf("app/%03d.go", i)] = "x\n"
	}
	for name, tc := range map[string]struct {
		files    map[string]string
		noKey    bool
		answer   string
		reviewed bool
		summary  string
		findings int
		notes    []string
		// said is a part of a note.
		said string
	}{
		"a test is named and holds nothing": {files: code, answer: "[]", reviewed: true, summary: cleanSummary, notes: []string{test}},
		"a file nobody could read":          {files: with(map[string]string{"run.sh": "x\x00\n"}), answer: "[]", summary: "not a clean bill", notes: []string{unread, test}},
		"with a finding in the rest":        {files: with(map[string]string{"run.sh": "x\x00\n"}), answer: bug, summary: "not a clean bill", findings: 1, notes: []string{unread, test}},
		"without a key":                     {files: with(map[string]string{"run.sh": "x\x00\n"}), noKey: true, summary: "skipped", notes: []string{unread, test}},
		"the reviewer had no room": {files: with(map[string]string{"large.go": strings.Repeat("// a long remark that fills the file\n", 90<<10/37)}),
			answer: "[]", summary: "not a clean bill", notes: []string{test}},
		"nothing to review and one unread": {files: map[string]string{"infra": "a repository"}, answer: "[]", summary: "not read by any check", said: "What this change does in infra was not read"},
		"a name cannot take another away":  {files: crowded, answer: "[]", reviewed: true, summary: cleanSummary, said: "test/-----BZbetween.go"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"` + tc.answer + `"}]}`))
			}))
			t.Cleanup(srv.Close)
			root := t.TempDir()
			git := func(args ...string) string {
				out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
				require.NoError(t, err, string(out))
				return strings.TrimSpace(string(out))
			}
			git("init", "-q", "-b", "main")
			require.NoError(t, os.WriteFile(filepath.Join(root, "notes.md"), []byte("one\n"), 0o600))
			git("add", "-A")
			git("commit", "-q", "-m", "one")
			git("checkout", "-q", "-b", "change")
			for file, body := range tc.files {
				if body == "a repository" {
					git("update-index", "--add", "--cacheinfo", "160000,"+git("rev-parse", "HEAD")+","+file)
					continue
				}
				require.NoError(t, os.MkdirAll(filepath.Dir(filepath.Join(root, file)), 0o750))
				require.NoError(t, os.WriteFile(filepath.Join(root, file), []byte(body), 0o600))
				git("add", file)
			}
			git("commit", "-q", "-m", "two")

			vars := map[string]string{"ANTHROPIC_API_KEY": "test-key", "ANTHROPIC_BASE_URL": srv.URL}
			if tc.noKey {
				// Present and empty, so that no key of this machine is asked for.
				vars = map[string]string{"ANTHROPIC_API_KEY": " ", "OPENAI_API_KEY": " "}
			}
			f := &orchestratorFactory{
				project: &Project{ID: "repo", Root: root, Manifest: &schema.Manifest{Name: "app"}, Gate: report.Configure(nil)},
				cfg:     Config{Getenv: func(k string) string { return vars[k] }, Log: io.Discard, Clock: clock.New(), RefuseFork: noFork},
			}
			doc, fault := callReview(t, f.reviewChange, map[string]any{"project_id": "repo"})
			require.Nil(t, fault)
			require.Equal(t, tc.reviewed, doc["reviewed"], "%v", doc)
			require.Contains(t, doc["summary"], tc.summary)
			require.Equal(t, tc.reviewed, strings.Contains(doc["summary"].(string), cleanSummary))
			require.Len(t, doc["findings"], tc.findings)
			require.Subset(t, doc["notes"], tc.notes)
			require.Contains(t, strings.Join(doc["notes"].([]string), " "), tc.said)
		})
	}
}

// The line that names each file must arrive with each name on it.
func TestReviewChange_ALineOfTwoHundredNamesIsWhole(t *testing.T) {
	line := "not read by the code review, because the name says test: " + strings.Repeat("a/long/folder/of/tests/x_test.go, ", 200) + "last_test.go"
	fake := &fakeReviewRunner{meta: reviewMeta{Unread: []string{line}}}
	doc, fault := callReview(t, fake.run, map[string]any{"project_id": "repo"})
	require.Nil(t, fault)
	require.Equal(t, []string{line}, doc["notes"])
}

// A part of a large change that gets no answer leaves the findings of the others,
// and the review is no clean bill.
func TestReviewChange_APartThatFailsIsNamedAndTheFindingsStay(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		asked, _ := io.ReadAll(r.Body)
		if !strings.Contains(string(asked), "app/000.go") {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"words of the provider"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"[{\"file\":\"app/000.go\",\"line\":1,\"title\":\"off by one\"}]"}]}`))
	}))
	t.Cleanup(srv.Close)
	root := t.TempDir()
	git := func(args ...string) {
		out, err := exec.Command("git", append([]string{"-C", root, "-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "commit.gpgsign=false"}, args...)...).CombinedOutput()
		require.NoError(t, err, string(out))
	}
	git("init", "-q", "-b", "main")
	git("commit", "-q", "--allow-empty", "-m", "one")
	git("checkout", "-q", "-b", "change")
	require.NoError(t, os.MkdirAll(filepath.Join(root, "app"), 0o750))
	for i := range review.DefaultCaps.MaxFiles + 1 {
		require.NoError(t, os.WriteFile(filepath.Join(root, "app", fmt.Sprintf("%03d.go", i)), []byte("x\n"), 0o600))
	}
	git("add", "-A")
	git("commit", "-q", "-m", "two")
	log := &strings.Builder{}
	vars := map[string]string{"ANTHROPIC_API_KEY": "test-key", "ANTHROPIC_BASE_URL": srv.URL}
	f := &orchestratorFactory{
		project: &Project{ID: "repo", Root: root, Manifest: &schema.Manifest{Name: "app"}, Gate: report.Configure(nil)},
		cfg:     Config{Getenv: func(k string) string { return vars[k] }, Log: log, Clock: clock.New(), RefuseFork: noFork},
	}
	doc, fault := callReview(t, f.reviewChange, map[string]any{"project_id": "repo"})
	require.Nil(t, fault)
	require.Equal(t, false, doc["reviewed"], "%v", doc)
	require.Contains(t, doc["summary"], "not a clean bill")
	require.Len(t, doc["findings"], 1)
	said := strings.Join(doc["notes"].([]string), "\n")
	require.Contains(t, said, "because the model call failed with HTTP 429")
	require.Contains(t, said, "Not reviewed: app/040.go")
	require.NotContains(t, said, "words of the provider")
	require.Contains(t, log.String(), "words of the provider")
}
