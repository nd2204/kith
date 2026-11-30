//go:build !windows

package cli

import (
	"io"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

var forwardedSignals = []os.Signal{syscall.SIGINT, syscall.SIGTERM}

// shellCommand runs a Named command's line with sh -c.
func shellCommand(line string) *exec.Cmd { return exec.Command("/bin/sh", "-c", line) }

// shellQuote quotes s as one sh word.
func shellQuote(s string) string {
	if s != "" && strings.Trim(s, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./=:,+@%") == "" {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// shouldForward reports whether kith passes sig on to its child. Ctrl-C on
// the terminal already sends SIGINT to the whole foreground process group,
// child included; forwarding it too would deliver it twice, which many tools
// read as "force quit".
func shouldForward(sig os.Signal, stdin io.Reader) bool {
	if sig != syscall.SIGINT {
		return true
	}
	f, ok := stdin.(*os.File)
	if !ok {
		return true
	}
	fg, err := unix.IoctlGetInt(int(f.Fd()), unix.TIOCGPGRP)
	return err != nil || fg != unix.Getpgrp()
}

// killedBy is the signal that ended a process, or nil.
func killedBy(state *os.ProcessState) os.Signal {
	if ws, ok := state.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return ws.Signal()
	}
	return nil
}

// raise ends kith with sig, as its child ended, so whoever started kith
// sees the same thing. Should kith survive it, the shell convention
// 128+signal is the exit code.
func raise(sig os.Signal) int {
	s := sig.(syscall.Signal)
	signal.Reset(s)
	_ = syscall.Kill(os.Getpid(), s)
	time.Sleep(100 * time.Millisecond)
	return 128 + int(s)
}
