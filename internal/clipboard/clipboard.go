// Package clipboard puts text on the system clipboard through the command
// the system has for it: pbcopy, clip.exe, wl-copy, xclip or xsel. The TUI
// also sends the text to the terminal as OSC 52, which reaches the
// clipboard over SSH; this covers terminals that do not take OSC 52, such
// as Terminal.app (PRD 15.6).
package clipboard

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
)

// ErrNone is returned on a system with no clipboard command at hand: a
// Linux machine with no display, as over SSH.
var ErrNone = errors.New("no system clipboard here")

// Write puts text on the system clipboard.
func Write(text string) error {
	cs := commands(runtime.GOOS, os.Getenv)
	if len(cs) == 0 {
		return ErrNone
	}
	var missing []string
	for _, c := range cs {
		path, err := exec.LookPath(c[0])
		if err != nil {
			missing = append(missing, c[0])
			continue
		}
		cmd := exec.Command(path, c[1:]...)
		cmd.Stdin = strings.NewReader(text)
		if out, err := cmd.CombinedOutput(); err != nil {
			if msg := strings.TrimSpace(string(out)); msg != "" {
				return fmt.Errorf("%s: %w: %s", c[0], err, msg)
			}
			return fmt.Errorf("%s: %w", c[0], err)
		}
		return nil
	}
	return fmt.Errorf("%w: install %s", ErrNone, strings.Join(missing, " or "))
}

// commands are the commands to try on goos, in order, with the environment
// getenv reads: on Linux, those of the display in use.
func commands(goos string, getenv func(string) string) [][]string {
	switch goos {
	case "darwin":
		return [][]string{{"pbcopy"}}
	case "windows":
		return [][]string{{"clip.exe"}}
	}
	var out [][]string
	if getenv("WAYLAND_DISPLAY") != "" {
		out = append(out, []string{"wl-copy"})
	}
	if getenv("DISPLAY") != "" || getenv("WAYLAND_DISPLAY") != "" {
		// XWayland serves X clients on a Wayland desktop too.
		out = append(out, []string{"xclip", "-selection", "clipboard"}, []string{"xsel", "--clipboard", "--input"})
	}
	return out
}
