package controlplane_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/controlplane"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/report"
)

func askFor(t *testing.T, status int, answer string, run map[string]any) (*report.Comparison, map[string]any, error) {
	t.Helper()
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, "/v1/checks/compare", r.URL.Path)
		require.Equal(t, "Bearer aft_0123456789abcdef", r.Header.Get("authorization"))
		body, _ := io.ReadAll(r.Body)
		require.NoError(t, json.Unmarshal(body, &got))
		w.WriteHeader(status)
		_, _ = io.WriteString(w, answer)
	}))
	defer srv.Close()
	red := redact.New()
	require.True(t, red.Register("hunter2-hunter2"))
	c, err := controlplane.New(controlplane.Options{BaseURL: srv.URL, Token: "aft_0123456789abcdef", Redactor: red})
	require.NoError(t, err)
	out, err := c.CompareChecks(context.Background(), run)
	return out, got, err
}

func TestCompareChecks_ReadsTheAnswerAndSendsNoSecret(t *testing.T) {
	out, sent, err := askFor(t, 200, `{"base":{"branch":"main","source":"merged","commit":"c1","pull_request":7,"finished_at":"2026-12-01T00:00:00Z"},
		"branch":"main","relations":{"workflow|pay":"new"},"fixed":[{"key":"k","kind":"workflow","name":"join","place":"","title":""}]}`,
		map[string]any{"checks": []any{map[string]any{"title": "said hunter2-hunter2 out loud"}}})
	require.NoError(t, err)
	require.Equal(t, 7, out.Base.PullRequest)
	require.Equal(t, "merged", out.Base.Source)
	require.Equal(t, "new", out.Relations["workflow|pay"])
	require.Equal(t, "join", out.Fixed[0].Name)
	encoded, _ := json.Marshal(sent)
	require.Contains(t, string(encoded), "out loud")
	require.NotContains(t, string(encoded), "hunter2")
}

func TestCompareChecks_AnOlderControlPlaneIsNotAnError(t *testing.T) {
	out, _, err := askFor(t, 404, `{"error":"no such route"}`, map[string]any{})
	require.NoError(t, err)
	require.Nil(t, out)
}

func TestCompareChecks_ARefusalIsAnError(t *testing.T) {
	_, _, err := askFor(t, 402, `{"error":"no plan"}`, map[string]any{})
	require.Error(t, err)
	_, _, err = askFor(t, 200, `<html>`, map[string]any{})
	require.Error(t, err)
}

// The two sides of the wire are two languages, so what one writes is compared
// with what the other reads.
func TestEveryFieldOfACheckIsOneTheControlPlaneReads(t *testing.T) {
	src, err := os.ReadFile("../../../web/apps/api/src/checkhistory.ts")
	require.NoError(t, err)
	body := regexp.MustCompile(`(?s)export function decodeChecks\(.*?\n}\n`).Find(src)
	require.NotEmpty(t, body)
	read := map[string]bool{}
	for _, m := range regexp.MustCompile(`\bc\.([a-z_]+)`).FindAllSubmatch(body, -1) {
		read[string(m[1])] = true
	}
	sent := map[string]bool{}
	of := reflect.TypeOf(report.HistoryCheck{})
	for i := range of.NumField() {
		if name, _, _ := strings.Cut(of.Field(i).Tag.Get("json"), ","); name != "-" {
			sent[name] = true
		}
	}
	require.Equal(t, sent, read)
	require.Contains(t, string(src), "MAX_CHECKS = 500")
	require.Equal(t, 500, report.MaxHistoryChecks)
}
