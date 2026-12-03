//go:build !windows

package session

import (
	"os/exec"
	"syscall"

	"github.com/charmbracelet/x/xpty"
)

// controlling makes the terminal cmd's controlling terminal, in a session
// of its own: Ctrl-C typed into it interrupts cmd and what it started, not
// kith.
func controlling(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
	cmd.SysProcAttr.Setctty = true
}

// started lets go of kith's end of the command's side of the terminal, so
// reading stops once the command and its children are gone.
func started(p xpty.Pty) {
	if u, ok := p.(*xpty.UnixPty); ok {
		_ = u.Slave().Close()
	}
}

// terminate asks the command, and every process of its group, to end.
func terminate(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }

func kill(cmd *exec.Cmd) { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }

// killedBy is the signal that ended a process, or "".
func killedBy(exit *exec.ExitError) string {
	if ws, ok := exit.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return ws.Signal().String()
	}
	return ""
}
