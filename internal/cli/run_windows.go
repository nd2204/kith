//go:build windows

package cli

import (
	"io"
	"os"
	"os/exec"
	"strings"
)

// Ctrl-C reaches every process attached to the console, child included:
// kith only has to outlive it and wait.
var forwardedSignals = []os.Signal{os.Interrupt}

// shellCommand runs a Named command's line with PowerShell: pwsh when
// installed, else Windows PowerShell.
func shellCommand(line string) *exec.Cmd {
	ps := "powershell.exe"
	if p, err := exec.LookPath("pwsh.exe"); err == nil {
		ps = p
	}
	return exec.Command(ps, "-NoLogo", "-NoProfile", "-Command", line)
}

// shellQuote quotes s as one PowerShell word.
func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

func shouldForward(os.Signal, io.Reader) bool { return false }

func killedBy(*os.ProcessState) os.Signal { return nil }

func raise(os.Signal) int { return 1 }
