package tui

import (
	"fmt"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// sheet is the Named command sheet that r opens over the screen (PRD
// 15.5): the commands on the left, filtered with /, the sessions on the
// right, or one session filling it.
type sheet struct {
	open bool
	// view is the session filling the sheet; nil shows the list.
	view *running
	// pane is the column keys move in; it is kept when the sheet closes.
	pane pane
	// cmd is the row among the commands shown, sess among the sessions.
	cmd, sess int
	// filter keeps the commands whose name or description holds it, in any
	// case; filtering is set while it is typed.
	filter    string
	filtering bool
	// config is the Config the commands run with; commands as Backend.Commands
	// returned them when the sheet opened.
	config   string
	commands []Command
	// err is why the last command could not start, or the list be read.
	err error
}

// pane is a column of the sheet.
type pane int

const (
	paneCommands pane = iota
	paneSessions
)

// running is a Named command started from the sheet.
type running struct {
	name, config string
	// n numbers the runs of the same command from this TUI, from 1.
	n int
	s Session
	// told is set once Activity says it ended.
	told bool
}

// label names r: "debug · dev", "debug #2 · dev" for a second run.
func (r *running) label() string {
	if r.n > 1 {
		return fmt.Sprintf("%s #%d · %s", r.name, r.n, r.config)
	}
	return r.name + " · " + r.config
}

// sessionChanged is sent when a session's screen may have changed, or it
// ended.
type sessionChanged struct{ r *running }

// stopped is sent once a session closed with x has ended.
type stopped struct{ r *running }

// openSheet opens the sheet on the list of the Project in view, in the
// column last used.
func (m *Model) openSheet() {
	m.sheet.open, m.sheet.view, m.sheet.err = true, nil, nil
	m.sheet.filter, m.sheet.filtering = "", false
	p, ok := m.selectedProject()
	if !ok {
		return
	}
	m.sheet.config, m.sheet.commands, m.sheet.err = m.b.Commands(p.ID)
	m.sheet.cmd = clamp(m.sheet.cmd, len(m.sheet.commands))
	m.sheet.sess = clamp(m.sheet.sess, len(m.sessions))
	if len(m.sessions) == 0 {
		m.sheet.pane = paneCommands
	}
}

// shown are the commands the filter keeps, in order.
func (m *Model) shown() []Command {
	if m.sheet.filter == "" {
		return m.sheet.commands
	}
	q := strings.ToLower(m.sheet.filter)
	var out []Command
	for _, c := range m.sheet.commands {
		if strings.Contains(strings.ToLower(c.Name), q) || strings.Contains(strings.ToLower(c.Description), q) {
			out = append(out, c)
		}
	}
	return out
}

// instances counts the sessions of the command called name still running.
func (m *Model) instances(name string) int {
	n := 0
	for _, r := range m.sessions {
		if _, ended := r.s.Exit(); !ended && r.name == name {
			n++
		}
	}
	return n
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
			m.sheet.pane, m.sheet.sess = paneSessions, slices.Index(m.sessions, r)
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
	if m.sheet.filtering {
		return m.pressFilter(msg)
	}
	shown := m.shown()
	switch key {
	case "ctrl+c", "q":
		return m, tea.Quit
	case "esc":
		if m.sheet.filter != "" {
			m.sheet.filter, m.sheet.cmd = "", 0
		} else {
			m.sheet.open = false
		}
	case "r":
		m.sheet.open = false
	case "tab", "left", "right", "h", "l":
		m.switchPane()
	case "/":
		m.sheet.pane, m.sheet.filtering = paneCommands, true
	case "j", "down", "k", "up":
		d := 1
		if key == "k" || key == "up" {
			d = -1
		}
		if m.sheet.pane == paneSessions {
			m.sheet.sess = clamp(m.sheet.sess+d, len(m.sessions))
		} else {
			m.sheet.cmd = clamp(m.sheet.cmd+d, len(shown))
		}
	case "x":
		if m.sheet.pane == paneSessions && m.sheet.sess < len(m.sessions) {
			return m, m.closeSession(m.sessions[m.sheet.sess])
		}
	case "enter":
		switch {
		case m.sheet.pane == paneSessions && m.sheet.sess < len(m.sessions):
			m.sheet.view = m.sessions[m.sheet.sess]
		case m.sheet.pane == paneCommands && m.sheet.cmd < len(shown):
			return m, m.startCommand(shown[m.sheet.cmd])
		}
	}
	return m, nil
}

// switchPane moves to the other column; to the sessions only when there
// are some.
func (m *Model) switchPane() {
	if m.sheet.pane == paneSessions || len(m.sessions) == 0 {
		m.sheet.pane = paneCommands
		return
	}
	m.sheet.pane = paneSessions
}

// pressFilter handles a key while the filter is typed: text goes into it,
// arrows move, enter runs the command picked.
func (m Model) pressFilter(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "esc":
		m.sheet.filter, m.sheet.filtering, m.sheet.cmd = "", false, 0
	case "enter":
		if shown := m.shown(); m.sheet.cmd < len(shown) {
			return m, m.startCommand(shown[m.sheet.cmd])
		}
	case "down":
		m.sheet.cmd = clamp(m.sheet.cmd+1, len(m.shown()))
	case "up":
		m.sheet.cmd = clamp(m.sheet.cmd-1, len(m.shown()))
	case "tab":
		m.sheet.filtering = false
		m.switchPane()
	case "backspace":
		if r := []rune(m.sheet.filter); len(r) > 0 {
			m.sheet.filter, m.sheet.cmd = string(r[:len(r)-1]), 0
		}
	default:
		if msg.Text != "" {
			m.sheet.filter, m.sheet.cmd = m.sheet.filter+msg.Text, 0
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
	m.runs[c.Name]++
	r := &running{name: c.Name, config: m.sheet.config, n: m.runs[c.Name], s: s}
	m.sessions = append(m.sessions, r)
	m.sheet.view = r
	// The filter found the command: back to every command, on this one.
	m.sheet.filter, m.sheet.filtering = "", false
	m.sheet.cmd = max(0, slices.IndexFunc(m.sheet.commands, func(x Command) bool { return x.Name == c.Name }))
	m.log(markNote, "Started %s with %s", c.Name, m.sheet.config)
	return m.watch(r)
}

// closeSession stops r, without waiting, and takes it off the sheet.
func (m *Model) closeSession(r *running) tea.Cmd {
	i := slices.Index(m.sessions, r)
	m.sessions = slices.Delete(m.sessions, i, i+1)
	m.sheet.view = nil
	m.sheet.sess = clamp(m.sheet.sess, len(m.sessions))
	if len(m.sessions) == 0 {
		m.sheet.pane = paneCommands
	}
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
	pw := min(m.width-4, 100)
	return overlay(lines, m.listBox(pw), 3, max(0, (m.width-pw)/2), pw)
}

// listBox is the sheet listing the commands and the sessions side by
// side, pw wide with its border; a narrow sheet shows the column in use
// only.
func (m Model) listBox(pw int) []string {
	inner := pw - 4
	// The Config may come from kith.yaml or KITH_CONFIG rather than be the
	// Active config: only that one has the dot.
	config := styleBold.Render(m.sheet.config)
	if slices.ContainsFunc(m.configs(), func(c Config) bool { return c.Active && c.Name == m.sheet.config }) {
		config = styleFocused.Render("● " + m.sheet.config)
	}
	box := []string{styleTitle.Render("Commands") + styleFaint.Render(" · run with ") + config, ""}
	var errs []string
	if m.sheet.err != nil {
		errs = append(errs, "")
		for _, l := range wrapCells(m.sheet.err.Error(), inner-2) {
			errs = append(errs, styleError.Render("✗ "+l))
		}
	}
	// Rows the columns may take: the sheet starts on row 3, and leaves the
	// key bar and its rule.
	rows := max(3, m.height-3-2-len(box)-1-len(errs)-2)
	wide := pw >= 70
	if !wide {
		col := m.commandColumn(inner, rows)
		if m.sheet.pane == paneSessions {
			col = m.sessionColumn(inner, rows)
		}
		return frame(append(append(box, col...), errs...), pw, 1)
	}
	lw := inner * 3 / 5
	rw := inner - lw - 3
	left, right := m.commandColumn(lw, rows), m.sessionColumn(rw, rows)
	for i := range max(len(left), len(right)) {
		box = append(box, fit(at(left, i), lw)+styleBorder.Render(" │ ")+fit(at(right, i), rw))
	}
	return frame(append(box, errs...), pw, 1)
}

// commandColumn is the filter, then the commands it keeps, width wide and
// at most rows high under the filter, scrolled to the cursor.
func (m Model) commandColumn(width, rows int) []string {
	focused := m.sheet.pane == paneCommands
	var head string
	switch {
	case m.sheet.filtering:
		head = styleKey.Render("/") + " " + m.sheet.filter + styleFocused.Render("▌")
	case m.sheet.filter != "":
		head = styleKey.Render("/") + " " + m.sheet.filter
	default:
		head = styleFaint.Render("/ filter")
	}
	out := []string{head}
	shown := m.shown()
	switch {
	case len(m.sheet.commands) == 0:
		p, _ := m.selectedProject()
		if p.Setup == "" {
			return append(out, styleFaint.Render("No kith.yaml names "+p.Slug+"."))
		}
		return append(out, styleFaint.Render("No Named commands in "+p.Setup+"."))
	case len(shown) == 0:
		return append(out, styleFaint.Render(fmt.Sprintf("no command matches %q", m.sheet.filter)))
	}
	nameWidth := 0
	for _, c := range m.sheet.commands {
		nameWidth = max(nameWidth, ansi.StringWidth(c.Name))
	}
	from, to := window(len(shown), m.sheet.cmd, rows)
	for i := from; i < to; i++ {
		c := shown[i]
		selected := focused && i == m.sheet.cmd
		// How many of it run: a command may run more than once.
		mark := "   "
		switch n := m.instances(c.Name); {
		case n == 1:
			mark = styleFocused.Render("●") + "  "
		case n > 1:
			mark = styleFocused.Render(fmt.Sprintf("●%-2d", n))
		}
		nameStyle, hint := lipgloss.NewStyle(), highlight(c.Description, m.sheet.filter, styleFaint)
		if c.Blocked != "" {
			nameStyle, hint = styleFaint, styleFaint.Render("⊘ "+c.Blocked)
		} else if selected {
			nameStyle = styleBold
		}
		name := highlight(c.Name, m.sheet.filter, nameStyle)
		out = append(out, cursor(fit(mark+pad(name, nameWidth)+"  "+hint, width-2), selected))
	}
	return out
}

// sessionColumn lists the sessions, width wide and at most rows high
// under its title, scrolled to the cursor.
func (m Model) sessionColumn(width, rows int) []string {
	title := styleFaint.Render("SESSIONS")
	if m.sheet.pane == paneSessions {
		title = styleTitle.Render("SESSIONS")
	}
	out := []string{title}
	if len(m.sessions) == 0 {
		return append(out, styleFaint.Render("none yet: enter runs a command"))
	}
	from, to := window(len(m.sessions), m.sheet.sess, rows)
	for i := from; i < to; i++ {
		r := m.sessions[i]
		mark, status := styleFocused.Render("●"), styleFaint.Render("running")
		if s, ended := r.s.Exit(); ended {
			mark, status = styleFaint.Render("○"), styleFaint.Render(s)
		}
		row := cursor(mark+" "+r.label(), m.sheet.pane == paneSessions && i == m.sheet.sess)
		out = append(out, pad(fit(row, width-ansi.StringWidth(status)-1), width-ansi.StringWidth(status))+status)
	}
	return out
}

// highlight renders s in base, with the first match of q, in any case,
// stressed.
func highlight(s, q string, base lipgloss.Style) string {
	i := strings.Index(strings.ToLower(s), strings.ToLower(q))
	if q == "" || i < 0 {
		return base.Render(s)
	}
	j := i + len(q)
	return base.Render(s[:i]) + styleKey.Bold(true).Underline(true).Render(s[i:j]) + base.Render(s[j:])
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
