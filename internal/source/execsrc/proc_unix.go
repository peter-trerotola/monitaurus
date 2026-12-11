//go:build unix

package execsrc

import (
	"os/exec"
	"syscall"
)

// baseEnvKeys is the minimal environment every child gets, before EnvPass.
var baseEnvKeys = []string{"PATH", "HOME", "TMPDIR"}

// shellArgv wraps a shell command line for execution.
func shellArgv(cmd string) []string { return []string{"/bin/sh", "-c", cmd} }

// setProcessGroup puts the child in its own process group, so that signalling
// the group reaches every descendant it spawns rather than only the child.
func setProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setpgid = true
}

// terminateGroup asks the whole process group to exit.
func terminateGroup(cmd *exec.Cmd) { signalGroup(cmd, syscall.SIGTERM) }

// killGroup kills the whole process group unconditionally.
func killGroup(cmd *exec.Cmd) { signalGroup(cmd, syscall.SIGKILL) }

// signalGroup sends sig to the child's process group. A negative pid addresses
// the group, which is how a backgrounded grandchild gets reached too.
func signalGroup(cmd *exec.Cmd, sig syscall.Signal) {
	if cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	if err := syscall.Kill(-pid, sig); err != nil {
		// No group (the setpgid never took effect): fall back to the
		// child alone. Errors beyond that mean it is already gone.
		_ = syscall.Kill(pid, sig)
	}
}
