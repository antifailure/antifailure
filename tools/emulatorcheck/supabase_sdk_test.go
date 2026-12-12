package emulatorcheck_test

// The Supabase Storage half of the JavaScript claim.
//
// Supabase Storage has no container in this build. The storage surface is
// answered by the sidecar's own process, from engine/cmd/af-proxy, so this
// case cannot reuse the LocalStack router the AWS case uses. It builds the
// sidecar's handler, unchanged, into a small linux binary in a scratch module,
// runs that binary on an internal network under the environment's authority,
// and drives @supabase/supabase-js at it with the project's own address and no
// endpoint override. The name resolves to the route, which is what DNS inside
// an environment does for the project's host.
//
// It is gated by AF_EMULATOR_SDK through TestMain, like every case in this
// package, and it needs a Docker daemon. It was written on a machine without
// one; it was first run on the shared build box on 2026-12-12 and passed against
// @supabase/supabase-js. The file is not named for the js suffix, which Go reads
// as a GOOS constraint and silently skips.

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/tools/emulatorcheck"
)

const (
	supaNetwork     = "af-emulatorcheck-supa-net"
	supaRouter      = "af-emulatorcheck-supa-route"
	supaApp         = "af-emulatorcheck-supa-app"
	supaProjectHost = "af-emulatorcheck-supa.supabase.co"
	supaMarker      = "EMULATORCHECK_SUPABASE "
	// supaFakeSignature is what the probe's keys end with. It is never
	// checked by the emulator, and it must never reach the route's log.
	supaFakeSignature = "FAKE-SIGNATURE-NOT-CHECKED"
)

// sidecarStub stands in for the two sidecar helpers the storage adapter calls.
// The route needs neither, so the copied handler compiles unchanged.
const sidecarStub = `package main

import (
	"fmt"
	"io"
	"net/http"
)

// record is the sidecar's decision record and writeRawStatus its raw writer.
// Both are stubbed here because the route answers no decision log.
type record struct {
	Status int
	Bytes  int64
	Error  string
}

func writeRawStatus(w io.Writer, status int, contentType, body string) {
	fmt.Fprintf(w, "HTTP/1.1 %d %s\r\nContent-Type: %s\r\nContent-Length: %d\r\nConnection: close\r\n\r\n%s",
		status, http.StatusText(status), contentType, len(body), body)
}
`

func TestJavaScriptSupabase_StorageAnswersInTheSidecarWithNoEndpointOverride(t *testing.T) {
	dir := t.TempDir()

	authority, err := emulatorcheck.NewSidecar("unused:0")
	require.NoError(t, err)
	defer authority.Close()
	keyPEM, err := authority.CAKeyPEM()
	require.NoError(t, err)
	certPath := filepath.Join(dir, "ca.pem")
	keyPath := filepath.Join(dir, "ca.key")
	require.NoError(t, os.WriteFile(certPath, authority.CA(), 0o644))
	require.NoError(t, os.WriteFile(keyPath, keyPEM, 0o600))

	binary := buildSupabaseRoute(t, dir)
	app := supabaseAppDir(t)
	installSupabaseModules(t, app)
	image := emulatorImage(t)

	tryRun(t, "docker", "rm", "-f", supaRouter, supaApp)
	tryRun(t, "docker", "network", "rm", supaNetwork)
	mustRun(t, "docker", "network", "create", "--internal", supaNetwork)
	t.Cleanup(func() {
		tryRun(t, "docker", "rm", "-f", supaRouter)
		tryRun(t, "docker", "network", "rm", supaNetwork)
	})

	mustRun(t, "docker", "run", "-d", "--name", supaRouter,
		"--network", supaNetwork,
		"-v", binary+":/suparoute:ro",
		"-v", certPath+":/ca.pem:ro",
		"-v", keyPath+":/ca.key:ro",
		"--entrypoint", "/suparoute",
		image,
		"-listen", ":443", "-ca-cert", "/ca.pem", "-ca-key", "/ca.key")
	t.Cleanup(func() { tryRun(t, "docker", "rm", "-f", supaRouter) })
	routerIP := waitForSupabaseRouter(t)

	// The application's only configuration is its own project address. The
	// environment's resolver is the add-host line, and it is the only place
	// the project's name points anywhere.
	out, err := exec.Command("docker", "run", "--rm", "--name", supaApp,
		"--network", supaNetwork,
		"-v", app+":/supaapp:ro",
		"-v", certPath+":/ca.pem:ro",
		"-e", "NODE_EXTRA_CA_CERTS=/ca.pem",
		"--add-host", supaProjectHost+":"+routerIP,
		"--entrypoint", "node", image, "/supaapp/probe.mjs",
	).CombinedOutput()
	t.Logf("node said:\n%s", out)
	require.NoError(t, err, "the Supabase application failed against the sidecar's Storage route")
	require.NotContains(t, string(out), "EMULATORCHECK_SUPABASE_FAILED")

	var results []struct {
		Name   string `json:"name"`
		OK     bool   `json:"ok"`
		Detail string `json:"detail"`
	}
	require.NoError(t, json.Unmarshal([]byte(findLine(t, string(out), supaMarker)), &results))
	seen := map[string]bool{}
	for _, r := range results {
		require.True(t, r.OK, "%s failed: %s", r.Name, r.Detail)
		seen[r.Name] = true
	}
	for _, name := range []string{
		"storage.createBucket",
		"storage.upload and download",
		"storage.list",
		"storage.createSignedUrl",
		"storage.remove",
		"a private bucket refuses an anonymous read",
	} {
		require.True(t, seen[name], "the probe never ran %q", name)
	}

	// What the route saw: one line per call with the method, the path and the
	// status. A key or a token in that log is a credential in a file.
	logs := mustRun(t, "docker", "logs", supaRouter)
	require.Contains(t, logs, `supabase-storage POST "/storage/v1/bucket" 200`)
	require.Contains(t, logs, `supabase-storage GET "/storage/v1/object/sign/`)
	require.NotContains(t, logs, supaFakeSignature, "a key reached the route's log")
}

