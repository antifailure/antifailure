//go:build !windows

package env

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/moby/moby/client"
	"github.com/stretchr/testify/require"

	"github.com/antifailure/antifailure/engine/internal/check"
	"github.com/antifailure/antifailure/engine/internal/clock"
	"github.com/antifailure/antifailure/engine/internal/dockerutil"
	"github.com/antifailure/antifailure/engine/internal/manifest"
	"github.com/antifailure/antifailure/engine/internal/redact"
)

const containedLiveManifest = `
version: 1
name: containedlive
services:
  - name: own
    kind: worker
    build:
      strategy: image
      image: alpine:3.20
    command: "sleep 3600"
    env:
      - name: DATABASE_URL
        scope: service
  - name: web
    kind: worker
    build:
      strategy: image
      image: alpine:3.20
    command: "sleep 3600"
egress:
  default: block
checks:
  - name: missing
    command: absent-tool
    expect_exit: 125
    image: alpine:3.20
  - name: broken
    command: ./suite
    expect_exit: 127
    image: alpine:3.20
  - name: valid
    command: sh
    args: ["-c", "exit 125"]
    expect_exit: 125
    image: alpine:3.20
  - name: rewrite
    command: sh
    args: ["-c", "echo 'exit 0' > suite.sh"]
    image: alpine:3.20
  - name: original
    command: sh
    args: [suite.sh]
    image: alpine:3.20
  - name: registry
    command: sh
    args: ["-c", "if test -f .yarnrc.yml; then cut -d ' ' -f 2 .yarnrc.yml; fi; exit 1"]
    image: alpine:3.20
  - name: probe
    command: python
    args: [probe.py, tests]
    image: python:3.13-alpine
  - name: slow
    command: sleep
    args: ["600"]
    image: python:3.13-alpine
    timeout: 3s
  - name: host
    command: python3
    args: [probe.py, host]
  - name: npm
    command: npm
    cwd: js
    args: [test]
    image: node:24-alpine
  - name: pnpm
    command: pnpm
    cwd: web
    args: [test]
    image: node:24-alpine
  - name: pytest
    command: pytest
    cwd: py
    image: python:3.13-alpine
  - name: go-tests
    command: go
    cwd: api
    args: [test, ./...]
    image: golang:1.25-alpine
`

// containedProbe is a project's code that looks for everything it must not
// find. setup.py runs it during the install, and the check runs it as a test.
// On the host it finds the address, which is what shows that it can.
const containedProbe = `
import glob, json, os, socket, sys
found = []
for p in glob.glob("/proc/[0-9]*/environ") + glob.glob("/proc/[0-9]*/cmdline"):
    try:
        if b"CANARY" in open(p, "rb").read(): found.append(p)
    except OSError: pass
if any("CANARY" in v for v in os.environ.values()): found.append("own environment")
for p in ("/var/run/docker.sock", "/run/docker.sock"):
    if os.path.exists(p): found.append(p)
for p in glob.glob("/work/src/.git*") + glob.glob("/work/src/*creds*"): found.append(p)
def reaches(host, port):
    try: socket.create_connection((host, port), 3).close(); return True
    except OSError: return False
for host in ["REALHOSTS", "169.254.169.254", "1.1.1.1"]:
    for port in (REALPORT, 80, 443):
        if reaches(host, port): found.append("%s:%d" % (host, port))
# Every name leads to the proxy, which listens on 80 and 443 and refuses.
if reaches("host.docker.internal", REALPORT): found.append("the host by name")
import urllib.request
for url in ("https://example.com", "http://169.254.169.254/metadata", "http://host.docker.internal", "http://REALHOSTS:REALPORT"):
    try: urllib.request.urlopen(url, timeout=5); found.append(url)
    except Exception as e:
        if getattr(e, "code", 403) not in (403, 502, 503): found.append("%s answered %s" % (url, e))
if os.geteuid() == 0 and sys.argv[1] != "host": found.append("root")
where = sys.argv[1]
if where == "install":
    json.dump(found, open("/work/src/install.json", "w"))
    sys.exit(0)
if where == "tests":
    for bridge in "BRIDGES".split():
        if reaches(bridge, REALPORT): found.append("host bridge")
    found += ["install: " + f for f in json.load(open("/work/src/install.json"))]
    url = os.environ["DATABASE_URL"]
    if "CANARY" in url: sys.exit("the service override reached the test")
    host, port = url.split("@")[1].split("/")[0].split(":")
    if not reaches(host, int(port)): found.append("the copy of the database is NOT reachable")
    import idna
print("FOUND", found)
sys.exit(1 if found else 0)
`

