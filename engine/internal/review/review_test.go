package review

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/change"
	"github.com/antifailure/antifailure/engine/internal/model"
	"github.com/antifailure/antifailure/engine/internal/modelcall"
	"github.com/antifailure/antifailure/engine/internal/modelcall/modelcalltest"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/secrets"
)

// fakeClient stands in for the model: it returns a canned completion and records
// what it was asked. It is the whole reason the package is testable without a
// network, the same way a fake reader lets the collector be tested without an
// environment.
type fakeClient struct {
	t     testing.TB
	reply string
	err   error
	// The parts of a large change are asked about at the same time. gotUser is what all
	// of them were shown.
	mu        sync.Mutex
	called    bool
	gotSystem string
	gotUser   string
}

func (c *fakeClient) Complete(_ context.Context, prompt modelcall.Safe) (string, error) {
	system, user := modelcalltest.Read(c.t, prompt)
	c.mu.Lock()
	defer c.mu.Unlock()
	c.called, c.gotSystem = true, system
	c.gotUser += user
	return c.reply, c.err
}

// codeFile is one changed file with the added lines a review reads.
func codeFile(path string, lines ...change.AddedLine) change.File {
	return change.File{Path: path, Status: change.StatusModified, Added: len(lines), AddedLines: lines}
}

// fakeFileReader stands in for git show: it returns canned head side content per
// path, so the reviewer's whole file context is exercised without a checkout. A
// path with no content returns ok=false, the absence a deleted file produces,
// and a path listed in fail returns failErr so the read error fallback is
// testable too.
type fakeFileReader struct {
	content map[string]string
	failErr error
	fail    map[string]bool
}

func (r fakeFileReader) FullFile(_ context.Context, path string) (string, bool, error) {
	if r.fail[path] {
		return "", false, r.failErr
	}
	c, ok := r.content[path]
	return c, ok, nil
}

// reviewed is Review of a change that has no other files than the ones to review.
func reviewed(ctx context.Context, client Client, reader FileReader, known *redact.Redactor, files []change.File, level report.Level, caps Caps) (Result, error) {
	return Review(ctx, client, reader, known, files, files, level, caps)
}

// OldFile says of every file that it was empty before the change.
func (r fakeFileReader) OldFile(context.Context, string) (string, bool, error) { return "", true, nil }

func TestReview_MapsAModelReviewIntoFindings(t *testing.T) {
	t.Parallel()
	client := &fakeClient{t: t, reply: `[
		{"category":"correctness","severity":"high","file":"app/pay.go","line":42,
		 "title":"off by one on the last item","explanation":"the loop stops one short",
		 "suggested_fix":"use <= len"},
		{"category":"error_handling","severity":"medium","file":"app/pay.go","line":10,
		 "title":"error is dropped","explanation":"the returned err is ignored",
		 "suggested_fix":"return the error"}
	]`}

	res, err := reviewed(context.Background(), client, nil, nil,
		[]change.File{codeFile("app/pay.go",
			change.AddedLine{N: 10, Text: "v, _ := parse()"},
			change.AddedLine{N: 42, Text: "for i < len(xs)"})},
		report.LevelWarn, DefaultCaps)

	require.NoError(t, err)
	require.Len(t, res.Findings, 2)
	require.True(t, client.called, "the model was asked to review")
	require.Contains(t, client.gotUser, "app/pay.go", "the diff reached the model")

	first := res.Findings[0]
	require.Equal(t, "review.correctness", first.Rule)
	require.Equal(t, report.LevelWarn, first.Level, "the finding carries the level the caller passed, not one this package chose")
	require.Equal(t, "app/pay.go:42", first.Where)
	require.Equal(t, "off by one on the last item", first.Title)
	require.Equal(t, "the loop stops one short", first.Detail)
	require.Equal(t, "use <= len", first.Fix)
	require.Equal(t, 1, first.Count)
	require.Equal(t, "review.error_handling", res.Findings[1].Rule)
}

func TestReview_TheLevelIsWhateverTheCallerPassed(t *testing.T) {
	t.Parallel()
	client := &fakeClient{t: t, reply: `[{"category":"correctness","file":"a.go","line":1,"title":"x"}]`}

	res, err := reviewed(context.Background(), client, nil, nil,
		[]change.File{codeFile("a.go", change.AddedLine{N: 1, Text: "x"})},
		report.LevelFail, DefaultCaps)
	require.NoError(t, err)
	require.Len(t, res.Findings, 1)
	require.Equal(t, report.LevelFail, res.Findings[0].Level,
		"a project that raised the level to fail gets fail, so the level must come from the parameter")
}

