//go:build !windows

package check

import (
	"os"
	"os/exec"
	"syscall"
)

// configureProcessGroup starts the check in its own process group and makes a
// timeout stop the whole group. A test command that spawns a worker and then
// hangs leaves the worker holding the output pipe; killing only the direct child
// would leave the wait waiting on a process nothing will stop, and the worker
// would keep running after the report said the check was over.
func configureProcessGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		// A negative pid addresses the process group. If the group is already
		// gone the direct child may still be there, so fall back to it.
		if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
			return cmd.Process.Kill()
		}
		return nil
	}
}

// signalOf names the signal that ended the process, or is empty when it exited.
func signalOf(p *os.ProcessState) string {
	if ws, ok := p.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return ws.Signal().String()
	}
	return ""
}
