package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// sheet is the Named command sheet that r opens over the screen (PRD
// 15.5): the commands, then the sessions, or one session filling it.
type sheet struct {
	open bool
	// view is the session filling the sheet; nil shows the list.
	view *running
	// cursor is the row of the list: a command, then a session.
	cursor int
	// config is the Config the commands run with; commands as Backend.Commands
	// returned them when the sheet opened.
	config   string
	commands []Command
	// err is why the last command could not start, or the list be read.
	err error
}

// running is a Named command started from the sheet.
type running struct {
	name, config string
	s            Session
	// told is set once Activity says it ended.
	told bool
}

func (r *running) label() string { return r.name + " · " + r.config }

// sessionChanged is sent when a session's screen may have changed, or it
// ended.
type sessionChanged struct{ r *running }

// stopped is sent once a session closed with x has ended.
type stopped struct{ r *running }

// openSheet opens the sheet on the list of the Project in view.
func (m *Model) openSheet() {
	m.sheet.open, m.sheet.view, m.sheet.err = true, nil, nil
	p, ok := m.selectedProject()
	if !ok {
		return
	}
	m.sheet.config, m.sheet.commands, m.sheet.err = m.b.Commands(p.ID)
	m.sheet.cursor = clamp(m.sheet.cursor, len(m.sheet.commands)+len(m.sessions))
}

// terminalSize is the size of a session's terminal: the sheet leaves a
// column on each side, the header and the key bar; its border and the row
// of sessions take the rest.
func (m *Model) terminalSize() (int, int) {
	return max(1, m.width-4), max(1, m.height-6)
}

// running counts the sessions whose command still runs.
func (m *Model) runningCount() int {
	n := 0
	for _, r := range m.sessions {
		if _, ended := r.s.Exit(); !ended {
			n++
		}
	}
	return n
}

// reap tells Activity about the sessions that ended by themselves.
func (m *Model) reap() {
	for _, r := range m.sessions {
		status, ended := r.s.Exit()
		if !ended || r.told {
			continue
		}
		r.told = true
		k := markNote
		if status != "exit 0" {
			k = markError
		}
		m.log(k, "%s ended: %s", r.name, status)
	}
}

// watch waits for r's screen to change; Run's model only, as a test drives
// the model without waiting.
func (m *Model) watch(r *running) tea.Cmd {
	if !m.live {
		return nil
	}
	return func() tea.Msg {
		select {
		case <-r.s.Changed():
		case <-r.s.Done():
		}
		return sessionChanged{r}
	}
}

// pressSheet handles a key while the sheet is open.
func (m Model) pressSheet(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if r := m.sheet.view; r != nil {
		switch key {
		case "esc":
			m.sheet.view = nil
			m.sheet.cursor = len(m.sheet.commands) + slices.Index(m.sessions, r)
		case "[", "]":
			d := 1
			if key == "[" {
				d = -1
			}
			i := slices.Index(m.sessions, r)
			m.sheet.view = m.sessions[(i+d+len(m.sessions))%len(m.sessions)]
		case "x":
			return m, m.closeSession(r)
		default:
			if _, ended := r.s.Exit(); !ended {
				r.s.Key(msg)
			}
		}
		return m, nil
	}
	n := len(m.sheet.commands) + len(m.sessions)
	switch key {
	case "ctrl+c", "q":
		return m, tea.Quit
	case "esc", "r":
		m.sheet.open = false
	case "j", "down":
		m.sheet.cursor = clamp(m.sheet.cursor+1, n)
	case "k", "up":
		m.sheet.cursor = clamp(m.sheet.cursor-1, n)
	case "x":
		if i := m.sheet.cursor - len(m.sheet.commands); i >= 0 && i < len(m.sessions) {
			return m, m.closeSession(m.sessions[i])
		}
	case "enter":
		if m.sheet.cursor < len(m.sheet.commands) {
			return m, m.startCommand(m.sheet.commands[m.sheet.cursor])
		}
		if i := m.sheet.cursor - len(m.sheet.commands); i < len(m.sessions) {
			m.sheet.view = m.sessions[i]
		}
	}
	return m, nil
}

