// Package proc starts and stops whole process trees, so that a service started
// through a shell does not leave its children behind.
package proc

import (
	"os/exec"
	"strconv"
	"strings"
	"syscall"
)

const detachedProcess = 0x00000008

// Shell returns a command that runs line in the system shell.
func Shell(line string) *exec.Cmd {
	cmd := exec.Command("cmd")
	// cmd.exe does not follow the quoting rules os/exec applies to arguments.
	cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `cmd /S /C "` + line + `"`}
	return cmd
}

// SetGroup gives cmd its own process group.
func SetGroup(cmd *exec.Cmd) { addFlags(cmd, syscall.CREATE_NEW_PROCESS_GROUP) }

// Detach moves cmd away from the console.
func Detach(cmd *exec.Cmd) { addFlags(cmd, syscall.CREATE_NEW_PROCESS_GROUP|detachedProcess) }

func addFlags(cmd *exec.Cmd, flags uint32) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.CreationFlags |= flags
}

// Terminate ends the process tree. Windows has no polite way to ask a console
// process in another group to exit.
func Terminate(pid int) { Kill(pid) }

// Kill ends the process tree.
func Kill(pid int) {
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
}

// Alive reports whether the process still exists.
func Alive(pid int) bool {
	out, err := exec.Command("tasklist", "/NH", "/FI", "PID eq "+strconv.Itoa(pid)).Output()
	return err == nil && strings.Contains(string(out), strconv.Itoa(pid))
}
