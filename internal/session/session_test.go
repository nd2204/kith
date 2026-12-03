package session_test

import (
	"os/exec"
	"runtime"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nd2204/kith/internal/session"
)

// shell runs line the way a Named command runs: sh -c, or PowerShell.
func shell(line string) *exec.Cmd {
	if runtime.GOOS == "windows" {
		return exec.Command("powershell.exe", "-NoLogo", "-NoProfile", "-Command", line)
	}
	return exec.Command("/bin/sh", "-c", line)
}

// screen is what the terminal shows, colours stripped.
func screen(s *session.Session) string { return ansi.Strip(s.Render()) }

// waitFor waits until the screen holds want.
func waitFor(t *testing.T, s *session.Session, want string) {
	t.Helper()
	// PowerShell can take long to start on a cold CI runner.
	deadline := time.After(30 * time.Second)
	for !strings.Contains(screen(s), want) {
		select {
		case <-s.Changed():
		case <-s.Done():
			if !strings.Contains(screen(s), want) {
				t.Fatalf("the command ended without showing %q:\n%s", want, screen(s))
			}
		case <-deadline:
			t.Fatalf("the screen never showed %q:\n%s", want, screen(s))
		}
	}
}

func typeText(s *session.Session, text string) {
	for _, r := range text {
		s.Key(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func waitDone(t *testing.T, s *session.Session) {
	t.Helper()
	select {
	case <-s.Done():
	case <-time.After(30 * time.Second):
		t.Fatalf("the command never ended:\n%s", screen(s))
	}
}

func TestKeysReachTheCommand(t *testing.T) {
	line := `printf 'name? '; read n; echo "hi $n"`
	if runtime.GOOS == "windows" {
		line = `Write-Output 'name?'; $n = [Console]::ReadLine(); Write-Output "hi $n"`
	}
	s, err := session.Start(shell(line), 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	waitFor(t, s, "name?")
	typeText(s, "bob")
	s.Key(tea.KeyPressMsg{Code: tea.KeyEnter})
	waitFor(t, s, "hi bob")
	waitDone(t, s)
	if status, ok := s.Exit(); !ok || status != "exit 0" {
		t.Errorf("Exit() = %q, %v; want exit 0", status, ok)
	}
}

func TestStopEndsTheCommandThenCleansUp(t *testing.T) {
	line := `echo ready; sleep 600`
	if runtime.GOOS == "windows" {
		line = `Write-Output ready; Start-Sleep 600`
	}
	cleaned := make(chan struct{})
	s, err := session.Start(shell(line), 80, 24, func() { close(cleaned) })
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, s, "ready")
	if _, ok := s.Exit(); ok {
		t.Fatal("Exit() says ended while the command runs")
	}
	s.Stop()
	select {
	case <-cleaned:
	default:
		t.Fatal("Stop returned before the cleanup ran")
	}
	if status, _ := s.Exit(); status != "stopped" {
		t.Errorf("Exit() = %q, want stopped", status)
	}
	s.Stop() // a second time does nothing
}

func TestCtrlCInterruptsTheCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Ctrl-C on a ConPTY is a console event, not a signal")
	}
	s, err := session.Start(shell(`trap 'echo caught; exit 3' INT; echo ready; while :; do sleep 1; done`), 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	waitFor(t, s, "ready")
	s.Key(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	waitFor(t, s, "caught")
	waitDone(t, s)
	if status, _ := s.Exit(); status != "exit 3" {
		t.Errorf("Exit() = %q, want exit 3", status)
	}
}

func TestResizeTellsTheCommand(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("stty is Unix")
	}
	s, err := session.Start(shell(`stty size; read _; stty size`), 80, 24, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	waitFor(t, s, "24 80")
	s.Resize(60, 20)
	s.Key(tea.KeyPressMsg{Code: tea.KeyEnter})
	waitFor(t, s, "20 60")
}
