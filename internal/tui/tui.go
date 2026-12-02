package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// panel is a panel focus can be on.
type panel int

const (
	panelMain panel = iota
	panelProjects
	panelConfigs
	panelCommands
	panelMachines
)

// mode is a screen that takes over the main panel.
type mode int

const (
	modeNone mode = iota
	// modeEdit asks for a new value of pending.
	modeEdit
	// modeAddKey asks for the name of a new key, modeAddValue for its
	// value.
	modeAddKey
	modeAddValue
	// modeUnset asks whether to unset pending.
	modeUnset
	// modeConflict shows the Conflict on a key and takes the value that
	// settles it; modeResolveValue asks for a new one.
	modeConflict
	modeResolveValue
	// modeHistory shows a key's history or a Config's log; modeChange the
	// keys one of its Changes touched; modeConfirm a rollback or reapply
	// planned from it, before writing.
	modeHistory
	modeChange
	modeConfirm
)

// history is the screen of a key's history, or of a Config's log when key
// is "".
type history struct {
	title  string
	key    string
	rows   []Change
	cursor int
	// load reads the rows again, after a write.
	load func() ([]Change, error)
}

// event is one line of Activity.
type event struct {
	at   time.Time
	text string
	err  bool
}

// Model is the TUI. It implements tea.Model.
type Model struct {
	b     Backend
	world World
	err   error
	now   func() time.Time

	width, height int
	focus         panel
	// archived shows archived Projects and Configs.
	archived bool

	// Cursors, as indexes into the lists the panels show.
	project, config, command, machine, key int

	// secrets are the keys of the selected Config, err set when it cannot
	// be read; for is the Config they were read from.
	secrets    Secrets
	secretsErr error
	secretsFor ConfigRef
	// revealed are the keys whose values show; all shows every value.
	revealed map[string]bool
	all      bool

	mode mode
	// pending is the key the screen of mode is about.
	pending string
	input   textinput.Model
	// reveal shows the values on the screen of mode.
	reveal bool

	// conflict is the Conflict of modeConflict, with the history of its
	// key; choice is the cursor among its values, then "enter a new value".
	conflict        Conflict
	conflictHistory []Change
	choice          int

	// hist is the screen of modeHistory, kept under modeChange and
	// modeConfirm; plan is what modeConfirm writes.
	hist *history
	plan Plan

	activity []event
	// syncing is set while a sync started with s runs.
	syncing bool
	// refresh is how often to read the state on disk again; zero never.
	refresh time.Duration
}

// syncTimeout bounds a sync started from the TUI: the screen stays usable
// meanwhile, but a peer that never answers should not leave it syncing.
const syncTimeout = 30 * time.Second

// synced is the outcome of a sync.
type synced struct {
	lines []string
	err   error
}

// New returns the TUI working on b.
func New(b Backend) Model {
	m := Model{b: b, now: time.Now, focus: panelConfigs, input: newInput()}
	m.load()
	for i, p := range m.projects() {
		if p.ID == m.world.Current {
			m.project = i
		}
	}
	m.selectActive()
	m.readSecrets()
	return m
}

func newInput() textinput.Model {
	in := textinput.New()
	in.Prompt = "› "
	st := in.Styles()
	// A blinking cursor would keep the model ticking.
	st.Cursor.Blink = false
	in.SetStyles(st)
	return in
}

func (m Model) Init() tea.Cmd { return m.tick() }

// log adds a line to Activity.
func (m *Model) log(format string, args ...any) {
	m.activity = append(m.activity, event{at: m.now(), text: fmt.Sprintf(format, args...)})
}

// fail adds an error to Activity.
func (m *Model) fail(err error) {
	m.activity = append(m.activity, event{at: m.now(), text: err.Error(), err: true})
}

// notes adds what the Backend would have printed on stderr to Activity.
func (m *Model) notes(notes []string) {
	for _, n := range notes {
		m.log("%s", n)
	}
}

// load reads the world again, keeping the cursors on the Project, Config,
// Command and Machine they were on. A failure after the first load leaves
// the screen as it was and goes to Activity.
func (m *Model) load() {
	w, err := m.b.Load()
	if err != nil {
		if m.world.Projects == nil {
			m.err = err
		} else {
			m.fail(err)
		}
		return
	}
	prevProject, _ := m.selectedProject()
	_, prevConfig, _ := m.selectedConfig()
	if m.world.Projects != nil {
		m.tellTrouble(m.world, w)
	}
	m.world = w
	for i, p := range m.projects() {
		if p.ID == prevProject.ID {
			m.project = i
		}
	}
	for i, c := range m.configs() {
		if c.ID == prevConfig.ID {
			m.config = i
		}
	}
}

