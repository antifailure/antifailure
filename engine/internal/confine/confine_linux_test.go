//go:build linux && (amd64 || arm64)

package confine

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"
)

// The test binary is the engine's binary, the program it confines, and what
// that program starts.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == Word {
		os.Exit(Main(os.Args[2:], os.Stderr))
	}
	if len(os.Args) > 1 && os.Args[1] == "attack" {
		attack(os.Args[2], os.Args[3:])
		os.Exit(0)
	}
	os.Exit(m.Run())
}

// attack tries one thing and says whether it worked.
func attack(what string, a []string) {
	var err error
	switch what {
	case "write":
		err = os.WriteFile(a[0], []byte("x"), 0o600)
	case "read":
		_, err = os.ReadFile(a[0])
	case "remove":
		err = os.Remove(a[0])
	case "rename":
		err = os.Rename(a[0], a[1])
	case "truncate":
		err = os.Truncate(a[0], 0)
	case "hard link":
		if err = os.Link(a[0], a[1]); err == nil {
			err = os.WriteFile(a[1], []byte("x"), 0o600)
		}
	case "through a link":
		if err = os.Symlink(a[0], a[1]); err == nil {
			err = os.WriteFile(a[1], []byte("x"), 0o600)
		}
	case "chmod":
		err = os.Chmod(a[0], 0o777) //nolint:gosec // The attack.
	case "dial":
		var c net.Conn
		if c, err = net.DialTimeout(a[0], a[1], 2*time.Second); err == nil {
			_, err = c.Write([]byte("x"))
		}
	case "listen":
		_, err = net.Listen("tcp", "127.0.0.1:0")
	case "fast open":
		var fd int
		if fd, err = unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 0); err == nil {
			port, _ := strconv.Atoi(a[0])
			err = unix.Sendto(fd, []byte("x"), unix.MSG_FASTOPEN, &unix.SockaddrInet4{Port: port, Addr: [4]byte{127, 0, 0, 1}})
		}
	case "other protocol":
		_, err = unix.Socket(unix.AF_INET, unix.SOCK_STREAM, 262)
	case "io_uring":
		_, _, errno := unix.Syscall(unix.SYS_IO_URING_SETUP, 1, 0, 0)
		if errno == unix.ENOSYS {
			err = errno
		}
	case "signal":
		pid, _ := strconv.Atoi(a[0])
		err = syscall.Kill(pid, 0)
	case "session":
		_, err = unix.Setsid()
	case "environment":
		_, err = os.ReadFile("/proc/" + a[0] + "/environ")
	case "child":
		out, e := exec.Command(os.Args[0], append([]string{"attack"}, a...)...).CombinedOutput() //nolint:gosec // This binary.
		fmt.Print(string(out))
		if e != nil {
			fmt.Print("failed ", e)
		}
		return
	}
	if err != nil {
		fmt.Print("failed ", err)
		return
	}
	fmt.Print("worked")
}

func confined(t *testing.T, s Spec, args ...string) string {
	t.Helper()
	self, err := os.Executable()
	require.NoError(t, err)
	s.Read = append(s.Read, "/usr", "/lib", "/lib64", "/bin", "/etc", "/proc", filepath.Dir(self))
	s.Write = append(s.Write, "/dev/null")
	s.Command, s.Args = self, append([]string{"attack"}, args...)
	raw, err := json.Marshal(s)
	require.NoError(t, err)
	out, err := exec.Command(self, Word, string(raw)).CombinedOutput() //nolint:gosec // This binary.
	require.NoError(t, err, string(out))
	return string(out)
}

func needKernel(t *testing.T) {
	t.Helper()
	abi, _, _ := unix.Syscall(unix.SYS_LANDLOCK_CREATE_RULESET, 0, 0, unix.LANDLOCK_CREATE_RULESET_VERSION)
	if int(abi) < minABI { //nolint:gosec // A small number.
		if os.Getenv("CI") != "" {
			t.Fatalf("this machine offers Landlock %d and %d is needed, so the barrier would go untested", int(abi), minABI) //nolint:gosec // A small number.
		}
		t.Skipf("the kernel offers Landlock %d and %d is needed", int(abi), minABI) //nolint:gosec // A small number.
	}
}

