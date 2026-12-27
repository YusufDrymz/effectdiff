//go:build unix

// Package proc starts and stops whole process groups, so that a service started
// through a shell does not leave its children behind.
package proc

import (
	"os/exec"
	"syscall"
)

// Shell returns a command that runs line in the system shell.
func Shell(line string) *exec.Cmd {
	return exec.Command("sh", "-c", line)
}

// SetGroup gives cmd its own process group. Ctrl-C in the terminal then reaches
// only effectdiff, which decides how the rest is stopped.
func SetGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

// Detach moves cmd to a new session, out of reach of the terminal.
func Detach(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
}

// Terminate asks every process in the group to exit.
func Terminate(pgid int) { _ = syscall.Kill(-pgid, syscall.SIGTERM) }

// Kill ends every process in the group.
func Kill(pgid int) { _ = syscall.Kill(-pgid, syscall.SIGKILL) }

// Alive reports whether the group still has a process.
func Alive(pgid int) bool { return syscall.Kill(-pgid, 0) == nil }