// tellTrouble puts in Activity what needs someone in now that did not in
// before: more Conflicts, more rejected Changes, a rotation pending.
func (m *Model) tellTrouble(before, now World) {
	was := map[string]Config{}
	for _, p := range before.Projects {
		for _, c := range p.Configs {
			was[p.ID+"/"+c.ID] = c
		}
	}
	for _, p := range now.Projects {
		for _, c := range p.Configs {
			old := was[p.ID+"/"+c.ID]
			where := p.Slug + "/" + c.Name
			if n := c.Conflicts; n > old.Conflicts {
				m.log("⚠ %d %s in %s", n, plural(n, "Conflict", "Conflicts"), where)
			}
			if n := c.Rejected; n > old.Rejected {
				m.log("✖ %d %s rejected from a revoked machine in %s", n, plural(n, "Change", "Changes"), where)
			}
			if c.RotationPending && !old.RotationPending {
				m.log("⟳ key rotation pending in %s", where)
			}
		}
	}
}

// projects are the Projects the panel lists.
func (m *Model) projects() []Project {
	var out []Project
	for _, p := range m.world.Projects {
		if m.archived || !p.Archived {
			out = append(out, p)
		}
	}
	return out
}

func (m *Model) selectedProject() (Project, bool) {
	ps := m.projects()
	if len(ps) == 0 {
		return Project{}, false
	}
	m.project = clamp(m.project, len(ps))
	return ps[m.project], true
}

// configs are the Configs of the selected Project the panel lists.
func (m *Model) configs() []Config {
	p, ok := m.selectedProject()
	if !ok {
		return nil
	}
	var out []Config
	for _, c := range p.Configs {
		if m.archived || !c.Archived {
			out = append(out, c)
		}
	}
	return out
}

func (m *Model) selectedConfig() (ConfigRef, Config, bool) {
	p, ok := m.selectedProject()
	cs := m.configs()
	if !ok || len(cs) == 0 {
		return ConfigRef{}, Config{}, false
	}
	m.config = clamp(m.config, len(cs))
	c := cs[m.config]
	return ConfigRef{Project: p.ID, Config: c.ID}, c, true
}

// selectActive puts the Config cursor on the Active config, if listed.
func (m *Model) selectActive() {
	m.config = 0
	for i, c := range m.configs() {
		if c.Active {
			m.config = i
		}
	}
}

// readSecrets reads the keys of the selected Config.
func (m *Model) readSecrets() {
	ref, _, ok := m.selectedConfig()
	if !ok {
		m.secrets, m.secretsErr, m.secretsFor = Secrets{}, nil, ConfigRef{}
		return
	}
	if ref != m.secretsFor {
		m.key, m.revealed, m.all = 0, nil, false
	}
	m.secretsFor = ref
	m.secrets, m.secretsErr = m.b.Secrets(ref)
}

func clamp(i, n int) int {
	return max(0, min(i, n-1))
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
	case tea.KeyPressMsg:
		return m.press(msg)
	case refresh:
		if m.mode == modeNone {
			m.load()
			m.readSecrets()
		}
		return m, m.tick()
	case synced:
		m.syncing = false
		m.notes(msg.lines)
		if msg.err != nil {
			m.fail(msg.err)
		}
		m.load()
		m.readSecrets()
	}
	return m, nil
}

func (m Model) press(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if msg.String() == "ctrl+c" {
		return m, tea.Quit
	}
	if m.mode != modeNone {
		return m.pressMode(msg)
	}
	switch msg.String() {
	case "q", "ctrl+c":
		return m, tea.Quit
	case "tab":
		m.focus = map[panel]panel{
			panelProjects: panelConfigs, panelConfigs: panelCommands, panelCommands: panelMachines,
			panelMachines: panelMain, panelMain: panelProjects,
		}[m.focus]
	case "0":
		m.focus = panelMain
	case "1":
		m.focus = panelProjects
	case "2":
		m.focus = panelConfigs
	case "3":
		m.focus = panelCommands
	case "4":
		m.focus = panelMachines
	case "A":
		m.archived = !m.archived
		m.readSecrets()
	case "s":
		if m.syncing {
			return m, nil
		}
		m.syncing = true
		b := m.b
		return m, func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), syncTimeout)
			defer cancel()
			lines, err := b.Sync(ctx)
			return synced{lines: lines, err: err}
		}
	case "j", "down":
		m.move(1)
	case "k", "up":
		m.move(-1)
	}
	switch m.focus {
	case panelMain:
		m.pressSecrets(msg.String())
	case panelConfigs:
		m.pressConfigs(msg.String())
	case panelProjects:
		if msg.String() == "enter" {
			m.focus = panelConfigs
		}
	}
	return m, nil
}