// startCommand runs c in a session filling the sheet.
func (m *Model) startCommand(c Command) tea.Cmd {
	if c.Blocked != "" {
		return nil
	}
	p, _ := m.selectedProject()
	w, h := m.terminalSize()
	s, notes, err := m.b.Start(p.ID, c.Name, w, h)
	m.notes(notes)
	m.sheet.err = err
	if err != nil {
		m.fail(err)
		return nil
	}
	r := &running{name: c.Name, config: m.sheet.config, s: s}
	m.sessions = append(m.sessions, r)
	m.sheet.view = r
	m.log(markNote, "Started %s with %s", c.Name, m.sheet.config)
	return m.watch(r)
}

// closeSession stops r, without waiting, and takes it off the sheet.
func (m *Model) closeSession(r *running) tea.Cmd {
	i := slices.Index(m.sessions, r)
	m.sessions = slices.Delete(m.sessions, i, i+1)
	m.sheet.view = nil
	m.sheet.cursor = clamp(m.sheet.cursor, len(m.sheet.commands)+len(m.sessions))
	if _, ended := r.s.Exit(); ended {
		return nil
	}
	m.stopping = append(m.stopping, r)
	return func() tea.Msg {
		r.s.Stop()
		return stopped{r}
	}
}

// stopSessions stops every command still running and waits for them.
func (m *Model) stopSessions() {
	done := make(chan struct{})
	all := append(slices.Clone(m.sessions), m.stopping...)
	for _, r := range all {
		go func() {
			r.s.Stop()
			done <- struct{}{}
		}()
	}
	for range all {
		<-done
	}
}

// runVariants are what the header says of Named commands after the Config
// in view c of p, the fullest first: "[r] run on dev · 5 commands", without
// the count, then "[r] run" alone. None when there is nothing to run or
// say: no command, none running, and run uses the Config in view.
func (m Model) runVariants(p Project, c Config) []string {
	runs := p.RunConfig
	if runs == "" {
		if i := slices.IndexFunc(p.Configs, func(c Config) bool { return c.Active }); i >= 0 {
			runs = p.Configs[i].Name
		}
	}
	on := ""
	if runs != "" && runs != c.Name {
		// Commands run with their Config, not the one in view.
		on = " on " + runs
	}
	tail := ""
	if n := m.runningCount(); n > 0 {
		tail = styleFaint.Render(" · ") + styleFocused.Render(fmt.Sprintf("● %d running", n))
	} else if n := len(p.Commands); n > 0 {
		tail = styleFaint.Render(fmt.Sprintf(" · %d %s", n, plural(n, "command", "commands")))
	}
	if on == "" && tail == "" {
		return nil
	}
	base := "   " + styleFaint.Render("[r]") + " run"
	return []string{base + styleFaint.Render(on) + tail, base + styleFaint.Render(on), base}
}

// sheetLines draws the sheet over lines, the whole screen.
func (m Model) sheetLines(lines []string) []string {
	if m.sheet.view != nil {
		// The columns either side of the sheet are blank, not the screen
		// under it peeking through.
		box := m.sessionBox()
		for i, b := range box {
			box[i] = " " + b + " "
		}
		return overlay(lines, box, 1, 0, m.width)
	}
	pw := min(m.width-4, 72)
	return overlay(lines, m.listBox(pw), 3, max(0, (m.width-pw)/2), pw)
}

