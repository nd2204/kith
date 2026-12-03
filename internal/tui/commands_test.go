package tui_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/nd2204/kith/internal/tui"
)

// fakeSession is a Named command running in a terminal, held in memory: it
// shows its name, then every key typed into it, as a shell echoes them.
type fakeSession struct {
	name          string
	typed         []string
	pasted        string
	width, height int
	stopped       bool
	exit          string
	ended         bool
}

func (s *fakeSession) Render() string {
	return "$ " + s.name + "\n" + strings.Join(s.typed, "") + s.pasted
}

func (s *fakeSession) Cursor() (int, int, bool) { return 0, 1, !s.ended }

func (s *fakeSession) Key(k tea.KeyPressMsg) { s.typed = append(s.typed, k.String()) }

func (s *fakeSession) Paste(text string) { s.pasted += text }

func (s *fakeSession) Resize(w, h int) { s.width, s.height = w, h }

func (s *fakeSession) Changed() <-chan struct{} { return nil }

func (s *fakeSession) Done() <-chan struct{} { return nil }

func (s *fakeSession) Exit() (string, bool) { return s.exit, s.ended }

func (s *fakeSession) Stop() {
	if !s.ended {
		s.stopped, s.ended, s.exit = true, true, "stopped"
	}
}

func (f *fake) Commands(id string) (string, []tui.Command, error) {
	p := f.project(id)
	active := ""
	for _, c := range p.Configs {
		if c.Active {
			active = c.Name
		}
	}
	cmds := slices.Clone(p.Commands)
	for i := range cmds {
		cmds[i].Blocked = f.blocked[cmds[i].Name]
	}
	return active, cmds, nil
}

func (f *fake) Start(id, name string, width, height int) (tui.Session, []string, error) {
	if f.startErr != nil {
		return nil, nil, f.startErr
	}
	s := &fakeSession{name: name, width: width, height: height}
	f.sessions = append(f.sessions, s)
	return s, []string{"warning: 1 key in Conflict"}, nil
}

// runCommand opens the sheet with r and runs the Named command on row i.
func (d *driver) runCommand(i int) {
	d.press("r")
	for range i {
		d.press("j")
	}
	d.press("enter")
}

func TestHeaderOffersRunNextToTheConfig(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.wantHeader("[c] dev ● active   [r] run · 2 commands")
	d.wantNoHeader("run on")
	// The tabs are only tabs.
	d.wantNoLine("[1] Secrets", "commands")

	// Commands run with the Active config, whatever the Config in view.
	d.press("c", "j", "j", "enter")
	d.wantHeader("[c] stg   [r] run on dev · 2 commands")
}

func TestHeaderNamesTheConfigFromKithYAMLWithoutAnActiveConfig(t *testing.T) {
	f := newFake()
	for i := range f.world.Projects[0].Configs {
		f.world.Projects[0].Configs[i].Active = false
	}
	f.world.Projects[0].RunConfig = "stg"
	d := start(t, f)
	d.press("c", "enter")
	d.wantHeader("[c] dev   [r] run on stg · 2 commands")
	d.press("c", "j", "j", "enter")
	d.wantHeader("[c] stg   [r] run · 2 commands")
}

func TestHeaderCountsRunningSessions(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.runCommand(0)
	// esc goes back to the list, esc again hides the sheet.
	d.press("esc", "esc")
	d.wantHeader("[r] run · ● 1 running")
	if f.sessions[0].stopped {
		t.Fatal("hiding the sheet stopped the session")
	}
	// The sheet opens again on the session list; the session still runs.
	d.press("r")
	d.wantLine("● debug")
	// r on the list hides it too.
	d.press("r")
	d.wantNoLine("SESSIONS")
}

func TestANarrowHeaderKeepsRun(t *testing.T) {
	d := start(t, newFake())
	d.press("c", "j", "j", "enter")
	d.send(tea.WindowSizeMsg{Width: 44, Height: 30})
	d.wantHeader("[c] stg", "[r] run on dev")
	d.wantNoHeader("commands")
	d.send(tea.WindowSizeMsg{Width: 38, Height: 30})
	d.wantHeader("[c] stg", "[r] run")
	d.wantNoHeader("on dev")
}

func TestRIsTheHistorysOwnInThePanel(t *testing.T) {
	f := withConflict(newFake())
	d := start(t, f)
	d.press("j", "h")
	d.press("r")
	d.wantNoLine("Commands", "run with")
}

func TestSheetListsCommandsWithTheActiveConfig(t *testing.T) {
	f := newFake()
	f.blocked = map[string]string{"deploy": `runs only in stg; config "dev" is in dev`}
	d := start(t, f)
	// Viewing stg does not change what commands run with.
	d.press("c", "j", "j", "enter")
	d.press("r")
	d.wantLine("Commands", "run with ● dev")
	d.wantLine("debug", "Run the app")
	d.wantLine("deploy", "⊘ runs only in stg")

	d.press("j", "enter")
	if len(f.sessions) != 0 {
		t.Fatalf("a blocked command ran: %v", f.sessions)
	}
	d.wantLine("Commands", "run with ● dev")
}