func TestReview_EmptyReviewIsNoFindingAndNoError(t *testing.T) {
	t.Parallel()
	client := &fakeClient{t: t, reply: `[]`}
	res, err := reviewed(context.Background(), client, nil, nil,
		[]change.File{codeFile("a.go", change.AddedLine{N: 1, Text: "ok"})},
		report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Empty(t, res.Findings, "an empty array is the model looking and finding nothing")
	require.Empty(t, res.Notes, "an empty review is not a note; it is the common clean outcome")
	require.True(t, res.Answered, "the model was asked and its answer was read, so this is a clean bill")
	require.False(t, res.Incomplete)
}

func TestReview_AChangeWithNoAddedLinesMakesNoModelCall(t *testing.T) {
	t.Parallel()
	client := &fakeClient{t: t, reply: `[{"category":"correctness","file":"a.go","line":1,"title":"x"}]`}
	// A binary file and a file with no added lines: nothing for a line reviewer.
	res, err := reviewed(context.Background(), client, nil, nil,
		[]change.File{{Path: "logo.png", Binary: true}, {Path: "a.go"}},
		report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.False(t, client.called, "with nothing to review the model is never called, so nothing is spent")
	require.Empty(t, res.Findings)
	require.False(t, res.Answered, "a model that was never asked did not review anything")
	require.False(t, res.Incomplete, "nothing was attempted, so nothing failed")
}

func TestReview_AModelErrorIsReturnedNotSwallowed(t *testing.T) {
	t.Parallel()
	client := &fakeClient{t: t, err: context.DeadlineExceeded}
	res, err := reviewed(context.Background(), client, nil, nil,
		[]change.File{codeFile("a.go", change.AddedLine{N: 1, Text: "x"})},
		report.LevelWarn, DefaultCaps)
	require.Error(t, err, "a call that failed is an error the collector turns into a note, never a clean pass")
	require.Empty(t, res.Findings)
	require.True(t, res.Incomplete, "a failed call is a review that did not finish")
	require.False(t, res.Answered, "a failed call never answered")
}

func TestReview_AnUnreadableResponseIsANoteNotAFinding(t *testing.T) {
	t.Parallel()
	client := &fakeClient{t: t, reply: "I could not review this change, sorry."}
	res, err := reviewed(context.Background(), client, nil, nil,
		[]change.File{codeFile("a.go", change.AddedLine{N: 1, Text: "x"})},
		report.LevelWarn, DefaultCaps)
	require.NoError(t, err, "an unreadable answer is not an error; it is a note")
	require.Empty(t, res.Findings, "nothing readable came back, so no finding is invented")
	require.Len(t, res.Notes, 1)
	require.Contains(t, res.Notes[0], "not the expected JSON")
	require.True(t, res.Incomplete, "an unreadable answer is a review that did not finish")
	require.False(t, res.Answered, "an unreadable answer is not a clean bill")
}

func TestReview_OneMalformedEntryDoesNotBlankTheRest(t *testing.T) {
	t.Parallel()
	// One entry has no title and one has no file: both are dropped. The good one
	// stands. A single bad element must never zero out the collection.
	client := &fakeClient{t: t, reply: `[
		{"category":"correctness","file":"a.go","line":1,"title":""},
		{"category":"correctness","line":2,"title":"has no file"},
		{"category":"correctness","file":"a.go","line":3,"title":"a real defect"}
	]`}
	res, err := reviewed(context.Background(), client, nil, nil,
		[]change.File{codeFile("a.go", change.AddedLine{N: 3, Text: "x"})},
		report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Len(t, res.Findings, 1, "the two malformed entries are dropped and the good one survives")
	require.Equal(t, "a real defect", res.Findings[0].Title)
}

func TestReview_AnUnknownCategoryBecomesCorrectness(t *testing.T) {
	t.Parallel()
	client := &fakeClient{t: t, reply: `[{"category":"vibes","file":"a.go","line":1,"title":"weird"}]`}
	res, err := reviewed(context.Background(), client, nil, nil,
		[]change.File{codeFile("a.go", change.AddedLine{N: 1, Text: "x"})},
		report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Len(t, res.Findings, 1)
	require.Equal(t, "review.correctness", res.Findings[0].Rule,
		"an odd category is normalised to correctness, not dropped, because a real defect with a bad label is still a defect")
}

func TestReview_DuplicateFindingsAreCollapsed(t *testing.T) {
	t.Parallel()
	client := &fakeClient{t: t, reply: `[
		{"category":"correctness","file":"a.go","line":1,"title":"same"},
		{"category":"correctness","file":"a.go","line":1,"title":"Same"}
	]`}
	res, err := reviewed(context.Background(), client, nil, nil,
		[]change.File{codeFile("a.go", change.AddedLine{N: 1, Text: "x"})},
		report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Len(t, res.Findings, 1, "the same defect reported twice, differing only in case, is one finding")
}

func TestReview_ALinelessFindingKeepsTheFileInWhere(t *testing.T) {
	t.Parallel()
	client := &fakeClient{t: t, reply: `[{"category":"dead_code","file":"a.go","title":"unused func"}]`}
	res, err := reviewed(context.Background(), client, nil, nil,
		[]change.File{codeFile("a.go", change.AddedLine{N: 1, Text: "x"})},
		report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Len(t, res.Findings, 1)
	require.Equal(t, "a.go", res.Findings[0].Where, "a missing line drops from Where but keeps the file, rather than dropping the finding")
}

func TestParseEntries_FindsTheArrayInsideProseAndFences(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"bare":         `[{"file":"a","title":"t"}]`,
		"prose around": "Here is my review:\n[{\"file\":\"a\",\"title\":\"t\"}]\nThat is all.",
		"code fence":   "```json\n[{\"file\":\"a\",\"title\":\"t\"}]\n```",
	}
	for name, in := range cases {
		t.Run(name, func(t *testing.T) {
			entries, ok := parseEntries(in)
			require.True(t, ok, "the array is located despite the packaging")
			require.Len(t, entries, 1)
			require.Equal(t, "a", entries[0].File)
		})
	}
}

func TestParseEntries_AnEmptyArrayIsReadableAndEmpty(t *testing.T) {
	t.Parallel()
	entries, ok := parseEntries("[]")
	require.True(t, ok, "an empty array is a readable answer, not an unreadable one")
	require.Empty(t, entries)
}

func TestParseEntries_NoArrayIsUnreadable(t *testing.T) {
	t.Parallel()
	_, ok := parseEntries("I refuse to answer in JSON.")
	require.False(t, ok, "a response with no array at all is unreadable")
}

func TestFlexInt_ReadsANumberOrAQuotedNumberOrNeither(t *testing.T) {
	t.Parallel()
	var f struct {
		Line flexInt `json:"line"`
	}
	require.NoError(t, json.Unmarshal([]byte(`{"line":12}`), &f))
	require.Equal(t, flexInt(12), f.Line, "a bare number reads")

	require.NoError(t, json.Unmarshal([]byte(`{"line":"34"}`), &f))
	require.Equal(t, flexInt(34), f.Line, "a quoted number reads")

	require.NoError(t, json.Unmarshal([]byte(`{"line":"nope"}`), &f))
	require.Equal(t, flexInt(0), f.Line, "a non-numeric string is zero, not a decode failure that would drop the whole entry")
}

func TestBoundDiff_ReviewsTheHighestSignalFilesFirstAndNotesTheCap(t *testing.T) {
	t.Parallel()
	// Three files, a cap of one file. The file with the most added lines is the
	// one reviewed, and the cap is noted so a reader knows the rest were not.
	small := codeFile("small.go", change.AddedLine{N: 1, Text: "a"})
	big := codeFile("big.go",
		change.AddedLine{N: 1, Text: "a"}, change.AddedLine{N: 2, Text: "b"}, change.AddedLine{N: 3, Text: "c"})
	mid := codeFile("mid.go", change.AddedLine{N: 1, Text: "a"}, change.AddedLine{N: 2, Text: "b"})

	parts, notes := divide(context.Background(), nil, newHider(nil), []change.File{small, big, mid}, Caps{MaxFiles: 1})
	require.Len(t, parts, 1)
	require.Equal(t, []string{"big.go"}, parts[0].names, "the file with the most added lines is reviewed first")
	require.Len(t, notes, 1, "dropping files is noted, never silent")
	require.Contains(t, notes[0], "highest-signal")
	require.Contains(t, notes[0], "Not reviewed: mid.go, small.go")
}

func TestBoundDiff_TheLineBudgetIsRespected(t *testing.T) {
	t.Parallel()
	big := codeFile("big.go",
		change.AddedLine{N: 1, Text: "a"}, change.AddedLine{N: 2, Text: "b"}, change.AddedLine{N: 3, Text: "c"})
	small := codeFile("small.go", change.AddedLine{N: 1, Text: "a"})
	// A two-line budget: big.go (three lines) overflows and is skipped, small.go
	// fits. The whole-file rule means big is dropped rather than cut mid-file.
	parts, notes := divide(context.Background(), nil, newHider(nil), []change.File{big, small}, Caps{MaxLines: 2})
	require.Len(t, parts, 1)
	require.Equal(t, []string{"small.go"}, parts[0].names, "the file that fits the line budget is reviewed, the one that overflows is dropped whole")
	require.NotEmpty(t, notes)
}

// TestProviderClient_ReviewsThroughTheRealClient is the end to end proof: the
// real ProviderClient, built exactly as the collector builds it, posts a review
// to an httptest server speaking the provider's own shape and the parser turns
// the answer into a finding. It exercises the actual guarded HTTP path, the
// request body, the response extraction and the mapping, with no fake anywhere
// but the provider itself.
func TestProviderClient_ReviewsThroughTheRealClient(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/messages", r.URL.Path)
		require.Equal(t, "sk-ant-secret", r.Header.Get("x-api-key"), "the key is on the request")
		body, _ := json.Marshal(map[string]any{
			"content": []map[string]string{
				{"type": "text", "text": `[{"category":"correctness","file":"a.go","line":5,"title":"real defect","explanation":"why","suggested_fix":"fix"}]`},
			},
		})
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	p, _ := model.Lookup("anthropic")
	cfg := model.Config{Provider: p, Key: secrets.New("sk-ant-secret"), Model: "claude", BaseURL: srv.URL}
	client := NewProviderClient(cfg)

	res, err := reviewed(context.Background(), client, nil, nil,
		[]change.File{codeFile("a.go", change.AddedLine{N: 5, Text: "buggy"})},
		report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Len(t, res.Findings, 1)
	require.Equal(t, "review.correctness", res.Findings[0].Rule)
	require.Equal(t, "a.go:5", res.Findings[0].Where)
}

func TestProviderClient_ReadsTheOpenAIShape(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/chat/completions", r.URL.Path)
		require.Equal(t, "Bearer sk-openai", r.Header.Get("authorization"))
		body, _ := json.Marshal(map[string]any{
			"choices": []map[string]any{
				{"message": map[string]string{"content": `[{"category":"edge_case","file":"b.go","line":2,"title":"boundary"}]`}},
			},
		})
		w.Header().Set("content-type", "application/json")
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)

	p, _ := model.Lookup("openai")
	cfg := model.Config{Provider: p, Key: secrets.New("sk-openai"), Model: "gpt", BaseURL: srv.URL}
	res, err := reviewed(context.Background(), NewProviderClient(cfg), nil, nil,
		[]change.File{codeFile("b.go", change.AddedLine{N: 2, Text: "x"})},
		report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Len(t, res.Findings, 1)
	require.Equal(t, "review.edge_case", res.Findings[0].Rule)
}

func TestProviderClient_ANon2xxIsAnErrorAndNeverEchoesTheKey(t *testing.T) {
	t.Parallel()
	const key = "sk-ant-supersecret-value"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		// A careless gateway echoing the key it was handed straight back.
		_ = json.NewEncoder(w).Encode(map[string]any{
			"error": map[string]string{"message": "rejected " + r.Header.Get("x-api-key")},
		})
	}))
	t.Cleanup(srv.Close)

	p, _ := model.Lookup("anthropic")
	cfg := model.Config{Provider: p, Key: secrets.New(key), Model: "m", BaseURL: srv.URL}
	_, err := NewProviderClient(cfg).Complete(context.Background(), modelcall.Compose("sys", "user", nil))
	require.Error(t, err)
	require.NotContains(t, err.Error(), key, "the key must never reach an error a person reads")
	require.Contains(t, err.Error(), "401")
	var status *StatusError
	require.ErrorAs(t, err, &status, "a non-2xx is typed, so a caller can name the status without the provider's text")
	require.Equal(t, http.StatusUnauthorized, status.Status)
}

func TestProviderClient_A200ThatIsNotACompletionIsUnreadable(t *testing.T) {
	t.Parallel()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("content-type", "text/html")
		_, _ = w.Write([]byte("<html>a proxy notice, not a completion</html>"))
	}))
	t.Cleanup(srv.Close)

	p, _ := model.Lookup("anthropic")
	cfg := model.Config{Provider: p, Key: secrets.New("sk"), Model: "m", BaseURL: srv.URL}
	_, err := NewProviderClient(cfg).Complete(context.Background(), modelcall.Compose("sys", "user", nil))
	require.Error(t, err, "a 200 that is not the completion shape is unreadable, not a working call")
	require.Contains(t, strings.ToLower(err.Error()), "completion shape")
}