// pressConfigs handles the keys of the Configs panel.
func (m *Model) pressConfigs(key string) {
	switch key {
	case "enter":
		m.focus = panelMain
	case "space":
		ref, c, ok := m.selectedConfig()
		if !ok {
			return
		}
		notes, err := m.b.Use(ref)
		m.notes(notes)
		if err != nil {
			m.fail(err)
			return
		}
		p, _ := m.selectedProject()
		m.log("Active config of %s is now %s", p.Slug, c.Name)
		m.load()
	}
}

// pressSecrets handles the keys of the secrets panel.
func (m *Model) pressSecrets(key string) {
	switch key {
	case "v":
		if s, ok := m.selectedSecret(); ok {
			if m.revealed == nil {
				m.revealed = map[string]bool{}
			}
			m.revealed[s.Key] = !m.revealed[s.Key]
		}
	case "V":
		m.all, m.revealed = !m.all, nil
	case "e":
		if s, ok := m.selectedSecret(); ok {
			if strings.ContainsAny(s.Value, "\r\n") {
				m.fail(fmt.Errorf("%s holds several lines; set it with `kith secrets set %s --from-file <file>`", s.Key, s.Key))
				return
			}
			m.mode, m.pending = modeEdit, s.Key
			m.input.SetValue(s.Value)
			m.input.CursorEnd()
			m.input.Focus()
		}
	case "a":
		if _, _, ok := m.selectedConfig(); ok {
			m.mode = modeAddKey
			m.input.Focus()
		}
	case "d":
		if s, ok := m.selectedSecret(); ok {
			m.mode, m.pending = modeUnset, s.Key
		}
	case "enter":
		if s, ok := m.selectedSecret(); ok && s.Conflict {
			m.openConflict(s.Key)
		}
	case "h":
		if s, ok := m.selectedSecret(); ok {
			ref, _, _ := m.selectedConfig()
			m.openHistory("History · "+s.Key+" · "+m.whereSpaced(), s.Key, func() ([]Change, error) { return m.b.History(ref, s.Key) })
		}
	case "L":
		if ref, c, ok := m.selectedConfig(); ok {
			m.openLog(ref, c.Name)
		}
	case "R":
		if len(m.secrets.Rejected) == 0 {
			return
		}
		in := m.secrets.Rejected[0].In
		name := in.Config
		for _, c := range m.configs() {
			if c.ID == in.Config {
				name = c.Name
			}
		}
		m.openLog(in, name)
		if m.hist != nil {
			if i := slices.IndexFunc(m.hist.rows, func(c Change) bool { return c.Status == "rejected" }); i >= 0 {
				m.hist.cursor = i
			}
		}
	}
}

// whereSpaced names the selected Config as "project / config".
func (m *Model) whereSpaced() string {
	p, _ := m.selectedProject()
	return p.Slug + " / " + m.configName()
}

// openLog shows the log of the Config ref, called name.
func (m *Model) openLog(ref ConfigRef, name string) {
	p, _ := m.selectedProject()
	m.openHistory("Log · "+p.Slug+" / "+name, "", func() ([]Change, error) { return m.b.Log(ref) })
}

// openHistory shows the rows load reads under title.
func (m *Model) openHistory(title, key string, load func() ([]Change, error)) {
	rows, err := load()
	if err != nil {
		m.fail(err)
		return
	}
	m.mode, m.reveal = modeHistory, false
	m.hist = &history{title: title, key: key, rows: rows, load: load}
}

// pressHistory handles a key on the history or log screen.
func (m *Model) pressHistory(key string) {
	h := m.hist
	switch key {
	case "esc":
		m.closeMode()
		return
	case "j", "down":
		h.cursor = clamp(h.cursor+1, len(h.rows))
		return
	case "k", "up":
		h.cursor = clamp(h.cursor-1, len(h.rows))
		return
	case "v":
		m.reveal = !m.reveal
		return
	}
	if len(h.rows) == 0 {
		return
	}
	row := h.rows[clamp(h.cursor, len(h.rows))]
	switch key {
	case "enter":
		m.mode = modeChange
	case "r", "R":
		if row.Project {
			m.fail(fmt.Errorf("%s is a change of the Project log; choose a change of the config's log", row.Short))
			return
		}
		var plan Plan
		var err error
		if key == "r" {
			plan, err = m.b.Rollback(row.In, row.Hash, h.key)
		} else {
			plan, err = m.b.Reapply(row.In, row.Hash)
		}
		if err != nil {
			m.fail(err)
			return
		}
		m.plan, m.mode = plan, modeConfirm
	}
}

