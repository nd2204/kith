//go:build windows

package session

import (
	"os/exec"

	"github.com/charmbracelet/x/xpty"
)

func controlling(*exec.Cmd) {}

func started(xpty.Pty) {}

// terminate ends the command: Windows has no signal to ask it first.
func terminate(cmd *exec.Cmd) { _ = cmd.Process.Kill() }

func kill(cmd *exec.Cmd) { _ = cmd.Process.Kill() }

func killedBy(*exec.ExitError) string { return "" }
