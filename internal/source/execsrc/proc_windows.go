//go:build windows

package execsrc

import (
	"os/exec"
	"syscall"
)

// baseEnvKeys is the minimal environment every child gets, before EnvPass.
// Windows needs a little more than unix for a child to be usable at all.
var baseEnvKeys = []string{
	"PATH", "HOME", "TMPDIR",
	"SystemRoot", "SystemDrive", "ComSpec", "TEMP", "TMP", "USERPROFILE", "PATHEXT",
}

// shellArgv wraps a shell command line for execution.
func shellArgv(cmd string) []string { return []string{"cmd", "/C", cmd} }

// setProcessGroup gives the child its own console process group, which is the
// closest Windows analogue of a unix process group.
func setProcessGroup(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= syscall.CREATE_NEW_PROCESS_GROUP
}

// terminateGroup stops the child. Windows has no SIGTERM, and killing a whole
// tree there needs a job object, so this kills the child only; grandchildren
// it spawned may outlive it.
func terminateGroup(cmd *exec.Cmd) { killGroup(cmd) }

// killGroup kills the child unconditionally.
func killGroup(cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	_ = cmd.Process.Kill()
}