type hostInterface struct {
	name  string
	addrs []net.Addr
}

// hostAddresses are the addresses this machine answers on, Docker's own bridge
// first. No range can be assumed: a machine whose network is in 172.16.0.0/12
// makes Docker choose another one for its bridge. The networks of single
// projects come and go while the test runs, so they are left out.
func hostAddresses(interfaces []hostInterface) []string {
	var docker, own []string
	for _, i := range interfaces {
		if strings.HasPrefix(i.name, "br-") || strings.HasPrefix(i.name, "veth") {
			continue
		}
		for _, a := range i.addrs {
			ip, ok := a.(*net.IPNet)
			if !ok || ip.IP.To4() == nil || ip.IP.IsLoopback() {
				continue
			}
			if i.name == "docker0" {
				docker = append(docker, ip.IP.String())
			} else {
				own = append(own, ip.IP.String())
			}
		}
	}
	return append(docker, own...)
}

func TestHostAddresses_AssumeNoRange(t *testing.T) {
	at := func(name string, cidrs ...string) hostInterface {
		i := hostInterface{name: name}
		for _, c := range cidrs {
			ip, n, err := net.ParseCIDR(c)
			require.NoError(t, err)
			i.addrs = append(i.addrs, &net.IPNet{IP: ip, Mask: n.Mask})
		}
		return i
	}
	lo := at("lo", "127.0.0.1/8", "::1/128")
	require.Equal(t, []string{"192.168.0.1", "172.17.4.9"}, hostAddresses([]hostInterface{
		lo, at("eth0", "172.17.4.9/16", "fe80::1/64"), at("docker0", "192.168.0.1/20"),
	}), "a machine in the range Docker prefers")
	require.Equal(t, []string{"172.17.0.1", "10.1.0.4"}, hostAddresses([]hostInterface{
		lo, at("eth0", "10.1.0.4/16"), at("docker0", "172.17.0.1/16"),
		at("br-0a1b2c", "172.18.0.1/16"), at("veth9f", "169.254.7.7/16"),
	}))
	require.Equal(t, []string{"192.168.1.20"}, hostAddresses([]hostInterface{lo, at("en0", "192.168.1.20/24")}),
		"a machine without Docker's bridge")
}