// buildSupabaseRoute copies the sidecar's storage handler, the route driver
// and a stub into a scratch module and builds it for the daemon's architecture.
// The handler is read from the engine, so the binary is the code that ships.
func buildSupabaseRoute(t *testing.T, dir string) string {
	t.Helper()
	arch := strings.TrimSpace(mustRun(t, "docker", "version", "--format", "{{.Server.Arch}}"))
	src := filepath.Join(dir, "route-src")
	require.NoError(t, os.MkdirAll(src, 0o755))

	handler, err := os.ReadFile(filepath.Join("..", "..", "engine", "cmd", "af-proxy", "supabase_storage.go"))
	require.NoError(t, err, "the storage handler must be read from the engine")
	driver, err := os.ReadFile(filepath.Join("testdata", "supabaseroute", "driver.go.txt"))
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(src, "supabase_storage.go"), handler, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(src, "main.go"), driver, 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(src, "stub.go"), []byte(sidecarStub), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(src, "go.mod"),
		[]byte("module supabaseroute\n\ngo 1.26\n"), 0o644))

	binary := filepath.Join(dir, "suparoute")
	cmd := exec.Command("go", "build", "-o", binary, ".")
	cmd.Dir = src
	cmd.Env = append(withoutEnvironment(os.Environ(), "GOFLAGS"),
		"CGO_ENABLED=0", "GOOS=linux", "GOARCH="+arch, "GOFLAGS=", "GOWORK=off")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "building the Supabase route for linux/%s: %s", arch, out)
	return binary
}

func supabaseAppDir(t *testing.T) string {
	t.Helper()
	abs, err := filepath.Abs(filepath.Join("testdata", "supabaseapp"))
	require.NoError(t, err)
	return abs
}

// THE LOCKFILE is testdata/supabaseapp/package-lock.json. It is generated
// once with `npm install --package-lock-only` in that directory, and it pins
// every transitive package with its integrity hash, so the install below cannot
// float. package.json pins the client itself to an exact version with no range
// operator. To change the client, edit package.json and regenerate the lockfile
// in the same commit. Do not replace the install below with a plain
// `npm install`, which would rewrite the lockfile on every run.
//
// installSupabaseModules installs exactly what the lockfile pins. The proxy
// variables and the authority are stripped, because npm is a host tool fetching
// from the public registry, and would otherwise be sent through the sidecar,
// which terminates TLS with an authority it minted for itself.
func installSupabaseModules(t *testing.T, dir string) {
	t.Helper()
	if _, err := os.Stat(filepath.Join(dir, "package-lock.json")); err != nil {
		t.Fatalf("the Supabase fixture has no lockfile, so its install could float: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dir, "node_modules", "@supabase", "supabase-js")); err == nil {
		return
	}
	cmd := exec.Command("npm", "ci", "--no-audit", "--no-fund")
	cmd.Dir = dir
	cmd.Env = withoutEnvironment(os.Environ(),
		"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy",
		"AWS_CA_BUNDLE", "NODE_EXTRA_CA_CERTS")
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "installing the Supabase client: %s", out)
}

// waitForSupabaseRouter returns the route's address on the internal network
// once it is answering, and fails with its log rather than a timeout.
func waitForSupabaseRouter(t *testing.T) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Minute)
	for time.Now().Before(deadline) {
		logs, _ := exec.Command("docker", "logs", supaRouter).CombinedOutput()
		if strings.Contains(string(logs), "answering on") {
			ip, err := exec.Command("docker", "inspect", "-f",
				"{{(index .NetworkSettings.Networks \""+supaNetwork+"\").IPAddress}}",
				supaRouter).Output()
			require.NoError(t, err)
			address := strings.TrimSpace(string(ip))
			require.NotEmpty(t, address, "the route has no address on the environment's network")
			return address
		}
		time.Sleep(time.Second)
	}
	logs, _ := exec.Command("docker", "logs", supaRouter).CombinedOutput()
	t.Fatalf("the Supabase route never answered:\n%s", logs)
	return ""
}