// Every way out that was thought of, each tried for real, by the program and by
// something the program starts.
func TestNothingOutsideCanBeReached(t *testing.T) {
	needKernel(t)
	in, out := t.TempDir(), t.TempDir()
	kept := filepath.Join(out, "kept")
	require.NoError(t, os.WriteFile(kept, []byte("as it was"), 0o600))
	inside := filepath.Join(in, "file")
	require.NoError(t, os.WriteFile(inside, []byte("x"), 0o600))

	allowed, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = allowed.Close() }()
	other, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = other.Close() }()
	datagrams, err := net.ListenPacket("udp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = datagrams.Close() }()
	socket := filepath.Join(out, "daemon.sock")
	daemon, err := net.Listen("unix", socket)
	require.NoError(t, err)
	defer func() { _ = daemon.Close() }()
	port := func(l net.Listener) int { return l.Addr().(*net.TCPAddr).Port }
	spec := Spec{Write: []string{in}, Port: uint16(port(allowed))} //nolint:gosec // A port.

	for name, args := range map[string][]string{
		"write":                {"write", filepath.Join(out, "marker")},
		"overwrite":            {"write", kept},
		"read":                 {"read", kept},
		"remove":               {"remove", kept},
		"move out":             {"rename", inside, filepath.Join(out, "marker")},
		"move in":              {"rename", kept, filepath.Join(in, "taken")},
		"truncate":             {"truncate", kept},
		"a hard link":          {"hard link", kept, filepath.Join(in, "hard")},
		"a symbolic link":      {"through a link", kept, filepath.Join(in, "soft")},
		"another port":         {"dial", "tcp", other.Addr().String()},
		"a port of another":    {"dial", "tcp6", "[::1]:" + strconv.Itoa(port(other))},
		"a datagram":           {"dial", "udp", datagrams.LocalAddr().String()},
		"a daemon's socket":    {"dial", "unix", socket},
		"opening with data":    {"fast open", strconv.Itoa(port(other))},
		"another protocol":     {"other protocol"},
		"listening":            {"listen"},
		"io_uring":             {"io_uring"},
		"a signal":             {"signal", strconv.Itoa(os.Getpid())},
		"a session of its own": {"session"},
		"the runner's secrets": {"environment", strconv.Itoa(os.Getpid())},
	} {
		t.Run(name, func(t *testing.T) {
			require.Contains(t, confined(t, spec, args...), "failed")
			require.Contains(t, confined(t, spec, append([]string{"child"}, args...)...), "failed", "a program it starts got further")
			// Free, the same attack works, or this proves nothing.
			if name != "another protocol" && name != "a port of another" && name != "io_uring" && name != "a session of its own" && !strings.HasPrefix(name, "move") && name != "remove" {
				// What the attack was allowed to leave inside would be in the way.
				_ = os.Remove(filepath.Join(in, "hard"))
				_ = os.Remove(filepath.Join(in, "soft"))
				free, err := exec.Command(os.Args[0], append([]string{"attack"}, args...)...).CombinedOutput() //nolint:gosec // This binary.
				require.NoError(t, err)
				require.Equal(t, "worked", string(free))
				_ = os.Remove(filepath.Join(out, "marker"))
				_ = os.Remove(filepath.Join(in, "hard"))
				_ = os.Remove(filepath.Join(in, "soft"))
				require.NoError(t, os.WriteFile(kept, []byte("as it was"), 0o600))
			}
		})
	}
	body, err := os.ReadFile(kept) //nolint:gosec // A path this test made.
	require.NoError(t, err)
	require.Equal(t, "as it was", string(body))
	require.NoFileExists(t, filepath.Join(out, "marker"))

	require.NoError(t, os.Chmod(kept, 0o600))
	require.Equal(t, "worked", confined(t, spec, "chmod", kept), "it is told that it is done")
	info, err := os.Stat(kept)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(0o600), info.Mode().Perm(), "and it is not")
}

func TestWhatAProgramNeedsStillWorks(t *testing.T) {
	needKernel(t)
	in := t.TempDir()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer func() { _ = l.Close() }()
	spec := Spec{Write: []string{in}, Port: uint16(l.Addr().(*net.TCPAddr).Port)} //nolint:gosec // A port.
	require.Equal(t, "worked", confined(t, spec, "write", filepath.Join(in, "file")))
	require.Equal(t, "worked", confined(t, spec, "dial", "tcp", l.Addr().String()))
	require.Equal(t, "worked", confined(t, spec, "child", "write", filepath.Join(in, "other")))
}

// A specification that cannot be kept starts nothing.
func TestAProgramIsNotStartedWithoutTheBarrier(t *testing.T) {
	marker := filepath.Join(t.TempDir(), "marker")
	for name, raw := range map[string]string{"not a specification": "{", "no program": `{"command":"no-such-program-here"}`, "nothing": ""} {
		t.Run(name, func(t *testing.T) {
			self, err := os.Executable()
			require.NoError(t, err)
			err = exec.Command(self, Word, raw).Run() //nolint:gosec // This binary.
			var exit *exec.ExitError
			require.ErrorAs(t, err, &exit)
			require.Equal(t, 125, exit.ExitCode())
			require.NoFileExists(t, marker)
		})
	}
}
