package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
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
)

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
	}
}

// pressMode handles a key while a screen of mode takes the main panel.
func (m Model) pressMode(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if m.mode == modeUnset {
		if msg.String() == "y" {
			m.write(Edit{Key: m.pending, Unset: true})
		}
		m.closeMode()
		return m, nil
	}
	switch msg.String() {
	case "esc":
		m.closeMode()
		return m, nil
	case "enter":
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
	m.mode, m.pending = modeNone, ""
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
	lines := []string{" " + styleFaint.Render(synced), ""}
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
		l := pad(s.Key, width) + "  " + pad(fit(v, 34), 34) + "  " + src
		lines = append(lines, m.mark(l, i == m.key, panelMain))
	}
	return title, lines
}

const masked = "••••••••"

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
	if m.mode != modeNone {
		return " enter confirm  esc cancel"
	}
	keys := "tab panel  1-4/0 jump  j/k move  s sync  A archived  q quit"
	switch m.focus {
	case panelConfigs:
		keys = "space kith use  enter open  " + keys
	case panelMain:
		keys = "v/V reveal  e edit  a add  d unset  " + keys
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
