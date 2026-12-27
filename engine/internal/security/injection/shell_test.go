package injection

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/report"
	"github.com/antifailure/antifailure/engine/internal/security"
)

func only(class report.PolicyKey) report.Policy {
	return report.Policy{Security: map[report.PolicyKey]report.Level{class: report.LevelFail}}
}

// A real shell runs the command, for the reason postgres_test.go gives.
func TestShell_AnUnsafeCommandIsFoundInEveryPlace(t *testing.T) {
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("this machine has no sh")
	}
	commands := map[string]string{
		"bare":                       "echo @",
		"bare, with more behind it":  "echo @ out.png",
		"double quotes":              `echo "file: @"`,
		"single quotes":              "echo 'file: @' out.png",
		"after a command that fails": "false && echo @; echo '@'",
	}
	mux := http.NewServeMux()
	var routes []security.Route
	names := map[string]string{}
	for name, command := range commands {
		for _, safe := range []bool{false, true} {
			path := fmt.Sprintf("/%d", len(routes))
			names[path] = fmt.Sprintf("%s, safe %v", name, safe)
			routes = append(routes, security.Route{Method: http.MethodGet, Path: path, Params: []string{"q"}})
			mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
				value := r.URL.Query().Get("q")
				cmd := exec.Command("sh", "-c", strings.ReplaceAll(command, "@", value))
				if safe {
					cmd = exec.Command("sh", "-c", `echo "$1"`, "sh", value)
				}
				out, _ := cmd.CombinedOutput()
				_, _ = w.Write(out)
			})
		}
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	got := found(t, srv.URL, routes, only(RuleCommand))
	for path, name := range names {
		_, ok := got[path]
		require.Equal(t, strings.HasSuffix(name, "safe false"), ok, name)
	}
}

// A real directory, deeper than most, and a real system file.
func TestTraversal_AFileOutsideTheDirectoryIsFound(t *testing.T) {
	if body, err := os.ReadFile("/etc/passwd"); err != nil || !strings.Contains(string(body), passwdMark) {
		t.Skip("this machine's /etc/passwd does not hold the line the probe looks for")
	}
	dir := filepath.Join(t.TempDir(), "a", "b", "c", "d", "e", "f")
	require.NoError(t, os.MkdirAll(dir, 0o755))
	read := map[string]func(v string) ([]byte, error){
		"/joined":  func(v string) ([]byte, error) { return os.ReadFile(dir + "/" + v) },
		"/decoded": func(v string) ([]byte, error) { d, _ := url.QueryUnescape(v); return os.ReadFile(dir + "/" + d) },
		"/direct":  func(v string) ([]byte, error) { return os.ReadFile(v) },
		"/safe":    func(v string) ([]byte, error) { return os.ReadFile(filepath.Join(dir, filepath.Base(v))) },
	}
	// Each page refuses what another one is for, so that each value has a page
	// that only it can open.
	mux := http.NewServeMux()
	var routes []security.Route
	for path, open := range read {
		routes = append(routes, security.Route{Method: http.MethodGet, Path: path, Params: []string{"q"}})
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			v := r.URL.Query().Get("q")
			if path == "/decoded" && strings.Contains(v, "../") || path == "/direct" && strings.Contains(v, "..") {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			body, err := open(v)
			if err != nil {
				w.WriteHeader(http.StatusNotFound)
				return
			}
			_, _ = w.Write(body)
		})
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	got := found(t, srv.URL, routes, only(RulePathTraversal))
	require.Contains(t, got, "/joined")
	require.Contains(t, got, "/decoded")
	require.Contains(t, got, "/direct")
	require.NotContains(t, got, "/safe")
}

// operatorServer reads name[$ne]=x the way common Node.js parsers do, and
// filters like a document database. It is not a real one.
func operatorServer(safe bool) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		rows := []string{"a first item with a name", "a second item with a name"}
		out := []string{}
		for _, row := range rows {
			if !safe && q.Has("q[$ne]") && row != q.Get("q[$ne]") || row == q.Get("q") {
				out = append(out, row)
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"items": out})
	}))
}

func TestNoSQL_AnOperatorInTheParametersNameIsFound(t *testing.T) {
	for _, safe := range []bool{false, true} {
		srv := operatorServer(safe)
		got := found(t, srv.URL, []security.Route{{Method: http.MethodGet, Path: "/items", Params: []string{"q"}}}, only(RuleNoSQL))
		srv.Close()
		require.Equal(t, !safe, len(got) == 1, "safe %v: %v", safe, got)
	}
}

// Each template language is known by how it writes an expression.
func TestTemplate_EachWayToWriteAnExpressionIsTried(t *testing.T) {
	for _, marks := range [][2]string{{"{{", "}}"}, {"${", "}"}, {"<%=", "%>"}, {"#{", "}"}} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			v := r.URL.Query().Get("q")
			if rest, ok := strings.CutPrefix(v, marks[0]); ok {
				if inner, ok := strings.CutSuffix(rest, marks[1]); ok && strings.TrimSpace(inner) == tmplExpr {
					v = tmplProduct
				}
			}
			fmt.Fprintf(w, "you said: %s", v)
		}))
		got := found(t, srv.URL, []security.Route{{Method: http.MethodGet, Path: "/", Params: []string{"q"}}}, only(RuleTemplate))
		srv.Close()
		require.Len(t, got, 1, "%s %s", marks[0], marks[1])
	}
}
