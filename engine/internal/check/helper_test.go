package check

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestHelperProcess is not a test. The runner executes the test binary itself
// with this test selected and AF_CHECK_HELPER set, and the mode after "--"
// decides what the fake command does. It is how these tests get a program that
// exits with a chosen status, prints a chosen output and sleeps, with no
// dependency on anything installed on the machine.
func TestHelperProcess(t *testing.T) {
	if os.Getenv("AF_CHECK_HELPER") != "1" {
		return
	}
	args := os.Args
	for i, a := range args {
		if a == "--" {
			args = args[i+1:]
			break
		}
	}
	if len(args) == 0 {
		os.Exit(2)
	}
	switch args[0] {
	case "exit":
		if len(args) > 2 {
			fmt.Print(args[2])
		}
		n, _ := strconv.Atoi(args[1])
		os.Exit(n)
	case "argv":
		b, _ := json.Marshal(args[1:])
		fmt.Print(string(b))
		os.Exit(0)
	case "secret":
		fmt.Println("token=SECRET-VALUE-123")
		fmt.Fprintln(os.Stderr, "again SECRET-VALUE-123")
		os.Exit(1)
	case "big":
		fmt.Print("HEADMARK")
		fmt.Print(strings.Repeat("x", 200_000))
		fmt.Print("TAILMARK")
		os.Exit(0)
	case "record":
		// Appends its name to a file, so a test can see which checks ran and in
		// what order.
		f, err := os.OpenFile(args[1], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			os.Exit(3)
		}
		_, _ = f.WriteString(args[2] + "\n")
		_ = f.Close()
		os.Exit(0)
	case "flagged":
		// Appends its name to the counter file, then fails while the flag file
		// exists. The cache tests use it to get a failure from the same inputs
		// that earlier passed.
		f, err := os.OpenFile(args[2], os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		if err != nil {
			os.Exit(3)
		}
		_, _ = f.WriteString(args[3] + "\n")
		_ = f.Close()
		if _, err := os.Stat(args[1]); err == nil {
			os.Exit(1)
		}
		os.Exit(0)
	case "sleep":
		d, _ := time.ParseDuration(args[1])
		time.Sleep(d)
		os.Exit(0)
	case "tree":
		// Starts a grandchild that sleeps, writes both pids to the file, then
		// sleeps itself. A timeout must stop both.
		child := exec.Command(os.Args[0], "-test.run=^TestHelperProcess$", "--", "sleep", "60s")
		child.Env = append(os.Environ(), "AF_CHECK_HELPER=1")
		if err := child.Start(); err != nil {
			os.Exit(4)
		}
		pids := fmt.Sprintf("%d\n%d\n", os.Getpid(), child.Process.Pid)
		if err := os.WriteFile(args[1], []byte(pids), 0o644); err != nil {
			os.Exit(5)
		}
		time.Sleep(60 * time.Second)
		os.Exit(0)
	}
	os.Exit(2)
}

// helperSpec is a Spec that runs this test binary in the given helper mode.
func helperSpec(name string, expect int, mode ...string) Spec {
	return Spec{
		Name:       name,
		Command:    os.Args[0],
		Args:       append([]string{"-test.run=^TestHelperProcess$", "--"}, mode...),
		Timeout:    time.Minute,
		ExpectExit: expect,
	}
}

// helperEnv is what the runner adds to the environment of every helper run.
var helperEnv = []string{"AF_CHECK_HELPER=1"}