// TestReview_SendsWholeFileContextWithAddedLinesMarked is the core proof of the
// context feature: the model now receives the whole new file with the added
// lines marked, not the added lines alone, so it can catch a defect on an added
// line whose cause is on an unchanged line above. The planted bug is a nil
// dereference: line 5 (added) calls a method on x, and the only evidence x is
// nil is line 4 (unchanged context). The test asserts the unchanged line reached
// the model and the finding mapped back to the added line.
func TestReview_SendsWholeFileContextWithAddedLinesMarked(t *testing.T) {
	t.Parallel()
	content := "package p\n\nfunc f() {\n\tvar x *T\n\tx.Do()\n}\n"
	reader := fakeFileReader{content: map[string]string{"p.go": content}}
	client := &fakeClient{t: t, reply: `[{"category":"error_handling","file":"p.go","line":5,` +
		`"title":"nil dereference","explanation":"x is nil from the line above","suggested_fix":"assign x"}]`}

	res, err := reviewed(context.Background(), client, reader, nil,
		[]change.File{codeFile("p.go", change.AddedLine{N: 5, Text: "\tx.Do()"})},
		report.LevelWarn, DefaultCaps)
	require.NoError(t, err)

	require.Contains(t, client.gotUser, "var x *T",
		"the unchanged line that makes the bug detectable reached the model as context")
	require.Contains(t, client.gotUser, "+ 5:", "the added line is marked as added")
	require.Contains(t, client.gotUser, "  4:", "the unchanged line is shown as context, not marked added")

	require.Len(t, res.Findings, 1)
	require.Equal(t, "p.go:5", res.Findings[0].Where, "the finding maps to the added line")
	require.Equal(t, "review.error_handling", res.Findings[0].Rule)
}