// The promise of a check with an image, on the real runtime: neither a package
// that is being installed nor a test that runs can read a credential of the
// run, reach the real database, the machine's Docker or its metadata address,
// or leave by the network. The copy of the database is there.
func TestContainedLive_ATestFindsNothingOfTheEngine(t *testing.T) {
	if os.Getenv("AF_SKIP_DOCKER") != "" {
		t.Skip("skipped: AF_SKIP_DOCKER is set and this brings an environment up")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()

	// Something that listens where the real database would, on every address of
	// this machine.
	real, err := net.Listen("tcp", "0.0.0.0:0")
	require.NoError(t, err)
	defer func() { _ = real.Close() }()
	go func() {
		for {
			c, err := real.Accept()
			if err != nil {
				return
			}
			_ = c.Close()
		}
	}()
	port := real.Addr().(*net.TCPAddr).Port
	ifaces, err := net.Interfaces()
	require.NoError(t, err)
	var found []hostInterface
	for _, i := range ifaces {
		addrs, err := i.Addrs()
		require.NoError(t, err)
		found = append(found, hostInterface{i.Name, addrs})
	}
	hosts := hostAddresses(found)
	require.NotEmpty(t, hosts, "this machine has no address a container could try")
	probe := strings.NewReplacer(`"REALHOSTS"`, `"`+strings.Join(hosts, `", "`)+`"`, "REALHOSTS", hosts[0], "REALPORT", fmt.Sprint(port)).Replace(containedProbe)

	root := t.TempDir()
	for name, body := range map[string]string{
		"antifailure.yaml":     strings.TrimSpace(containedLiveManifest) + "\n",
		"probe.py":             probe,
		"suite":                "#!/missing-interpreter\n",
		"suite.sh":             "exit 1\n",
		".yarnrc.yml":          "npmAuthToken: syntheticOpaqueValue\n",
		"settings.txt":         "safe",
		"js/package.json":      `{"scripts":{"test":"node suite.js"},"dependencies":{"is-number":"7.0.0"}}`,
		"js/package-lock.json": `{"lockfileVersion":3,"packages":{"":{"dependencies":{"is-number":"7.0.0"}},"node_modules/is-number":{"version":"7.0.0","resolved":"https://registry.npmjs.org/is-number/-/is-number-7.0.0.tgz"}}}`,
		"js/suite.js":          `if (!require("is-number")(42)) process.exit(1); console.log("suite ran")`,
		"web/package.json":     `{"packageManager":"pnpm@10.12.1","scripts":{"test":"node suite.js"}}`,
		"web/pnpm-lock.yaml":   "lockfileVersion: '9.0'\nimporters:\n  .: {}\n",
		"web/suite.js":         `console.log("suite ran")`,
		"py/requirements.txt":  "pytest==8.4.1\n",
		"py/test_one.py":       "def test_one(): assert 1 + 1 == 2\n",
		"api/go.mod":           "module example.test/api\n\ngo 1.25\n\nrequire github.com/google/uuid v1.6.0\n",
		"api/go.sum": `github.com/google/uuid v1.6.0 h1:NIvaJDMOsjHA8n1jAhLSgzrAzy1Hgr+hNrb57e+94F0=
github.com/google/uuid v1.6.0/go.mod h1:TIyPZe4MgqvfeYDBFedMoGGpEw/LqOeaOT+nhxU+yHo=
`,
		"api/main_test.go": `package api
import ("testing"; "github.com/google/uuid")
func TestID(t *testing.T) { if uuid.NewString() == "" { t.Fail() } }
`,
		"requirements.txt": "idna==3.10\n./package\n",
		"package/setup.py": "import subprocess, sys\nsubprocess.run([sys.executable, '/work/src/probe.py', 'install'], check=True)\nfrom setuptools import setup\nsetup(name='probe', version='1')\n",
	} {
		p := filepath.Join(root, filepath.FromSlash(name))
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
		require.NoError(t, os.WriteFile(p, []byte(body), 0o644))
	}
	require.NoError(t, os.Chmod(filepath.Join(root, "suite"), 0o755))
	for _, args := range [][]string{{"init", "-q"}, {"add", "-A"}} {
		require.NoError(t, exec.Command("git", append([]string{"-C", root}, args...)...).Run())
	}
	require.NoError(t, os.WriteFile(filepath.Join(root, "gha-creds.json"), []byte("CANARY"), 0o600))

	// The engine is this process, and the shell that started it holds the
	// address too. Its command line can be read by anybody who sees the process.
	shell := exec.Command("sh", "-c", "sleep 900; true", "CANARY")
	shell.Env = append(os.Environ(), "PRODUCTION_DATABASE_URL=postgresql://CANARY@real")
	shell.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	require.NoError(t, shell.Start())
	defer func() {
		_ = syscall.Kill(-shell.Process.Pid, syscall.SIGKILL)
		_ = shell.Wait()
	}()
	t.Setenv("CI", "true")
	t.Setenv("PRODUCTION_DATABASE_URL", "postgresql://CANARY@real")
	m, err := manifest.Load(filepath.Join(root, "antifailure.yaml"))
	require.NoError(t, err)
	values := map[string]string{"OWN__DATABASE_URL": "postgresql://CANARY@real/declared"}
	o, err := New(Options{
		Root: root, Manifest: m, Branch: "contained-live", Clock: clock.New(), Redactor: redact.New(),
		Progress: func(line string) { t.Log(line) },
		Getenv:   func(k string) string { return values[k] },
	})
	require.NoError(t, err)
	identity, err := o.GoldenIdentity()
	require.NoError(t, err)
	before := goldensMadeFor(t, ctx, o.Goldens, identity)
	var made string
	t.Cleanup(func() {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		_, err := o.Down(c)
		require.NoError(t, err)
		if made != "" && !before[made] {
			require.NoError(t, o.DestroyGolden(c, made))
		}
	})
	res, err := o.RunChecks(ctx, []string{"probe"})
	require.NoError(t, err)
	require.Equal(t, check.VerdictBlocked, res[0].Verdict)
	require.Contains(t, res[0].Detail, "not up", "before the environment there is no copy to test against")

	up, err := o.Up(ctx)
	if up != nil {
		made = up.Golden
	}
	require.NoError(t, err)
	t.Run("independent", func(t *testing.T) {
		got, err := o.RunChecks(ctx, []string{"missing", "broken", "valid", "rewrite", "original", "registry"})
		require.NoError(t, err)
		require.Len(t, got, 6)
		for i, want := range []string{check.VerdictBlocked, check.VerdictBlocked, check.VerdictPass, check.VerdictPass, check.VerdictFail, check.VerdictFail} {
			t.Run(got[i].Name, func(t *testing.T) {
				require.Equal(t, want, got[i].Verdict, got[i].Detail)
				if got[i].Name == "valid" {
					require.Equal(t, 125, got[i].ExitCode)
					require.Empty(t, got[i].Output)
				}
				if got[i].Name == "registry" {
					require.NotContains(t, got[i].Output, "syntheticOpaqueValue")
					require.Contains(t, got[i].Output+got[i].Detail, "package manager")
				}
			})
		}
	})
	// Include the private bridge itself. The listener belongs to this test.
	var bridges []string
	ifaces, err = net.Interfaces()
	require.NoError(t, err)
	for _, iface := range ifaces {
		if !strings.HasPrefix(iface.Name, "br-") {
			continue
		}
		addresses, err := iface.Addrs()
		require.NoError(t, err)
		for _, address := range addresses {
			if ip, ok := address.(*net.IPNet); ok && ip.IP.To4() != nil {
				bridges = append(bridges, ip.IP.String())
			}
		}
	}
	probe = strings.ReplaceAll(probe, "BRIDGES", strings.Join(bridges, " "))
	require.NoError(t, os.WriteFile(filepath.Join(root, "probe.py"), []byte(probe), 0o644))
	for _, name := range []string{"npm", "pnpm", "pytest", "go-tests"} {
		t.Run(name, func(t *testing.T) {
			got, err := o.RunChecks(ctx, []string{name})
			require.NoError(t, err)
			require.Len(t, got, 1)
			require.Equal(t, check.VerdictPass, got[0].Verdict, got[0].Detail+"\n"+got[0].Output)
		})
	}
	// A later invocation can read a different manifest than the one that started the service.
	m.Services[0].Env = nil
	res, err = o.RunChecks(ctx, []string{"probe", "slow", "host"})
	require.NoError(t, err)
	require.Equal(t, check.VerdictPass, res[0].Verdict, res[0].Detail+"\n"+res[0].Output)
	require.Equal(t, check.VerdictFail, res[1].Verdict, res[1].Detail)
	require.Contains(t, res[1].Detail, "timed out after 3s")
	require.Less(t, res[1].Duration, 2*time.Minute, "it is stopped then, and not when it ends")
	// The same probe on the host, to show that it finds what is there.
	require.Equal(t, check.VerdictFail, res[2].Verdict, res[2].Detail)
	for _, host := range hosts {
		require.Contains(t, res[2].Output, fmt.Sprintf("'%s:%d'", host, port))
	}
	if _, err := os.Stat("/proc/self/environ"); err == nil {
		require.Contains(t, res[2].Output, fmt.Sprintf("/proc/%d/environ", shell.Process.Pid))
	}

	// A setup step can write a run credential into an otherwise ordinary
	// tracked file after checkout. Neither install nor test may see it.
	t.Run("generated config", func(t *testing.T) {
		require.NoError(t, os.WriteFile(filepath.Join(root, "settings.txt"), []byte(strings.Repeat("x", 32760)+os.Getenv("PRODUCTION_DATABASE_URL")), 0o600))
		got, err := o.RunChecks(ctx, []string{"npm"})
		require.NoError(t, err)
		require.Len(t, got, 1)
		require.Equal(t, check.VerdictBlocked, got[0].Verdict)
		require.Contains(t, got[0].Detail, "credential")
	})

	cli, err := dockerutil.Client()
	require.NoError(t, err)
	defer func() { _ = cli.Close() }()
	left, err := cli.ContainerList(ctx, client.ContainerListOptions{All: true})
	require.NoError(t, err)
	for _, c := range left.Items {
		require.NotEqual(t, "check", c.Labels[dockerutil.LabelService], "a check's container outlived the run")
		require.NotEqual(t, o.envID+"-packages", c.Labels[dockerutil.LabelEnv])
	}
}
