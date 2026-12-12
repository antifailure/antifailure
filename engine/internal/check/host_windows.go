//go:build windows

package check

import "os/exec"

// configureProcessGroup on Windows stops the direct child only. There is no
// process group to address with a kill, so a grandchild of a timed out check
// can outlive it there. The unix build is the one that stops the whole tree.
func configureProcessGroup(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return cmd.Process.Kill()
	}
}