// pressConfirm handles a key on the screen confirming a plan: y writes it,
// v shows its values, any other key goes back.
func (m *Model) pressConfirm(key string) {
	switch key {
	case "v":
		m.reveal = !m.reveal
		return
	case "y":
		notes, err := m.plan.Write()
		m.notes(notes)
		if err != nil {
			m.fail(err)
		} else {
			m.log("%s", m.plan.Done)
		}
		m.load()
		m.readSecrets()
		if rows, err := m.hist.load(); err == nil {
			m.hist.rows = rows
		}
	}
	m.plan, m.mode = Plan{}, modeHistory
}

// openConflict shows the Conflict on key of the selected Config.
func (m *Model) openConflict(key string) {
	ref, _, _ := m.selectedConfig()
	c, err := m.b.Conflict(ref, key)
	if err != nil {
		m.fail(err)
		return
	}
	h, err := m.b.History(ref, key)
	if err != nil {
		m.fail(err)
	}
	m.mode, m.pending, m.conflict, m.conflictHistory, m.choice, m.reveal = modeConflict, key, c, h, 0, false
}

// pressConflict handles a key on the Conflict screen.
func (m *Model) pressConflict(key string) {
	switch key {
	case "esc":
		m.closeMode()
	case "j", "down":
		m.choice = clamp(m.choice+1, len(m.conflict.Values)+1)
	case "k", "up":
		m.choice = clamp(m.choice-1, len(m.conflict.Values)+1)
	case "v":
		m.reveal = !m.reveal
	case "enter":
		if m.choice == len(m.conflict.Values) {
			m.mode = modeResolveValue
			m.input.SetValue("")
			m.input.Focus()
			return
		}
		v := m.conflict.Values[m.choice]
		m.resolve(Edit{Key: m.conflict.Key, Value: v.Value, Unset: v.Unset})
	}
}

// resolve settles the Conflict of the Conflict screen with e and goes back
// to the secrets.
func (m *Model) resolve(e Edit) {
	c := m.conflict
	notes, err := m.b.Resolve(c.In, e)
	m.notes(notes)
	m.closeMode()
	if err != nil {
		m.fail(err)
		return
	}
	p, _ := m.selectedProject()
	m.log("Resolved %s on %s/%s", c.Key, p.Slug, c.InName)
	m.load()
	m.readSecrets()
}