// TestReview_TooLargeFileFallsBackToWindowedContextAtTheBoundary proves the per
// file byte cap: a file within the cap is shown whole, and the same file one
// byte over the cap falls back to its added lines with a window of surrounding
// context and a note. The two runs bracket the exact boundary.
func TestReview_TooLargeFileFallsBackToWindowedContextAtTheBoundary(t *testing.T) {
	t.Parallel()
	var sb strings.Builder
	for i := 1; i <= 100; i++ {
		fmt.Fprintf(&sb, "line %d\n", i)
	}
	content := sb.String()
	reader := fakeFileReader{content: map[string]string{"big.go": content}}
	file := []change.File{codeFile("big.go", change.AddedLine{N: 50, Text: "line 50"})}

	// At the cap the file fits and is shown whole: a far away line is present and
	// no windowing note fires.
	whole := &fakeClient{t: t, reply: "[]"}
	_, err := reviewed(context.Background(), whole, reader, nil, file, report.LevelWarn,
		Caps{MaxFiles: 40, MaxLines: 1500, MaxFileBytes: len(content), ContextWindow: 2})
	require.NoError(t, err)
	require.Contains(t, whole.gotUser, "  1: line 1", "at the cap the whole file is shown")

	// One byte under the content size the file is over the cap and falls back to a
	// window around the added line: the far line is gone, a gap marker appears,
	// and the note names the fallback.
	windowed := &fakeClient{t: t, reply: "[]"}
	res, err := reviewed(context.Background(), windowed, reader, nil, file, report.LevelWarn,
		Caps{MaxFiles: 40, MaxLines: 1500, MaxFileBytes: len(content) - 1, ContextWindow: 2})
	require.NoError(t, err)
	require.Contains(t, windowed.gotUser, "+ 50: line 50", "the added line is shown, marked")
	require.Contains(t, windowed.gotUser, "  48: line 48", "a line inside the window is shown as context")
	require.NotContains(t, windowed.gotUser, "line 1\n", "a line outside the window is not shown")
	require.Contains(t, windowed.gotUser, "...", "a gap marker stands where lines were left out")
	require.Len(t, res.Notes, 1)
	require.Equal(t, readAround(2, "big.go"), res.Notes[0])
}

