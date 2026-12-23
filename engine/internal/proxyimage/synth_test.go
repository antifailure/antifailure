package proxyimage_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/proxyimage"
)

// harness runs inside the packaged sources and uses nothing but the standard
// library, as they do. It starts the sidecar's own front door from a configuration
// file, asks through it, and keeps every byte the model is sent.
const harness = `package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/antifailure/antifailure/engine/internal/modelcall"
)

func TestWhatLeaves(t *testing.T) {
	sent := make(chan string, 1)
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		sent <- r.URL.String() + string(raw)
		_ = json.NewEncoder(w).Encode(map[string]any{"content": []map[string]string{{"text": "{\"status\":201,\"body\":{\"email\":\"[hidden-2]\",\"next\":\"http://db:5432/\"}}"}}})
	}))
	defer model.Close()
	file := filepath.Join(t.TempDir(), "proxy.json")
	if err := os.WriteFile(file, []byte("{\"egress\":{\"default\":\"block\",\"rules\":[{\"host\":\"api.vendor.example\",\"mode\":\"synth\"}]},\"env_id\":\"x\",\"code_names\":[\"orgs\",\"email\",\"type\"],\"code_values\":[\"invite\"]}"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(file)
	if err != nil {
		t.Fatal(err)
	}
	engine, err := cfg.engine()
	if err != nil {
		t.Fatal(err)
	}
	p := &proxy{engine: engine, envID: cfg.EnvID, out: json.NewEncoder(io.Discard), limits: newLimiter(),
		destinations: newDestinations(engine.Rules(), cfg.Subnet, false), transport: newForwardTransport(nil),
		words: modelcall.NewWords(cfg.CodeNames, cfg.CodeValues),
		synth: &synthConfig{provider: "anthropic", apiKey: "k", model: "m", baseURL: model.URL}}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serveTransparentHTTP(c)
		}
	}()
	req, _ := http.NewRequest("POST", "http://"+ln.Addr().String()+"/orgs/janedoe?token=tulip", strings.NewReader("{\"email\":\"jane@quill.test\",\"type\":\"invite\",\"janedoe\":\"4111 1111\"}"))
	req.Host = "api.vendor.example"
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer orchid")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	got, _ := io.ReadAll(resp.Body)
	bytes := <-sent
	for _, planted := range []string{"jane", "quill", "tulip", "4111", "orchid"} {
		if strings.Contains(strings.ToLower(bytes), planted) {
			t.Errorf("%s left for the model: %s", planted, bytes)
		}
	}
	for _, form := range []string{"https://api.vendor.example/orgs/[hidden-1]", "email", "invite"} {
		if !strings.Contains(bytes, form) {
			t.Errorf("the control: %s was not said: %s", form, bytes)
		}
	}
	if resp.StatusCode != 201 || strings.Contains(string(got), "db:5432") {
		t.Errorf("%d %s", resp.StatusCode, got)
	}
}
`

// The sidecar that customers run is built from the packaged copy of the sources and
// not from cmd/af-proxy. An old copy would send everything as before, with every
// other test green.
func TestSources_ThePackagedSidecarSendsNoValuesToTheModel(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	for name, body := range proxyimage.Sources {
		p := filepath.Join(dir, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o600))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "cmd", "af-proxy", "harness_test.go"), []byte(harness), 0o600))
	cmd := exec.Command("go", "test", "-count=1", "-run", "TestWhatLeaves", "-v", "./cmd/af-proxy")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod", "GOPROXY=off")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))
	require.Contains(t, string(out), "--- PASS: TestWhatLeaves")
}