// listBox is the sheet listing the commands and the sessions, pw wide
// with its border.
func (m Model) listBox(pw int) []string {
	inner := pw - 4
	// The Config may come from kith.yaml or KITH_CONFIG rather than be the
	// Active config: only that one has the dot.
	config := styleBold.Render(m.sheet.config)
	if slices.ContainsFunc(m.configs(), func(c Config) bool { return c.Active && c.Name == m.sheet.config }) {
		config = styleFocused.Render("● " + m.sheet.config)
	}
	box := []string{styleTitle.Render("Commands") + styleFaint.Render(" · run with ") + config, ""}
	if len(m.sheet.commands) == 0 {
		p, _ := m.selectedProject()
		if p.Setup == "" {
			box = append(box, styleFaint.Render("No kith.yaml names "+p.Slug+"."))
		} else {
			box = append(box, styleFaint.Render("No Named commands in "+p.Setup+"."))
		}
	}
	nameWidth := 0
	for _, c := range m.sheet.commands {
		nameWidth = max(nameWidth, ansi.StringWidth(c.Name))
	}
	for i, c := range m.sheet.commands {
		name, hint := c.Name, styleFaint.Render(c.Description)
		if c.Blocked != "" {
			name, hint = styleFaint.Render(c.Name), styleFaint.Render("⊘ "+c.Blocked)
		} else if i == m.sheet.cursor {
			name = styleBold.Render(name)
		}
		box = append(box, cursor(fit(pad(name, nameWidth)+"  "+hint, inner-2), i == m.sheet.cursor))
	}
	if len(m.sessions) > 0 {
		box = append(box, "", styleFaint.Render("SESSIONS"))
		for i, r := range m.sessions {
			mark, status := styleFocused.Render("●"), styleFaint.Render("running")
			if s, ended := r.s.Exit(); ended {
				mark, status = styleFaint.Render("○"), styleFaint.Render(s)
			}
			row := cursor(mark+" "+r.label(), len(m.sheet.commands)+i == m.sheet.cursor)
			box = append(box, pad(row, inner-ansi.StringWidth(status))+status)
		}
	}
	if m.sheet.err != nil {
		box = append(box, "")
		for _, l := range wrapCells(m.sheet.err.Error(), inner-2) {
			box = append(box, styleError.Render("✗ "+l))
		}
	}
	return frame(box, pw, 1)
}

// sessionBox is the sheet filled by the session in view: a row naming
// every session, the one in view reversed, then its terminal.
func (m Model) sessionBox() []string {
	pw := m.width - 2
	var tabs []string
	for _, r := range m.sessions {
		// How a session ended shows on its own tab.
		t := " ● " + r.label() + " "
		if status, ended := r.s.Exit(); ended {
			t = " ○ " + r.label() + " · " + status + " "
		}
		if r == m.sheet.view {
			tabs = append(tabs, styleSelected.Render(t))
		} else {
			tabs = append(tabs, styleFaint.Render(t))
		}
	}
	box := []string{strings.Join(tabs, " "), rule(pw - 2)}
	_, h := m.terminalSize()
	screen := strings.Split(m.sheet.view.s.Render(), "\n")
	for i := range h {
		box = append(box, at(screen, i)+"\x1b[m")
	}
	return frame(box, pw, 0)
}

// sessionCursor is where the cursor of the session in view is on the
// screen; ok is false when there is none to show.
func (m Model) sessionCursor() (x, y int, ok bool) {
	if !m.sheet.open || m.sheet.view == nil {
		return 0, 0, false
	}
	x, y, ok = m.sheet.view.s.Cursor()
	// Inside the border, under the header, and the row of sessions with its
	// rule.
	return x + 2, y + 4, ok
}

// frame draws lines in a rounded border pw wide, padded by padding
// columns on each side.
func frame(lines []string, pw, padding int) []string {
	inner := pw - 2 - 2*padding
	sp := strings.Repeat(" ", padding)
	out := []string{styleFocused.Render("╭" + strings.Repeat("─", pw-2) + "╮")}
	for _, l := range lines {
		out = append(out, styleFocused.Render("│")+sp+fit(l, inner)+sp+styleFocused.Render("│"))
	}
	return append(out, styleFocused.Render("╰"+strings.Repeat("─", pw-2)+"╯"))
}

// overlay draws box over lines, from row top and column left, box being
// width wide; what it covers is hidden, the rest of each line shows.
func overlay(lines, box []string, top, left, width int) []string {
	out := slices.Clone(lines)
	for i, b := range box {
		y := top + i
		if y >= len(out) {
			break
		}
		l := out[y]
		out[y] = ansi.Truncate(l, left, "") + "\x1b[m" + b + "\x1b[m" + ansi.TruncateLeft(l, left+width, "")
	}
	return out
}
