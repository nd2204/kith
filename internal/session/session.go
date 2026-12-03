// Package session runs a command in a pseudo-terminal of its own and keeps
// what it shows, so the TUI can draw it in a box and type into it (PRD 7.8,
// 15.5): a PTY on macOS and Linux, a ConPTY on Windows, read through a
// terminal emulator.
package session

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/vt"
	"github.com/charmbracelet/x/xpty"
)

// stopGrace is how long Stop waits for the command to end once asked to,
// before killing it.
const stopGrace = 5 * time.Second

// drainGrace is how long, once the command has ended, the session keeps
// reading what it printed last: a process it left behind may hold the
// terminal open.
const drainGrace = time.Second

// Session is a command running in a terminal of its own.
type Session struct {
	pty  xpty.Pty
	cmd  *exec.Cmd
	term *vt.SafeEmulator

	// input carries what is typed to the emulator, which encodes it for the
	// terminal's modes: typing never waits on a command that does not read.
	input   chan func()
	changed chan struct{}
	drained chan struct{}
	done    chan struct{}

	mu       sync.Mutex
	status   string
	stopping bool
}

// Start runs cmd in a terminal width cells wide and height lines high;
// cmd's standard streams are the terminal. cleanup, if not nil, runs once
// cmd has ended, however it ended, before Done is closed.
func Start(cmd *exec.Cmd, width, height int, cleanup func()) (*Session, error) {
	p, err := xpty.NewPty(width, height)
	if err != nil {
		return nil, fmt.Errorf("opening a terminal: %w", err)
	}
	controlling(cmd)
	if err := p.Start(cmd); err != nil {
		p.Close()
		return nil, err
	}
	started(p)
	s := &Session{
		pty: p, cmd: cmd, term: vt.NewSafeEmulator(width, height),
		input:   make(chan func(), 256),
		changed: make(chan struct{}, 1),
		drained: make(chan struct{}),
		done:    make(chan struct{}),
	}
	go s.output()
	go s.replies()
	go s.typing()
	go s.wait(cleanup)
	return s, nil
}

// output feeds what the command prints to the emulator.
func (s *Session) output() {
	defer close(s.drained)
	buf := make([]byte, 32*1024)
	for {
		n, err := s.pty.Read(buf)
		if n > 0 {
			_, _ = s.term.Write(buf[:n])
			s.notify()
		}
		if err != nil {
			return
		}
	}
}

// replies passes on to the command what the emulator sends it: keys, and
// answers to the command's queries.
func (s *Session) replies() {
	_, _ = io.Copy(s.pty, s.term)
}

func (s *Session) typing() {
	for {
		select {
		case f := <-s.input:
			f()
		case <-s.done:
			return
		}
	}
}

func (s *Session) wait(cleanup func()) {
	err := xpty.WaitProcess(context.Background(), s.cmd)
	select {
	case <-s.drained:
	case <-time.After(drainGrace):
	}
	_ = s.pty.Close()
	_ = s.term.Close()
	if cleanup != nil {
		cleanup()
	}
	s.mu.Lock()
	s.status = describe(err)
	if s.stopping {
		s.status = "stopped"
	}
	s.mu.Unlock()
	close(s.done)
	s.notify()
}

// describe says how a command ended: "exit 0", "exit 1", "killed: terminated".
func describe(err error) string {
	var exit *exec.ExitError
	switch {
	case err == nil:
		return "exit 0"
	case errors.As(err, &exit):
		if sig := killedBy(exit); sig != "" {
			return "killed: " + sig
		}
		return fmt.Sprintf("exit %d", exit.ExitCode())
	}
	return err.Error()
}

func (s *Session) notify() {
	select {
	case s.changed <- struct{}{}:
	default:
	}
}

// Changed receives when the screen may have changed since it last did.
func (s *Session) Changed() <-chan struct{} { return s.changed }

// Done is closed once the command has ended and its cleanup has run.
func (s *Session) Done() <-chan struct{} { return s.done }

// Exit says how the command ended: "exit 0", "exit 2", "killed: …", or
// "stopped" when Stop ended it; ok is false while it runs.
func (s *Session) Exit() (status string, ok bool) {
	select {
	case <-s.done:
	default:
		return "", false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status, true
}

// Render draws the terminal: its lines, styled with ANSI sequences.
func (s *Session) Render() string { return s.term.Render() }

// Cursor is where the terminal's cursor is; ok is false when the command
// hides it, or has ended.
func (s *Session) Cursor() (x, y int, ok bool) {
	if _, ended := s.Exit(); ended || s.term.CursorHidden() {
		return 0, 0, false
	}
	p := s.term.CursorPosition()
	return p.X, p.Y, true
}

// Key types a key into the command, encoded as a terminal would.
func (s *Session) Key(k tea.KeyPressMsg) {
	s.send(func() { s.term.SendKey(uv.KeyPressEvent(k)) })
}

// Paste pastes text into the command, bracketed when it asked for that.
func (s *Session) Paste(text string) {
	s.send(func() { s.term.Paste(text) })
}

// send queues f for the typing goroutine; a command that stopped reading
// loses keys past what the queue holds rather than freezing the caller.
func (s *Session) send(f func()) {
	select {
	case <-s.done:
	case s.input <- f:
	default:
	}
}

// Resize changes the size of the terminal; the command is told.
func (s *Session) Resize(width, height int) {
	if _, ended := s.Exit(); ended {
		return
	}
	s.term.Resize(width, height)
	_ = s.pty.Resize(width, height)
	s.notify()
}

// Stop ends the command and returns once it has ended and its cleanup has
// run: asked to terminate first, killed if it has not after a few seconds.
// It does nothing on a command that has ended.
func (s *Session) Stop() {
	select {
	case <-s.done:
		return
	default:
	}
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
	terminate(s.cmd)
	select {
	case <-s.done:
	case <-time.After(stopGrace):
		kill(s.cmd)
		<-s.done
	}
}