// TestReview_TheTotalBudgetReviewsHighestSignalAndNotesTheRest proves the total
// context budget: two files whose combined context exceeds the budget, the
// highest signal one (more added lines) is sent and the other is not, with a
// note. A finding the model returns on the unsent file is dropped, because a file
// the model never saw cannot be the source of a trustworthy finding.
func TestReview_TheTotalBudgetReviewsHighestSignalAndNotesTheRest(t *testing.T) {
	t.Parallel()
	big := codeFile("big.go",
		change.AddedLine{N: 1, Text: "a"}, change.AddedLine{N: 2, Text: "b"})
	small := codeFile("small.go", change.AddedLine{N: 1, Text: "c"})
	reader := fakeFileReader{content: map[string]string{
		"big.go":   "a\nb\n",
		"small.go": "c\n",
	}}
	// The rendered big.go fits, adding small.go would exceed the budget.
	// The unsent file's finding is lineless on purpose: only the not-sent guard
	// can drop it, so this test isolates that guard from the context-line rule.
	client := &fakeClient{t: t, reply: `[
		{"category":"correctness","file":"big.go","line":1,"title":"real defect on the sent file"},
		{"category":"correctness","file":"small.go","title":"defect on the unsent file"}
	]`}

	res, err := reviewed(context.Background(), client, reader, nil,
		[]change.File{small, big}, report.LevelWarn,
		Caps{MaxFiles: 40, MaxLines: 1500, MaxFileBytes: 24000, MaxContextBytes: 30})
	require.NoError(t, err)

	require.Contains(t, client.gotUser, "big.go", "the highest-signal file is sent")
	require.NotContains(t, client.gotUser, "small.go", "the file over budget is not sent")
	require.Len(t, res.Findings, 1, "the finding on the unsent file is dropped")
	require.Equal(t, "big.go:1", res.Findings[0].Where)
	require.NotEmpty(t, res.Notes)
	require.Contains(t, res.Notes[0], "highest-signal files and did not send the remaining")
}