func TestEnterRunsTheCommandInTheSheetAndKeysGoToIt(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.runCommand(0)
	if len(f.sessions) != 1 || f.sessions[0].name != "debug" {
		t.Fatalf("sessions = %v, want debug", f.sessions)
	}
	d.wantLine("$ debug")
	// What Start would have printed on stderr goes to Activity.
	d.press("esc", "esc")
	d.wantLine("· warning: 1 key in Conflict")
	d.press("r", "enter")

	// q, r, !, ctrl+c and the keys of the TUI belong to the command.
	d.press("r", "q", "s", "1", "!")
	d.send(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	d.send(tea.PasteMsg{Content: "pasted"})
	if d.quit {
		t.Fatal("a key typed into the session quit the TUI")
	}
	if got := f.sessions[0].typed; !slices.Equal(got, []string{"r", "q", "s", "1", "!", "ctrl+c"}) {
		t.Fatalf("typed = %q", got)
	}
	d.wantLine("rqs1!ctrl+cpasted")
	if f.synced != 0 {
		t.Fatal("s typed into the session synced")
	}
}

func TestSessionFillsTheSheetAndFollowsTheTerminalSize(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.runCommand(0)
	s := f.sessions[0]
	// 120×36: the sheet leaves a column on each side and the header and key
	// bar; its border and the row of sessions take the rest.
	if s.width != 116 || s.height != 30 {
		t.Fatalf("terminal is %d×%d, want 116×30", s.width, s.height)
	}
	d.send(tea.WindowSizeMsg{Width: 100, Height: 30})
	if s.width != 96 || s.height != 24 {
		t.Fatalf("terminal is %d×%d after a resize, want 96×24", s.width, s.height)
	}
	v := d.m.View()
	if v.Cursor == nil {
		t.Fatal("no cursor for the session")
	}
	// Row 1 of the terminal, under the header, the border and the row of
	// sessions with its rule: line 5.
	if v.Cursor.X != 2 || v.Cursor.Y != 5 {
		t.Fatalf("cursor at %d,%d, want 2,5", v.Cursor.X, v.Cursor.Y)
	}
}

func TestXStopsAndClosesTheSession(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.runCommand(0)
	d.press("x")
	if !f.sessions[0].stopped {
		t.Fatal("x did not stop the session")
	}
	d.wantLine("Commands", "run with ● dev")
	d.wantNoLine("● debug")
	d.press("esc")
	d.wantNoLine("running")
	d.wantLine("·", "Stopped debug")
}

func TestXOnTheListClosesTheSessionOnItsRow(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.runCommand(0)
	d.press("esc")
	d.wantLine("SESSIONS")
	d.press("x")
	if !f.sessions[0].stopped {
		t.Fatal("x on the session row did not stop it")
	}
	d.wantNoLine("debug · dev")
}

func TestTwoSessionsRunSideBySide(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.runCommand(0)
	// esc goes back to the sessions, on the one left; tab to the commands.
	d.press("esc", "tab", "j", "enter")
	if len(f.sessions) != 2 {
		t.Fatalf("sessions = %d, want 2", len(f.sessions))
	}
	d.wantLine("$ deploy")
	d.wantLine("debug", "deploy")
	d.press("[")
	d.wantLine("$ debug")
	d.press("z")
	d.press("]")
	d.wantLine("$ deploy")
	d.press("]")
	d.wantLine("$ debug")
	if !slices.Equal(f.sessions[0].typed, []string{"z"}) || len(f.sessions[1].typed) != 0 {
		t.Fatalf("typed: debug %q, deploy %q", f.sessions[0].typed, f.sessions[1].typed)
	}
	d.press("esc", "esc")
	d.wantHeader("● 2 running")
}

func TestAnEndedSessionStaysWithHowItEnded(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.runCommand(0)
	f.sessions[0].ended, f.sessions[0].exit = true, "exit 1"
	d.wantLine("○ debug · dev · exit 1")
	d.press("esc")
	d.wantLine("debug", "exit 1")
	d.press("esc")
	d.wantNoLine("running")
	d.wantLine("✗", "debug ended: exit 1")
	// Opening an ended session shows what it printed; keys go nowhere.
	d.press("r", "j", "j", "enter", "r")
	d.wantLine("$ debug")
	if len(f.sessions[0].typed) != 0 {
		t.Fatalf("typed into an ended session: %q", f.sessions[0].typed)
	}
}

func TestSheetMarksTheConfigOnlyWhenItIsTheActiveConfig(t *testing.T) {
	f := newFake()
	for i := range f.world.Projects[0].Configs {
		f.world.Projects[0].Configs[i].Active = false
	}
	d := start(t, f)
	d.press("r")
	d.wantLine("Commands", "run with")
	d.wantNoLine("●")
}

func TestAFailedStartShowsInTheSheet(t *testing.T) {
	f := newFake()
	f.startErr = errors.New(`missing keys required by kith.yaml: SENTRY_DSN`)
	d := start(t, f)
	d.runCommand(0)
	d.wantLine("✗", "missing keys required by kith.yaml")
	d.wantLine("Commands", "run with ● dev")
}

func TestKeyBarFollowsTheSheet(t *testing.T) {
	d := start(t, newFake())
	d.press("r")
	d.wantLine("enter", "run", "esc/r", "hide")
	d.press("enter")
	d.wantLine("[ ]", "session", "x", "stop & close", "esc", "list")
	d.wantNoLine("hide")
	d.wantNoLine("q quit")
}

// withCommands gives vet45 a third Named command, seed, described by "app"
// like debug.
func withCommands(f *fake) *fake {
	p := &f.world.Projects[0]
	p.Commands = append(p.Commands, tui.Command{Name: "seed", Run: "./seed", Description: "Fill the app with samples"})
	return f
}

func TestSlashFiltersCommandsByNameAndDescription(t *testing.T) {
	f := withCommands(newFake())
	d := start(t, f)
	d.press("r")
	d.wantLine("/ filter")
	// By description: debug runs the app, seed fills it.
	d.press("/", "a", "p", "p")
	d.wantLine("/ app")
	d.wantLine("debug", "Run the app")
	d.wantLine("seed", "Fill the app")
	d.wantNoLine("deploy")
	// j and k are letters while filtering; arrows move.
	d.press("backspace", "backspace", "backspace", "s", "e", "e")
	d.wantLine("/ see")
	d.wantLine("seed")
	d.wantNoLine("debug")
	d.press("enter")
	if len(f.sessions) != 1 || f.sessions[0].name != "seed" {
		t.Fatalf("sessions = %v, want seed", f.sessions)
	}
}

func TestFilterMovesWithArrowsAndSaysWhenNothingMatches(t *testing.T) {
	f := withCommands(newFake())
	d := start(t, f)
	d.press("r", "/", "e")
	// debug, deploy and seed all hold an e.
	d.press("down", "down", "up", "enter")
	if len(f.sessions) != 1 || f.sessions[0].name != "deploy" {
		t.Fatalf("sessions = %v, want deploy", f.sessions)
	}
	d.press("esc", "tab", "/", "z", "z", "z")
	d.wantLine("no command matches", "zzz")
	d.press("enter")
	if len(f.sessions) != 1 {
		t.Fatal("enter ran something though nothing matches")
	}
}

func TestEscClearsTheFilterThenHides(t *testing.T) {
	d := start(t, withCommands(newFake()))
	d.press("r", "/", "s", "e", "e", "d")
	d.wantNoLine("debug")
	d.press("esc")
	d.wantLine("/ filter")
	d.wantLine("debug")
	d.press("esc")
	d.wantNoLine("/ filter")
}

func TestKeyBarWhileFiltering(t *testing.T) {
	d := start(t, newFake())
	d.press("r", "/")
	d.wantLine("type", "filter", "↑↓", "move", "enter", "run", "esc", "clear")
	d.wantNoLine("q quit")
}

func TestTabJumpsBetweenCommandsAndSessions(t *testing.T) {
	d := start(t, newFake())
	d.runCommand(0)
	d.runCommandAgainFromTheSessions(1)
	// esc lands on the sessions, on the one left.
	d.press("esc", "k", "enter")
	d.wantLine("$ debug")
	d.press("esc", "tab", "tab", "j", "enter")
	d.wantLine("$ deploy")
	// The sheet opens again on the column last used.
	d.press("esc", "esc", "r", "enter")
	d.wantLine("$ deploy")
}

// runCommandAgainFromTheSessions goes from a session back to the commands
// and runs the one on row i.
func (d *driver) runCommandAgainFromTheSessions(i int) {
	d.press("esc", "tab")
	for range 4 {
		d.press("k")
	}
	for range i {
		d.press("j")
	}
	d.press("enter")
}

func TestEnterOnARunningCommandRunsAnotherOne(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.runCommand(0)
	d.runCommandAgainFromTheSessions(0)
	if len(f.sessions) != 2 || f.sessions[1].name != "debug" {
		t.Fatalf("sessions = %v, want debug twice", f.sessions)
	}
	d.press("esc", "tab")
	d.wantLine("●2 debug")
	d.wantHeader("● 2 running")
	// The second run is told apart from the first.
	d.wantLine("● debug · dev")
	d.wantLine("● debug #2 · dev")
}

func TestANarrowSheetShowsOneColumnAtATime(t *testing.T) {
	d := start(t, newFake())
	d.runCommand(0)
	d.send(tea.WindowSizeMsg{Width: 60, Height: 30})
	d.press("esc", "tab")
	d.wantLine("debug", "Run the app")
	d.wantNoLine("SESSIONS")
	d.press("tab")
	d.wantLine("SESSIONS")
	d.wantNoLine("Run the app")
}