// pressMode handles a key while a screen of mode takes the main panel.
func (m Model) pressMode(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch m.mode {
	case modeUnset:
		if msg.String() == "y" {
			m.write(Edit{Key: m.pending, Unset: true})
		}
		m.closeMode()
		return m, nil
	case modeConflict, modeHistory, modeChange, modeConfirm:
		// Screens that take no text quit on q, as the panels do.
		if msg.String() == "q" {
			return m, tea.Quit
		}
	}
	switch m.mode {
	case modeConflict:
		m.pressConflict(msg.String())
		return m, nil
	case modeHistory:
		m.pressHistory(msg.String())
		return m, nil
	case modeChange:
		switch msg.String() {
		case "esc", "enter":
			m.mode = modeHistory
		}
		return m, nil
	case modeConfirm:
		m.pressConfirm(msg.String())
		return m, nil
	}
	switch msg.String() {
	case "esc":
		if m.mode == modeResolveValue {
			m.mode = modeConflict
			m.input.Blur()
			return m, nil
		}
		m.closeMode()
		return m, nil
	case "enter":
		if m.mode == modeResolveValue {
			m.resolve(Edit{Key: m.conflict.Key, Value: m.input.Value()})
			return m, nil
		}
		if m.mode == modeAddKey {
			if k := strings.TrimSpace(m.input.Value()); k != "" {
				m.mode, m.pending = modeAddValue, k
				m.input.SetValue("")
			}
			return m, nil
		}
		m.write(Edit{Key: m.pending, Value: m.input.Value()})
		m.closeMode()
		return m, nil
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m *Model) closeMode() {
	m.mode, m.pending, m.reveal = modeNone, "", false
	m.conflict, m.conflictHistory, m.choice = Conflict{}, nil, 0
	m.hist, m.plan = nil, Plan{}
	m.input.Blur()
	m.input.SetValue("")
}

// write writes edits to the selected Config and reads it again.
func (m *Model) write(edits ...Edit) {
	ref, _, ok := m.selectedConfig()
	if !ok {
		return
	}
	notes, err := m.b.Write(ref, edits...)
	m.notes(notes)
	if err != nil {
		m.fail(err)
		return
	}
	for _, e := range edits {
		verb := "Set"
		if e.Unset {
			verb = "Unset"
		}
		m.log("%s %s on %s", verb, e.Key, m.where())
	}
	m.load()
	m.readSecrets()
	for i, s := range m.secrets.Keys {
		if s.Key == edits[0].Key {
			m.key = i
		}
	}
}

// where names the selected Config as project/config.
func (m *Model) where() string {
	p, _ := m.selectedProject()
	_, c, _ := m.selectedConfig()
	return p.Slug + "/" + c.Name
}

func (m *Model) selectedSecret() (Secret, bool) {
	if m.secretsErr != nil || len(m.secrets.Keys) == 0 {
		return Secret{}, false
	}
	m.key = clamp(m.key, len(m.secrets.Keys))
	return m.secrets.Keys[m.key], true
}

// move moves the cursor of the focused panel by d.
func (m *Model) move(d int) {
	p, _ := m.selectedProject()
	switch m.focus {
	case panelProjects:
		m.project = clamp(m.project+d, len(m.projects()))
		m.selectActive()
		m.readSecrets()
	case panelConfigs:
		m.config = clamp(m.config+d, len(m.configs()))
		m.readSecrets()
	case panelCommands:
		m.command = clamp(m.command+d, len(p.Commands))
	case panelMachines:
		m.machine = clamp(m.machine+d, len(p.Machines))
	case panelMain:
		m.key = clamp(m.key+d, len(m.secrets.Keys))
	}
}

func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

// render draws the whole screen.
func (m Model) render() string {
	if m.width == 0 || m.height == 0 {
		return ""
	}
	if m.err != nil {
		return "kith: " + m.err.Error() + "\n\nq to quit"
	}
	left := max(24, min(40, m.width/3))
	right := m.width - left
	body := m.height - 1
	activity := min(7, body/4)
	main := body - activity

	p, _ := m.selectedProject()
	lists := []struct {
		panel panel
		title string
		lines []string
		want  int
	}{
		{panelProjects, "[1] Projects", m.projectLines(), len(m.projects())},
		{panelConfigs, "[2] Configs", m.configLines(), len(m.configs())},
		{panelCommands, "[3] Commands", m.commandLines(p), len(p.Commands)},
		{panelMachines, "[4] Machines", m.machineLines(p), len(p.Machines)},
	}
	// Each panel gets the rows it needs, the last one the rest.
	var leftCol []string
	rest := body
	for i, l := range lists {
		h := min(max(l.want, 1)+2, rest-2*(len(lists)-1-i))
		if i == len(lists)-1 {
			h = rest
		}
		h = max(h, 2)
		leftCol = append(leftCol, box(l.title, l.lines, left, h, m.focus == l.panel))
		rest -= h
	}
	title, lines := m.mainPanel()
	rightCol := box(title, lines, right, main, m.focus == panelMain) + "\n" +
		box("Activity", m.activityLines(activity-2), right, activity, false)
	screen := joinColumns(strings.Join(leftCol, "\n"), rightCol)
	return screen + "\n" + fit(m.footer(), m.width)
}

// joinColumns sets two blocks of lines side by side.
func joinColumns(a, b string) string {
	al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
	out := make([]string, max(len(al), len(bl)))
	for i := range out {
		var l, r string
		if i < len(al) {
			l = al[i]
		}
		if i < len(bl) {
			r = bl[i]
		}
		out[i] = l + r
	}
	return strings.Join(out, "\n")
}

// mark highlights the line of the cursor in a list.
func (m Model) mark(line string, selected bool, p panel) string {
	if !selected {
		return " " + line
	}
	if m.focus == p {
		return styleSelected.Render("▸" + line)
	}
	return "▸" + line
}

func (m Model) projectLines() []string {
	var out []string
	for i, p := range m.projects() {
		l := pad(p.Slug, 14)
		if p.Setup != "" {
			l += " " + styleFaint.Render(p.Setup)
		}
		if p.Archived {
			l = styleFaint.Render(p.Slug + " archived")
		}
		out = append(out, m.mark(l, i == m.project, panelProjects))
	}
	return out
}

func (m Model) configLines() []string {
	var out []string
	for i, c := range m.configs() {
		name := c.Name
		if c.Root != "" {
			name = "  ↳ " + c.Name
		}
		l := pad(name, 14)
		var tags []string
		if c.Active {
			tags = append(tags, "●")
		}
		if c.Conflicts > 0 {
			tags = append(tags, fmt.Sprintf("⚠%d", c.Conflicts))
		}
		if c.RotationPending {
			tags = append(tags, "⟳")
		}
		if c.Rejected > 0 {
			tags = append(tags, fmt.Sprintf("✖%d", c.Rejected))
		}
		if !c.Readable {
			tags = append(tags, "no Grant")
		}
		if c.Archived {
			tags = append(tags, "archived")
		}
		l += " " + strings.Join(tags, " ")
		if c.Archived {
			l = styleFaint.Render(l)
		}
		out = append(out, m.mark(l, i == m.config, panelConfigs))
	}
	return out
}

func (m Model) commandLines(p Project) []string {
	var out []string
	for i, c := range p.Commands {
		l := pad(c.Name, 10) + " "
		switch {
		case len(c.Environments) > 0:
			l += styleFaint.Render("[" + strings.Join(c.Environments, " ") + "]")
		default:
			l += styleFaint.Render(c.Description)
		}
		out = append(out, m.mark(l, i == m.command, panelCommands))
	}
	if len(out) == 0 {
		out = append(out, styleFaint.Render(" no kith.yaml commands"))
	}
	return out
}

func (m Model) machineLines(p Project) []string {
	var out []string
	for i, mc := range p.Machines {
		l := pad(mc.Name, 14)
		if mc.Self {
			l += " " + styleFaint.Render("this machine")
		}
		out = append(out, m.mark(l, i == m.machine, panelMachines))
	}
	return out
}

// mainPanel is the title and lines of the main panel, which follows the
// focused panel.
func (m Model) mainPanel() (string, []string) {
	p, _ := m.selectedProject()
	where := p.Slug + " / " + m.configName()
	ask := func(title, question, help string) (string, []string) {
		return title, []string{" " + question, "", " " + m.input.View(), "", styleFaint.Render(" " + help)}
	}
	switch m.mode {
	case modeEdit:
		return ask("Edit "+m.pending, "Edit "+m.pending+" in "+where, "enter save as a new Change  esc cancel")
	case modeAddKey:
		return ask("Add key", "New key in "+where, "enter next  esc cancel")
	case modeAddValue:
		return ask("Add key", "Value for "+m.pending+" in "+where+" (a value or ${project.config.KEY})", "enter save as a new Change  esc cancel")
	case modeUnset:
		return "Unset " + m.pending, []string{
			" Unset " + m.pending + " in " + where + "?", "",
			styleFaint.Render(" Other machines see it once they sync; history keeps the old value."), "",
			" " + styleKey.Render("y") + " unset  " + styleKey.Render("any other key") + " cancel",
		}
	case modeConflict:
		return m.conflictPanel()
	case modeHistory:
		return m.historyPanel()
	case modeChange:
		return m.changePanel()
	case modeConfirm:
		return m.confirmPanel()
	case modeResolveValue:
		return ask("Resolve "+m.pending, "New value for "+m.pending+" in "+p.Slug+" / "+m.conflict.InName+", settling its Conflict", "enter save as a new Change  esc back")
	}
	switch m.focus {
	case panelCommands:
		if m.command < len(p.Commands) {
			return m.commandPanel(p.Commands[m.command])
		}
	case panelMachines:
		if m.machine < len(p.Machines) {
			return m.machinePanel(p.Machines[m.machine])
		}
	}
	return m.secretsPanel()
}

func (m Model) secretsPanel() (string, []string) {
	p, _ := m.selectedProject()
	_, c, ok := m.selectedConfig()
	if !ok {
		return "[0] Secrets", []string{styleFaint.Render(" no configs")}
	}
	title := fmt.Sprintf("[0] Secrets · %s / %s", p.Slug, c.Name)
	synced := "never synced"
	if !c.LastSync.IsZero() {
		synced = "synced " + ago(c.LastSync, m.now())
	}
	lines := append(m.banners(c), " "+styleFaint.Render(synced), "")
	if m.secretsErr != nil {
		return title, append(lines, " "+styleWarn.Render(m.secretsErr.Error()))
	}
	if len(m.secrets.Keys) == 0 {
		return title, append(lines, styleFaint.Render(" no keys yet · a to add one"))
	}
	width := 12
	for _, s := range m.secrets.Keys {
		width = max(width, len(s.Key))
	}
	lines = append(lines, styleBold.Render(" "+pad("KEY", width)+"  "+pad("VALUE", 34)+"  SOURCE"))
	for i, s := range m.secrets.Keys {
		src := ""
		switch {
		case s.Inherited != "":
			src = "↳ " + s.Inherited
		case s.Override:
			src = "override"
		}
		v := masked
		if m.all || m.revealed[s.Key] {
			v = oneLine(s.Value)
		}
		l := pad(s.Key, width) + "  " + pad(fit(v, 34), 34) + "  " + pad(src, 10)
		if s.Conflict {
			l += "  " + styleWarn.Render("⚠ conflict")
		}
		if s.Rotate {
			l += "  " + styleWarn.Render("⟳ rotate")
		}
		lines = append(lines, m.mark(l, i == m.key, panelMain))
	}
	return title, lines
}

const masked = "••••••••"

// banners are the lines atop the secrets of c saying what needs someone
// (PRD 15.3).
func (m Model) banners(c Config) []string {
	var out []string
	warn := func(format string, args ...any) {
		out = append(out, " "+styleWarn.Render(fmt.Sprintf(format, args...)))
	}
	n := 0
	for _, s := range m.secrets.Keys {
		if s.Conflict {
			n++
		}
	}
	if n > 0 {
		warn("⚠ %d %s · run uses the later write · enter on the key to resolve", n, plural(n, "Conflict", "Conflicts"))
	}
	for _, r := range m.secrets.Rejected {
		warn("✖ %d %s rejected from revoked machine %s · R to review and reapply", r.Count, plural(r.Count, "Change", "Changes"), r.Machine)
	}
	rotate := 0
	for _, s := range m.secrets.Keys {
		if s.Rotate {
			rotate++
		}
	}
	switch {
	case c.RotationPending:
		warn("⟳ key rotation pending after a revocation · %d %s to rotate", rotate, plural(rotate, "key", "keys"))
	case rotate > 0:
		warn("⟳ %d %s to rotate at the source · set a new value, then `kith secrets unflag`", rotate, plural(rotate, "key", "keys"))
	}
	if len(m.secrets.Missing) > 0 {
		warn("requires (kith.yaml) missing: %s", strings.Join(m.secrets.Missing, ", "))
	}
	if n := m.secrets.Frozen; n > 0 {
		warn("❄ %d %s written by a newer kith; frozen before them · kith self-update", n, plural(n, "Change", "Changes"))
	}
	p, _ := m.selectedProject()
	for _, w := range p.Warnings {
		warn("! %s", w)
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// shown is a value as a screen shows it: masked unless revealed.
func shown(v string, unset, reveal bool) string {
	switch {
	case unset:
		return "(unset)"
	case reveal:
		return oneLine(v)
	}
	return masked
}

func (m Model) conflictPanel() (string, []string) {
	p, _ := m.selectedProject()
	c := m.conflict
	where := p.Slug + "/" + c.InName
	if _, cfg, _ := m.selectedConfig(); cfg.Name != c.InName {
		where += ", which " + cfg.Name + " inherits it from"
	}
	lines := []string{
		" " + styleBold.Render("Conflict · "+c.Key+" on "+where),
		styleFaint.Render(" Concurrent Changes wrote different values; run uses the first meanwhile."),
		"",
	}
	sel := func(l string, i int) string {
		if i == m.choice {
			return styleSelected.Render("▸" + l)
		}
		return " " + l
	}
	for i, v := range c.Values {
		l := pad(fit(shown(v.Value, v.Unset, m.reveal), 28), 28) + "  from " + pad(v.Machine, 14) + "  " + ago(v.Time, m.now())
		if i == 0 {
			l += "  (in use)"
		}
		lines = append(lines, sel(l, i))
	}
	lines = append(lines, sel("✎ enter a new value…", len(c.Values)), "", " "+styleBold.Render("History"))
	for _, h := range m.conflictHistory {
		lines = append(lines, "   "+m.historyText(h))
	}
	return "Resolve Conflict", lines
}

func (m Model) historyPanel() (string, []string) {
	h := m.hist
	if len(h.rows) == 0 {
		return h.title, []string{styleFaint.Render(" no changes")}
	}
	var lines []string
	top, end := window(len(h.rows), h.cursor, max(1, m.height-12))
	for i := top; i < end; i++ {
		r := h.rows[i]
		l := r.Short + "  " + m.rowText(r, h.key == "")
		if r.Project || r.Status == "rejected" {
			l = styleFaint.Render(l)
		}
		if i == h.cursor {
			l = styleSelected.Render("▸" + ansi.Strip(l))
		} else {
			l = " " + l
		}
		lines = append(lines, l)
	}
	return h.title, lines
}

// rowText is a row of a history, or of a log when log is set, past its
// hash.
func (m Model) rowText(h Change, log bool) string {
	if !log {
		return m.historyText(h)
	}
	when := "unknown time"
	if !h.Time.IsZero() {
		when = ago(h.Time, m.now())
	}
	parts := []string{when, h.Machine, h.Text}
	if h.Status != "" && h.Status != "valid" {
		parts = append(parts, h.Status)
	}
	return strings.Join(parts, " · ")
}

func (m Model) changePanel() (string, []string) {
	h := m.hist
	r := h.rows[clamp(h.cursor, len(h.rows))]
	lines := []string{" " + m.rowText(r, true), ""}
	if len(r.Keys) == 0 {
		lines = append(lines, styleFaint.Render(" touches no key"))
	}
	for _, k := range r.Keys {
		lines = append(lines, "   "+pad(k.Op, 9)+" "+k.Key)
	}
	return "Change " + r.Short, lines
}

func (m Model) confirmPanel() (string, []string) {
	p := m.plan
	lines := []string{" " + styleBold.Render(p.Title), ""}
	width := 0
	for _, r := range p.Restores {
		width = max(width, len(r.Key))
	}
	for _, r := range p.Restores {
		l := "   " + pad(r.Key, width) + "  " + shown(r.From, r.FromUnset, m.reveal) + "  →  " + shown(r.To, r.ToUnset, m.reveal)
		if r.ToUnset && r.Inherit != "" {
			l += styleFaint.Render("  inherits " + r.Inherit + "'s value")
		}
		if r.Conflict {
			l += styleFaint.Render("  resolves its Conflict")
		}
		lines = append(lines, l)
	}
	var warned bool
	for _, r := range p.Restores {
		if r.Flagged {
			if !warned {
				lines, warned = append(lines, ""), true
			}
			lines = append(lines, " "+styleWarn.Render("⟳ "+r.Key+": restores a value flagged for rotation; it is flagged again"))
		}
	}
	lines = append(lines, "", " "+styleKey.Render("y")+" write as a new Change  "+styleKey.Render("v")+" reveal  "+styleKey.Render("any other key")+" cancel")
	return "Confirm", lines
}

// historyText is one row of a key's history on one line.
func (m Model) historyText(h Change) string {
	when := "unknown time"
	if !h.Time.IsZero() {
		when = ago(h.Time, m.now())
	}
	parts := []string{when, h.Machine}
	if h.Source != "" {
		parts = append(parts, h.Source)
	}
	op := h.Op
	if h.Writes {
		op += " " + shown(h.Value, h.Unset, m.reveal)
	}
	parts = append(parts, op)
	notes := h.Notes
	if h.Status != "" && h.Status != "valid" {
		notes = append(slices.Clip(notes), h.Status)
	}
	if len(notes) > 0 {
		parts = append(parts, strings.Join(notes, ", "))
	}
	return strings.Join(parts, " · ")
}

// oneLine keeps a multi-line value on one row.
func oneLine(v string) string {
	return strings.NewReplacer("\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(v)
}

func (m Model) commandPanel(c Command) (string, []string) {
	lines := []string{" " + styleKey.Render("run") + "  " + c.Run}
	if c.Description != "" {
		lines = append(lines, " "+c.Description)
	}
	if len(c.Environments) > 0 {
		lines = append(lines, " "+styleFaint.Render("runs only in: "+strings.Join(c.Environments, ", ")))
	}
	return "[0] Command · " + c.Name, lines
}

func (m Model) machinePanel(mc Machine) (string, []string) {
	lines := []string{" fingerprint  " + mc.Fingerprint, ""}
	if len(mc.Grants) == 0 {
		lines = append(lines, styleFaint.Render(" no Grants"))
	}
	for _, g := range mc.Grants {
		lines = append(lines, " [x] "+g)
	}
	return "[0] Machine · " + mc.Name, lines
}

func (m Model) configName() string {
	_, c, _ := m.selectedConfig()
	return c.Name
}

// activityLines are the last n events, oldest first.
func (m Model) activityLines(n int) []string {
	var out []string
	for _, e := range m.activity[max(0, len(m.activity)-n):] {
		text := e.text
		if e.err {
			text = styleError.Render(text)
		}
		out = append(out, " "+styleFaint.Render(e.at.Format("15:04:05"))+" "+text)
	}
	return out
}

func (m Model) footer() string {
	switch m.mode {
	case modeNone:
	case modeConflict:
		return " j/k move  v reveal  enter choose  esc back  q quit"
	case modeHistory:
		return " j/k move  v reveal  enter keys  r rollback to it  R reapply  esc back  q quit"
	case modeChange:
		return " esc back"
	case modeConfirm:
		return " y write as a new Change  v reveal  any other key cancel"
	default:
		return " enter confirm  esc cancel"
	}
	keys := "tab panel  1-4/0 jump  j/k move  s sync  A archived  q quit"
	switch m.focus {
	case panelConfigs:
		keys = "space kith use  enter open  " + keys
	case panelMain:
		keys = "v/V reveal  e edit  a add  d unset  h history  L log  " + keys
	}
	if m.syncing {
		keys = "syncing…  " + keys
	}
	keys = " " + keys
	if u := m.world.Update; u != "" {
		notice := "kith " + u + " available "
		keys = pad(keys, m.width-len(notice)) + styleWarn.Render(notice)
	}
	return keys
}

// refreshEvery is how often Run reads the state on disk again, to show
// what the Agent synced meanwhile.
const refreshEvery = 5 * time.Second

// refresh is the timer of Run.
type refresh struct{}

// Run runs the TUI on b until the user quits, with opts for the program
// (input, output). It reads the state on disk again every few seconds.
func Run(b Backend, opts ...tea.ProgramOption) error {
	m := New(b)
	m.refresh = refreshEvery
	_, err := tea.NewProgram(m, opts...).Run()
	return err
}

func (m Model) tick() tea.Cmd {
	if m.refresh == 0 {
		return nil
	}
	return tea.Tick(m.refresh, func(time.Time) tea.Msg { return refresh{} })
}