// TestReview_AFindingOnAContextLineIsDropped is the guarantee that widening the
// model's view never widens what it may report: with the whole file visible, a
// finding the model anchors to an unchanged context line is dropped, while a
// finding on an added line in the same answer survives.
func TestReview_AFindingOnAContextLineIsDropped(t *testing.T) {
	t.Parallel()
	content := "one\ntwo\nthree\nfour\nfive\n"
	reader := fakeFileReader{content: map[string]string{"a.go": content}}
	client := &fakeClient{t: t, reply: `[
		{"category":"correctness","file":"a.go","line":2,"title":"a pre-existing bug on a context line"},
		{"category":"correctness","file":"a.go","line":5,"title":"a real defect on an added line"}
	]`}

	res, err := reviewed(context.Background(), client, reader, nil,
		[]change.File{codeFile("a.go", change.AddedLine{N: 5, Text: "five"})},
		report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Len(t, res.Findings, 1, "the context-line finding is dropped, the added-line one stands")
	require.Equal(t, "a.go:5", res.Findings[0].Where)
	require.Equal(t, "a real defect on an added line", res.Findings[0].Title)
}

// Every finding the model returned can be dropped, and that answer must not
// read like a model that found nothing. The result says how many were left
// out and why, in counts, never in the dropped entries' own words.
func TestReview_FindingsThatWereAllDroppedAreNotedNotSilent(t *testing.T) {
	t.Parallel()
	content := "one\ntwo\nthree\nfour\nfive\n"
	reader := fakeFileReader{content: map[string]string{"a.go": content}}
	client := &fakeClient{t: t, reply: `[
		{"category":"correctness","file":"a.go","line":2,"title":"secret-looking words on a context line"},
		{"category":"correctness","file":"a.go","line":3,"title":"another on a context line"},
		{"category":"correctness","file":"never-sent.go","line":1,"title":"a file it was not shown"},
		{"category":"correctness","file":"","title":"no file at all"}
	]`}

	res, err := reviewed(context.Background(), client, reader, nil,
		[]change.File{codeFile("a.go", change.AddedLine{N: 5, Text: "five"})},
		report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Empty(t, res.Findings)
	require.True(t, res.Answered)
	require.Contains(t, res.Notes,
		"the code reviewer's model returned findings that were left out: 1 named no file or title; "+
			"1 named a file it was not shown; 2 sat on a line the change did not add")
	for _, n := range res.Notes {
		require.NotContains(t, n, "secret-looking", "a dropped entry's words reached a note")
	}

	clean := &fakeClient{t: t, reply: `[]`}
	res, err = reviewed(context.Background(), clean, reader, nil,
		[]change.File{codeFile("a.go", change.AddedLine{N: 5, Text: "five"})},
		report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	for _, n := range res.Notes {
		require.NotContains(t, n, "left out", "an empty answer has nothing left out")
	}
}

// TestReview_ContentThatCannotBeReadFallsBackToAddedLinesWithANote proves a file
// whose context the reader cannot produce is reviewed on its added lines rather
// than dropped, and the narrower review is noted, never silent.
func TestReview_ContentThatCannotBeReadFallsBackToAddedLinesWithANote(t *testing.T) {
	t.Parallel()
	reader := fakeFileReader{content: map[string]string{}} // no content for any path
	client := &fakeClient{t: t, reply: `[{"category":"correctness","file":"a.go","line":3,"title":"still found"}]`}

	res, err := reviewed(context.Background(), client, reader, nil,
		[]change.File{codeFile("a.go", change.AddedLine{N: 3, Text: "buggy"})},
		report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Contains(t, client.gotUser, "+ 3: buggy", "with no context the added line is still shown, marked")
	require.Len(t, res.Findings, 1, "the review still runs on the added lines")
	require.Equal(t, "a.go:3", res.Findings[0].Where)
	require.Len(t, res.Notes, 1)
	require.Contains(t, res.Notes[0], "could not read the full contents of a.go")
}

// TestReview_AReadErrorFallsBackToAddedLinesWithANamedNote proves the read error
// path: when the reader errors on a file's content, the reviewer reviews its
// added lines and says so in the note, so a broken reader narrows the
// review rather than blanking it.
func TestReview_AReadErrorFallsBackToAddedLinesWithANamedNote(t *testing.T) {
	t.Parallel()
	reader := fakeFileReader{
		fail:    map[string]bool{"a.go": true},
		failErr: errors.New("git object missing"),
	}
	client := &fakeClient{t: t, reply: `[{"category":"correctness","file":"a.go","line":2,"title":"found"}]`}

	res, err := reviewed(context.Background(), client, reader, nil,
		[]change.File{codeFile("a.go", change.AddedLine{N: 2, Text: "boom"})},
		report.LevelWarn, DefaultCaps)
	require.NoError(t, err)
	require.Contains(t, client.gotUser, "+ 2: boom", "the added line is reviewed despite the read error")
	require.Len(t, res.Findings, 1)
	require.Len(t, res.Notes, 1)
	require.Contains(t, res.Notes[0], "because reading it failed", "the note says that it was an error")
	require.NotContains(t, res.Notes[0], "git object missing", "what the error says can have a secret in it")
}

// Source from a folder of tests or documents is read as well, and must not take
// the room of the application's own.
func TestBoundDiff_ApplicationCodeComesFirst(t *testing.T) {
	app := codeFile("app/pay.go", change.AddedLine{N: 1, Text: "x"})
	helper := codeFile("app/test/data.go", change.AddedLine{N: 1, Text: "x"}, change.AddedLine{N: 2, Text: "y"})
	helper.Aside = true
	parts, notes := divide(context.Background(), nil, newHider(nil), []change.File{helper, app}, Caps{MaxLines: 2})
	require.Len(t, parts, 1)
	require.Equal(t, []string{"app/pay.go"}, parts[0].names)
	require.NotEmpty(t, notes, "and what found no room is still said")
}

// A large set of test helpers is ordinary, and the application's own code was
// read all the same. With one file of its own among them it was not.
func TestReview_WhatFoundNoRoomIsHeldOnlyWhenItIsTheApplicationsOwn(t *testing.T) {
	t.Parallel()
	line := change.AddedLine{N: 1, Text: "x"}
	app, second := codeFile("app/pay.go", line), codeFile("app/tax.go", line)
	helper, other := codeFile("test/data.go", line), codeFile("docs/run.go", line)
	helper.Aside, other.Aside, helper.MayWait, other.MayWait = true, true, true, true
	// The build, the pipeline and a script without an ending are aside as well.
	build := codeFile("next.config.js", line)
	build.Aside = true
	const named, held = "not read by the code review, because the change is large and source in a folder of tests or documents comes last: ", "is not a clean bill"
	content := fakeFileReader{content: map[string]string{"app/pay.go": "x", "app/tax.go": "x", "test/data.go": "x", "docs/run.go": "x", "next.config.js": "x"}}
	for name, tc := range map[string]struct {
		caps  Caps
		files []change.File
		want  string
	}{
		"too many files":              {Caps{MaxFiles: 1}, []change.File{helper, other, app}, named + "docs/run.go, test/data.go"},
		"too many lines":              {Caps{MaxLines: 1}, []change.File{helper, other, app}, named + "docs/run.go, test/data.go"},
		"too many bytes":              {Caps{MaxBytes: 1}, []change.File{helper, other, app}, named + "docs/run.go, test/data.go"},
		"too much around them":        {Caps{MaxContextBytes: 1}, []change.File{helper, other, app}, named + "docs/run.go, test/data.go"},
		"one of its own, by files":    {Caps{MaxFiles: 1}, []change.File{helper, second, app}, held},
		"one of its own, by lines":    {Caps{MaxLines: 1}, []change.File{helper, second, app}, held},
		"one of the build":            {Caps{MaxFiles: 1}, []change.File{helper, build, app}, held},
		"one of its own, by contents": {Caps{MaxContextBytes: 1}, []change.File{helper, second, app}, held},
	} {
		t.Run(name, func(t *testing.T) {
			res, err := reviewed(context.Background(), &fakeClient{t: t, reply: "[]"}, content, nil, tc.files, report.LevelWarn, tc.caps)
			require.NoError(t, err)
			require.Len(t, res.Notes, 1)
			require.Contains(t, res.Notes[0], tc.want)
			require.Equal(t, tc.want != held, strings.HasPrefix(res.Notes[0], named))
		})
	}
}

func readAround(window int, files string) string {
	return fmt.Sprintf("read by the code review with the %d lines around each added line, because the file is large: %s", window, files)
}

const notAllShown = "the code reviewer was not shown every line that the change adds to "

// numbered is a file of n lines, each saying which one it is.
func numbered(n int) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func addedAt(numbers ...int) []change.AddedLine {
	var out []change.AddedLine
	for _, n := range numbers {
		out = append(out, change.AddedLine{N: n, Text: fmt.Sprintf("line %d", n)})
	}
	return out
}

func upTo(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i + 1
	}
	return out
}

// A large file is shown around its added lines. That holds nothing back when the
// model got every one of them, and it does when it did not.
func TestReview_ALargeFileIsReadWhenEveryAddedLineWasShown(t *testing.T) {
	t.Parallel()
	small := Caps{MaxFileBytes: 100, ContextWindow: 2}
	with := func(edit func(*Caps)) Caps { c := small; edit(&c); return c }
	cut := codeFile("big.go", addedAt(50)...)
	cut.LinesTruncated = true
	short := codeFile("short.go", change.AddedLine{N: 1, Text: "x"})
	for name, tc := range map[string]struct {
		files   []change.File
		content string
		caps    Caps
		want    string
	}{
		"one line":                {[]change.File{codeFile("big.go", addedAt(50)...)}, numbered(100), small, readAround(2, "big.go")},
		"two hunks":               {[]change.File{codeFile("big.go", addedAt(3, 98)...)}, numbered(100), small, readAround(2, "big.go")},
		"the ends of the file":    {[]change.File{codeFile("big.go", addedAt(1, 100)...)}, numbered(100), small, readAround(2, "big.go")},
		"a new file":              {[]change.File{codeFile("big.go", addedAt(upTo(100)...)...)}, numbered(100), small, readAround(2, "big.go")},
		"lines that Windows ends": {[]change.File{codeFile("big.go", addedAt(50)...)}, strings.ReplaceAll(numbered(100), "\n", "\r\n"), small, readAround(2, "big.go")},
		"two files in one line":   {[]change.File{codeFile("a.go", addedAt(50)...), codeFile("big.go", addedAt(50)...)}, numbered(100), small, readAround(2, "a.go, big.go")},

		"the second hunk falls away": {[]change.File{codeFile("big.go", addedAt(3, 98)...)}, numbered(60), small, notAllShown + "big.go"},
		"the text is another one":    {[]change.File{codeFile("big.go", change.AddedLine{N: 50, Text: "x"})}, numbered(100), small, notAllShown + "big.go"},
		"the list of lines was cut":  {[]change.File{cut}, numbered(100), small, notAllShown + "big.go"},
		"a small file too":           {[]change.File{codeFile("big.go", addedAt(3, 9)...)}, numbered(5), small, notAllShown + "big.go"},
		"too many lines":             {[]change.File{short, codeFile("big.go", addedAt(1, 2, 3)...)}, "x\n", with(func(c *Caps) { c.MaxLines = 2 }), "is not a clean bill. Not reviewed: big.go"},
		"one line too long":          {[]change.File{short, codeFile("big.go", change.AddedLine{N: 1, Text: strings.Repeat("x", 90)})}, "x\n", with(func(c *Caps) { c.MaxBytes = 80 }), "is not a clean bill. Not reviewed: big.go"},
		"too many files":             {[]change.File{short, codeFile("big.go", addedAt(1)...), codeFile("a.go", addedAt(1, 2)...)}, "line 1\nline 2\n", with(func(c *Caps) { c.MaxFiles = 1 }), "is not a clean bill. Not reviewed: big.go, short.go"},
		"no room around them":        {[]change.File{codeFile("a.go", addedAt(1, 2)...), codeFile("big.go", addedAt(50)...), codeFile("c.go", addedAt(1)...)}, numbered(100), with(func(c *Caps) { c.MaxContextBytes = 60 }), "is not a clean bill. Not sent: big.go, c.go"},
	} {
		t.Run(name, func(t *testing.T) {
			content := map[string]string{}
			for _, f := range tc.files {
				content[f.Path] = tc.content
			}
			res, err := reviewed(context.Background(), &fakeClient{t: t, reply: "[]"}, fakeFileReader{content: content}, nil, tc.files, report.LevelWarn, tc.caps)
			require.NoError(t, err)
			require.Contains(t, strings.Join(res.Notes, "\n"), tc.want)
			if strings.HasPrefix(tc.want, "read by") {
				require.Equal(t, []string{tc.want}, res.Notes)
			} else {
				require.NotContains(t, strings.Join(res.Notes, "\n"), "read by the code review with the 2 lines around each added line, because the file is large: big.go")
			}
		})
	}
}

// The line holds nothing back, so it names each file that nobody has read. With
// more than it can name it holds the change.
func TestReview_TheLineOfWhatIsLeftOutNamesEachFile(t *testing.T) {
	t.Parallel()
	const why = "not read by the code review, because the change is large and source in a folder of tests or documents comes last: "
	files := []change.File{codeFile("app/pay.go", change.AddedLine{N: 1, Text: "x"})}
	var names []string
	for i := range change.MaxNames + 1 {
		f := codeFile(fmt.Sprintf("test/data%03d.go", i), change.AddedLine{N: 1, Text: "x"})
		f.Aside, f.MayWait = true, true
		files, names = append(files, f), append(names, f.Path)
	}
	noteOf := func(files []change.File) string {
		res, err := reviewed(context.Background(), &fakeClient{t: t, reply: "[]"}, nil, nil, files, report.LevelWarn, Caps{MaxFiles: 1})
		require.NoError(t, err)
		require.Len(t, res.Notes, 1)
		return res.Notes[0]
	}
	all := noteOf(files[:change.MaxNames+1])
	require.Equal(t, why+strings.Join(names[:200], ", "), all)
	require.False(t, report.HoldsBack(all))
	require.Contains(t, report.Run{Notes: []string{all}}.Markdown(), strings.Join(names[:200], ", "), "and the report cuts none off")
	more := noteOf(files)
	require.Contains(t, more, why+strings.Join(names[:200], ", ")+", and 1 more")
	require.True(t, report.HoldsBack(more))

	// What is held is said within the same bounds.
	files[1].MayWait = false
	own := noteOf(files)
	require.Contains(t, own, "is not a clean bill. Not reviewed: "+names[0])
	require.Contains(t, own, ", and 1 more")
}

// Where the window falls short the added line alone does not make it read.
func TestShowsEveryAddedLine_CountsTheLinesAroundIt(t *testing.T) {
	t.Parallel()
	f := codeFile("big.go", addedAt(3)...)
	require.True(t, showsEveryAddedLine("  2: line 2\n+ 3: line 3\n  4: line 4\n", f, 9, 1))
	require.True(t, showsEveryAddedLine("  2: line 2\n+ 3: line 3\n", f, 3, 1))
	require.False(t, showsEveryAddedLine("  2: line 2\n+ 3: line 3\n", f, 9, 1))
	require.False(t, showsEveryAddedLine("+ 3: line 3\n  4: line 4\n", f, 9, 1))
	require.False(t, showsEveryAddedLine("  2: line 2\n  3: line 3\n  4: line 4\n", f, 9, 1), "a line that is not marked as added")
	require.False(t, showsEveryAddedLine("  2: line 2\n+ 3: line 3\n- 4: line 4\n", f, 9, 1), "the text of a removed line is no number")
}

// Nothing says that a file was read when the model gave no answer, or was not
// asked because the change only removes lines.
func TestReview_ALargeFileIsNotCalledReadWithoutAnAnswer(t *testing.T) {
	t.Parallel()
	reader := fakeFileReader{content: map[string]string{"big.go": numbered(100)}}
	caps := Caps{MaxFileBytes: 100, ContextWindow: 2}
	for name, client := range map[string]*fakeClient{
		"it failed": {t: t, err: errors.New("no route")}, "it answered something else": {t: t, reply: "I will not"},
	} {
		res, _ := reviewed(context.Background(), client, reader, nil, []change.File{codeFile("big.go", addedAt(50)...)}, report.LevelWarn, caps)
		require.True(t, client.called, name)
		require.NotContains(t, strings.Join(res.Notes, "\n"), "read by the code review", name)
	}
	client := &fakeClient{t: t, reply: "[]"}
	res, err := reviewed(context.Background(), client, reader, nil, []change.File{{Path: "big.go", Status: change.StatusModified, Removed: 3}}, report.LevelWarn, caps)
	require.NoError(t, err)
	require.False(t, client.called)
	require.Empty(t, res.Notes)
}
