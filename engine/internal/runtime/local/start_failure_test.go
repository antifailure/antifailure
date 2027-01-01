package local

import (
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	aferrors "github.com/antifailure/antifailure/engine/internal/errors"
	"github.com/antifailure/antifailure/engine/internal/redact"
	"github.com/antifailure/antifailure/engine/internal/secrets"
	"github.com/antifailure/antifailure/engine/pkg/provider"
)

func TestStartupDiagnostic(t *testing.T) {
	for _, tc := range []struct {
		name, detail string
		code         aferrors.Code
		hint         bool
	}{
		{"entrypoint", "exec /app: exec format error", aferrors.AFRUN005, true},
		{"daemon", "starting web: exec format error", aferrors.AFRUN040, true},
		{"other failure", "exec /app: permission denied", aferrors.AFRUN005, false},
		{"timeout", "exec format error", aferrors.AFRUN004, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := aferrors.Coded(tc.code, "service", "web", "code", "255", "detail", tc.detail)
			original := e.Message()
			err := startupDiagnostic(e, tc.detail)
			var got *aferrors.Error
			require.ErrorAs(t, err, &got)
			require.Equal(t, tc.code, got.Code())
			if !tc.hint {
				require.Equal(t, original, got.Message())
				return
			}
			require.Contains(t, got.Message(), "processor")
			require.Contains(t, got.Message(), "web")
			require.Contains(t, got.NextStep(), "image")
			if tc.code == aferrors.AFRUN040 {
				require.Contains(t, got.Fields["detail"], "processor")
			}
		})
	}
}

func TestMissingMakeAtStart(t *testing.T) {
	for _, tc := range []struct {
		detail string
		hint   bool
	}{
		{"sh: 1: make: not found", true},
		{"make: target not found", false},
		{"sh: 1: cmake: not found", false},
	} {
		e := aferrors.Coded(aferrors.AFRUN005, "service", "web", "code", "127")
		err := startupDiagnostic(e, tc.detail)
		var got *aferrors.Error
		require.ErrorAs(t, err, &got)
		require.Equal(t, tc.hint, strings.Contains(got.NextStep(), "make"))
	}
}

func TestMissingProgram(t *testing.T) {
	for _, tc := range []struct{ code, log, program string }{
		{"127", "sh: 1: git: not found", "git"},
		{"127", "/bin/bash: line 2: python3: command not found", "python3"},
		{"127", "sh: cmake: not found", "cmake"},
		{"127", "sh: 1: make: not found", "make"},
		{"127", "file: resource not found", ""},
		{"1", "sh: 1: git: not found", ""},
		{"127", "DETAIL: private\nsh: 1: secret: not found", ""},
	} {
		e := aferrors.Coded(aferrors.AFRUN005, "service", "web", "code", tc.code)
		before := e.Message()
		startupDiagnostic(e, tc.log)
		if tc.program == "" {
			require.Equal(t, before, e.Message())
		} else {
			require.Contains(t, e.Message(), tc.program)
			require.Contains(t, e.Message(), "127")
		}
	}
}

func TestServiceAddressDefaults(t *testing.T) {
	r := &Runtime{}
	svc := provider.ServiceSpec{Name: "api", Kind: "web", Port: 3000}
	spec := provider.EnvSpec{Services: []provider.ServiceSpec{svc}, PublicPorts: map[string]int{"api": 45123}}
	for _, name := range []string{"AF_PUBLIC_URL", "BASE_URL", "PUBLIC_URL"} {
		require.Equal(t, "http://127.0.0.1:45123", told(t, r, spec, svc, name))
	}
	svc.Env = map[string]secrets.Value{"BASE_URL": secrets.New("https://configured.invalid")}
	require.Equal(t, "https://configured.invalid", told(t, r, spec, svc, "BASE_URL"))
	require.NotContains(t, strings.Join(r.envList(spec, svc), "\n"), "ROOT_URL=")
}

// An in-memory transport makes the log window part of the test.
type traceTransport struct{}

func (traceTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	lines := strings.Split("Error: missing setting\n  read(private-canary)\n"+strings.Repeat("    at load()\n", 80)+"last frame", "\n")
	n, _ := strconv.Atoi(req.URL.Query().Get("tail"))
	body := strings.Join(lines[max(0, len(lines)-n):], "\n")
	return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
}

func TestTraceWindow(t *testing.T) {
	c, err := client.New(client.WithHost("http://test.invalid"), client.WithHTTPClient(&http.Client{Transport: traceTransport{}}), client.WithAPIVersion("1.48"))
	require.NoError(t, err)
	t.Cleanup(func() { _ = c.Close() })
	r := &Runtime{cli: c, redactor: redact.New()}
	require.True(t, r.redactor.Register("private-canary"))
	got := r.lastLogLines(t.Context(), "sample")
	require.Contains(t, got, "Error: missing setting")
	require.Contains(t, got, "last frame")
	require.NotContains(t, got, "private-canary")
}

func TestPublicAddressUsesBoundPort(t *testing.T) {
	r := &Runtime{}
	svc := provider.ServiceSpec{Name: "api", Port: 8080, Kind: "web", PublicURLNames: []string{"APP_URL", "ROOT_URL"}}
	spec := provider.EnvSpec{Services: []provider.ServiceSpec{{Name: "site", Port: 80, Kind: "web"}, svc}, PublicPorts: map[string]int{"site": 42101, "api": 42102}}
	for _, port := range []int{42102, 42103} {
		r.setPublicPort(spec, "api", port)
		for _, name := range svc.PublicURLNames {
			require.Equal(t, "http://127.0.0.1:"+strconv.Itoa(port), told(t, r, spec, svc, name))
		}
		require.Equal(t, "http://127.0.0.1:42101", told(t, r, spec, svc, "AF_ENV_URL"))
	}
}

func TestMissingShellNamesBothFixes(t *testing.T) {
	for _, detail := range []string{
		"exec: /bin/sh: stat /bin/sh: no such file or directory",
		`exec: "/bin/sh": executable file not found in $PATH`,
	} {
		err := startupDiagnostic(aferrors.Coded(aferrors.AFRUN040, "detail", detail), detail)
		require.Contains(t, err.Error(), "plain words")
		require.Contains(t, err.Error(), "image with a shell")
		require.NotContains(t, err.Error(), "exec:")
	}
	detail := "exec: /app: stat /app: no such file or directory"
	err := startupDiagnostic(aferrors.Coded(aferrors.AFRUN040, "detail", detail), detail)
	require.NotContains(t, err.Error(), "shell")
}
