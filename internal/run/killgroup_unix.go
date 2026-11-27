//go:build unix

package run

import (
	"os/exec"
	"syscall"
)

// killGroup ends processes the agent left running in its process group,
// so none of them can change the workspace while it is graded.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	// The group is usually gone already, and ESRCH then is the expected
	// answer.
	_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
}
