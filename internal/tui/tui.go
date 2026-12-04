package tui

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
)

// tab is a tab of the body.
type tab int

const (
	tabSecrets tab = iota
	tabMachines
)

// kind is a screen of the right panel.
type kind int

const (
	// screenKey shows a key of the Config in view: its source and value,
	// its Conflict if any, and a short history.
	screenKey kind = iota + 1
	// screenEdit asks for a new value of key; screenAddKey for the name of
	// a new key, screenAddValue for its value; screenResolveValue for a new
	// value settling the Conflict on key.
	screenEdit
	screenAddKey
	screenAddValue
	screenResolveValue
	// screenUnset asks whether to unset key.
	screenUnset
	// screenHistory shows a key's history or a Config's log; screenChange
	// the keys one of its Changes touched; screenConfirm a rollback or
	// reapply planned from it, before writing.
	screenHistory
	screenChange
	screenConfirm
	// screenConfigs picks the Config in view, or the Active config;
	// screenProjects picks the Project.
	screenConfigs
	screenProjects
	// screenMachine shows a Machine and its Grants; screenJoin a join
	// request to approve or deny, and screenMemberName asks for the name of
	// the new Member it joins; screenAsk confirms a write, such as a
	// revocation.
	screenMachine
	screenJoin
	screenMemberName
	screenAsk
	// screenInvite issues an Invite to the Project in view and follows it
	// (PRD 15.6); screenCopy is the popup over it that copies the code, and
	// screenRevokeInvites asks before revoking every live Invite.
	screenInvite
	screenCopy
	screenRevokeInvites
	// screenJoinCode asks for the code of an Invite to join with;
	// screenJoinWait waits above it for the Admin to approve; screenJoinDone
	// says the join is done and offers the Agent.
	screenJoinCode
	screenJoinWait
	screenJoinDone
)

// typing reports whether a screen of k takes text.
func (k kind) typing() bool {
	return k == screenEdit || k == screenAddKey || k == screenAddValue || k == screenResolveValue || k == screenMemberName ||
		k == screenJoinCode
}

// asking reports whether a screen of k takes every key: text, or a yes.
func (k kind) asking() bool {
	return k.typing() || k == screenUnset || k == screenConfirm || k == screenAsk || k == screenRevokeInvites || k == screenJoinDone
}

// screen is one screen of the right panel. Screens stack: esc goes back to
// the one below, or closes the panel from the last one.
type screen struct {
	kind kind
	// key is the key the screen is about.
	key string
	// reveal shows the values on the screen.
	reveal bool
	// cursor is the row picked: a value of the Conflict then "enter a new
	// value" on screenKey, a Config or a Project on their pickers.
	cursor int

	// conflict is the Conflict on key of screenKey, nil when there is none;
	// history its history, or historyErr why it cannot be read.
	conflict   *Conflict
	history    []Change
	historyErr error

	// hist is the history or log of screenHistory, shared by the
	// screenChange and screenConfirm above it; plan is what screenConfirm
	// writes.
	hist *history
	plan Plan

	// fp is the fingerprint of the Machine of screenMachine, or of the
	// computer of screenJoin; join what screenJoin has picked.
	fp   string
	join *joinPick
	// ask is what screenAsk writes once confirmed.
	ask Confirm

	// inv is what screenInvite has picked and issued, shared with the
	// screenCopy above it.
	inv *inviting
	// jn is the join of screenJoinCode and the screens above it.
	jn *joining
}

// history is a key's history, or a Config's log when key is "".
type history struct {
	title  string
	key    string
	rows   []Change
	cursor int
	// load reads the rows again, after a write.
	load func() ([]Change, error)
}

// event is one line of Activity: what happened, marked by what it is.
type event struct {
	at   time.Time
	mark mark
	text string
}

// mark is what an event is, as Activity shows it: a symbol, coloured.
type mark string

const (
	// markWrote is a Change written from here: a value set or unset, a
	// Conflict resolved, a rollback, a reapply, the Active config.
	markWrote mark = "✓"
	// markSync is the outcome of a sync.
	markSync mark = "⇅"
	// markConflict, markRejected and markRotate are what newly needs
	// someone, with the symbols of the badges.
	markConflict mark = "⚠"
	markRejected mark = "✖"
	markRotate   mark = "⟳"
	// markError is something that failed.
	markError mark = "✗"
	// markNote is what kith would have printed on stderr.
	markNote mark = "·"
	// markJoin is a computer asking to join.
	markJoin mark = "◆"
)

// Model is the TUI. It implements tea.Model.
type Model struct {
	b     Backend
	world World
	err   error
	now   func() time.Time

	width, height int
	tab           tab
	// archived shows archived Projects and Configs.
	archived bool

	// projectID and configID are the Project and the Config in view.
	projectID, configID string
	// key and machine are the cursors of the tabs.
	key, machine int

	// secrets are the keys of the Config in view, err set when it cannot be
	// read; for is the Config they were read from.
	secrets    Secrets
	secretsErr error
	secretsFor ConfigRef
	// revealed are the keys whose values show; all shows every value.
	revealed map[string]bool
	all      bool

	// panel is the stack of screens of the right panel; empty when closed.
	panel []screen
	input textinput.Model

	activity []event
	// wide shows more of Activity (L).
	wide bool
	// syncing is set while a sync started with s runs.
	syncing bool
	// refresh is how often to read the state on disk again; zero never.
	refresh time.Duration

	// sheet is the Named command sheet; sessions the Named commands started
	// from it, oldest first, and stopping those closed with x still ending.
	sheet    sheet
	sessions []*running
	stopping []*running
	// runs counts, by Named command, how many times it was started.
	runs map[string]int
	// live is set on Run's model: it waits on sessions for their output.
	live bool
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
	m := Model{b: b, now: time.Now, input: newInput(), runs: map[string]int{}}
	m.load()
	m.projectID = m.world.Current
	m.selectActive()
	m.readSecrets()
	if m.err == nil && m.noProjects() {
		// Nothing to show yet: the screen to join a Project.
		m.openJoinCode()
	}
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

// log adds an event to Activity.
func (m *Model) log(k mark, format string, args ...any) {
	m.activity = append(m.activity, event{at: m.now(), mark: k, text: fmt.Sprintf(format, args...)})
}

// fail adds an error to Activity.
func (m *Model) fail(err error) {
	m.log(markError, "%s", err)
}

// notes adds what the Backend would have printed on stderr to Activity.
func (m *Model) notes(notes []string) {
	for _, n := range notes {
		m.log(markNote, "%s", n)
	}
}

// load reads the world again. A failure after the first load leaves the
// screen as it was and goes to Activity.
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
	if m.world.Projects != nil {
		m.tellTrouble(m.world, w)
		m.tellJoins(m.world, w)
	}
	m.world = w
}

// tellTrouble puts in Activity what needs someone in now that did not in
// before: more Conflicts, more rejected Changes, a rotation pending; and
// the Changes other Machines wrote that came in since.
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
				m.log(markConflict, "%d %s in %s", n, plural(n, "Conflict", "Conflicts"), where)
			}
			if n := c.Rejected; n > old.Rejected {
				m.log(markRejected, "%d %s rejected from a revoked machine in %s", n, plural(n, "Change", "Changes"), where)
			}
			if c.RotationPending && !old.RotationPending {
				m.log(markRotate, "key rotation pending in %s", where)
			}
			// A Config read for the first time (new, just granted,
			// unarchived) brings its whole log: not news.
			if old.Received == nil {
				continue
			}
			for _, name := range slices.Sorted(maps.Keys(c.Received)) {
				if n := c.Received[name] - old.Received[name]; n > 0 {
					m.log(markSync, "%d %s from %s in %s", n, plural(n, "Change", "Changes"), name, where)
				}
			}
		}
	}
}

// projects are the Projects listed.
func (m *Model) projects() []Project {
	var out []Project
	for _, p := range m.world.Projects {
		if m.archived || !p.Archived {
			out = append(out, p)
		}
	}
	return out
}

// selectedProject is the Project in view, or the first listed when it is
// not listed.
func (m *Model) selectedProject() (Project, bool) {
	ps := m.projects()
	if len(ps) == 0 {
		return Project{}, false
	}
	for _, p := range ps {
		if p.ID == m.projectID {
			return p, true
		}
	}
	return ps[0], true
}

// configs are the Configs of the Project in view that are listed: each
// root Config followed by its Branch configs.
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

// selectedConfig is the Config in view; when it is not listed, the Active
// config, else the first listed.
func (m *Model) selectedConfig() (ConfigRef, Config, bool) {
	p, ok := m.selectedProject()
	cs := m.configs()
	if !ok || len(cs) == 0 {
		return ConfigRef{}, Config{}, false
	}
	i := slices.IndexFunc(cs, func(c Config) bool { return c.ID == m.configID })
	if i < 0 {
		i = max(0, slices.IndexFunc(cs, func(c Config) bool { return c.Active }))
	}
	return ConfigRef{Project: p.ID, Config: cs[i].ID}, cs[i], true
}

// selectActive puts the Active config of the Project in view.
func (m *Model) selectActive() {
	m.configID = ""
	for _, c := range m.configs() {
		if c.Active {
			m.configID = c.ID
		}
	}
}

// self is this Machine in the Project in view.
func (m *Model) self() (Machine, bool) {
	p, _ := m.selectedProject()
	for _, mc := range p.Machines {
		if mc.Self {
			return mc, true
		}
	}
	return Machine{}, false
}

// readSecrets reads the keys of the Config in view.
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

// reread reads the world and the keys again, and the screen of a key if
// one is open.
func (m *Model) reread() {
	m.load()
	m.readSecrets()
	if s := m.top(); s != nil && s.kind == screenKey {
		m.fillKey(s)
	}
}

func clamp(i, n int) int {
	return max(0, min(i, n-1))
}

// top is the screen on top of the panel, nil when the panel is closed.
func (m *Model) top() *screen {
	if len(m.panel) == 0 {
		return nil
	}
	return &m.panel[len(m.panel)-1]
}

// push opens s on top of the panel.
func (m *Model) push(s screen) {
	m.panel = append(m.panel, s)
	if s.kind.typing() {
		m.input.Focus()
	}
}

// pop goes back to the screen below the top one, or closes the panel.
func (m *Model) pop() {
	if s := m.top(); s != nil && s.kind.typing() {
		m.input.Blur()
		m.input.SetValue("")
	}
	m.panel = m.panel[:max(0, len(m.panel)-1)]
	if s := m.top(); s != nil && s.kind == screenKey {
		m.fillKey(s)
	}
}

// close closes the panel.
func (m *Model) close() {
	m.input.Blur()
	m.input.SetValue("")
	m.panel = nil
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.reap()
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		w, h := m.terminalSize()
		for _, r := range m.sessions {
			r.s.Resize(w, h)
		}
		if s := m.top(); s != nil && s.kind == screenJoinCode {
			m.input.SetWidth(m.joinFieldWidth())
		}
	case tea.PasteMsg:
		if m.sheet.open && m.sheet.view != nil {
			if _, ended := m.sheet.view.s.Exit(); !ended {
				m.sheet.view.s.Paste(msg.Content)
			}
			return m, nil
		}
		if s := m.top(); s != nil && s.kind.typing() {
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd
		}
	case sessionChanged:
		if _, ended := msg.r.s.Exit(); !ended {
			return m, m.watch(msg.r)
		}
	case stopped:
		m.stopping = slices.DeleteFunc(m.stopping, func(r *running) bool { return r == msg.r })
		m.log(markNote, "Stopped %s", msg.r.name)
	case tea.KeyPressMsg:
		return m.press(msg)
	case joinTried:
		return m, m.tried(msg)
	case joinPoll:
		return m, m.pollJoin()
	case refresh:
		// Not under a screen whose state a refresh could pull away.
		if s := m.top(); s == nil || s.kind == screenKey || s.kind == screenConfigs || s.kind == screenProjects ||
			s.kind == screenMachine || s.kind == screenJoin || s.kind == screenInvite {
			m.reread()
		}
		return m, m.tick()
	case synced:
		m.syncing = false
		for _, l := range msg.lines {
			m.log(markSync, "%s", l)
		}
		if msg.err != nil {
			m.fail(msg.err)
		}
		m.reread()
	}
	return m, nil
}

func (m Model) press(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if m.sheet.open {
		return m.pressSheet(msg)
	}
	if key == "ctrl+c" {
		return m, tea.Quit
	}
	if s := m.top(); s != nil && s.kind.asking() {
		return m.pressAsking(msg)
	}
	switch key {
	case "q":
		return m, tea.Quit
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
	case "L":
		m.wide = !m.wide
		return m, nil
	case "A":
		m.archived = !m.archived
		m.readSecrets()
		return m, nil
	}
	if s := m.top(); s != nil {
		return m, m.pressPanel(s, key)
	}
	switch key {
	case "1":
		m.tab = tabSecrets
	case "2":
		m.tab = tabMachines
	case "tab":
		m.tab = 1 - m.tab
	case "r":
		m.openSheet()
	case "c":
		m.openConfigs()
	case "p":
		m.openProjects()
	case "j", "down":
		m.move(1)
	case "k", "up":
		m.move(-1)
	default:
		if m.tab == tabSecrets {
			m.pressSecrets(key)
		} else {
			m.pressMachines(key)
		}
	}
	return m, nil
}

// move moves the cursor of the tab by d.
func (m *Model) move(d int) {
	switch m.tab {
	case tabSecrets:
		m.key = clamp(m.key+d, len(m.secrets.Keys))
	case tabMachines:
		m.machine = clamp(m.machine+d, len(m.rows()))
	}
}

// pressSecrets handles a key of the Secrets tab, the panel closed.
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
	case "enter":
		if s, ok := m.selectedSecret(); ok {
			k := screen{kind: screenKey, key: s.Key}
			m.fillKey(&k)
			m.push(k)
		}
	case "e":
		if s, ok := m.selectedSecret(); ok {
			m.edit(s)
		}
	case "a":
		if _, _, ok := m.selectedConfig(); ok {
			m.push(screen{kind: screenAddKey})
		}
	case "d":
		if s, ok := m.selectedSecret(); ok {
			m.push(screen{kind: screenUnset, key: s.Key})
		}
	case "h":
		if s, ok := m.selectedSecret(); ok {
			m.openHistory(s.Key)
		}
	case "H":
		if ref, c, ok := m.selectedConfig(); ok {
			m.openLog(ref, c.Name)
		}
	case "R":
		if len(m.secrets.Rejected) == 0 {
			return
		}
		in := m.secrets.Rejected[0].In
		name := in.Config
		p, _ := m.selectedProject()
		for _, c := range p.Configs {
			if c.ID == in.Config {
				name = c.Name
			}
		}
		m.openLog(in, name)
		if s := m.top(); s != nil && s.kind == screenHistory {
			if i := slices.IndexFunc(s.hist.rows, func(c Change) bool { return c.Status == "rejected" }); i >= 0 {
				s.hist.cursor = i
			}
		}
	}
}

// edit asks for a new value of s.
func (m *Model) edit(s Secret) {
	if strings.ContainsAny(s.Value, "\r\n") {
		m.fail(fmt.Errorf("%s holds several lines; set it with `kith secrets set %s --from-file <file>`", s.Key, s.Key))
		return
	}
	m.push(screen{kind: screenEdit, key: s.Key})
	m.input.SetValue(s.Value)
	m.input.CursorEnd()
}

// secret is the key named key of the Config in view.
func (m *Model) secret(key string) (Secret, bool) {
	i := slices.IndexFunc(m.secrets.Keys, func(s Secret) bool { return s.Key == key })
	if i < 0 {
		return Secret{}, false
	}
	return m.secrets.Keys[i], true
}

// fillKey reads what the screen of a key shows: its Conflict, if it is in
// one, and its history.
func (m *Model) fillKey(s *screen) {
	ref, _, _ := m.selectedConfig()
	s.conflict = nil
	if sec, ok := m.secret(s.key); ok && sec.Conflict {
		c, err := m.b.Conflict(ref, s.key)
		if err != nil {
			m.fail(err)
		} else {
			s.conflict = &c
			s.cursor = clamp(s.cursor, len(c.Values)+1)
		}
	}
	s.history, s.historyErr = m.b.History(ref, s.key)
}

// pressPanel handles a key on a screen of the panel that takes no text.
func (m *Model) pressPanel(s *screen, key string) tea.Cmd {
	if key == "esc" && s.kind == screenJoinWait {
		m.stopWaiting()
		return nil
	}
	if key == "esc" {
		m.pop()
		return nil
	}
	switch s.kind {
	case screenInvite:
		m.pressInvite(s, key)
	case screenCopy:
		return m.pressCopy(s, key)
	case screenKey:
		m.pressKey(s, key)
	case screenHistory:
		m.pressHistory(s, key)
	case screenChange:
		if key == "enter" {
			m.pop()
		}
	case screenConfigs:
		m.pressConfigs(s, key)
	case screenProjects:
		m.pressProjects(s, key)
	case screenMachine:
		m.pressMachine(s, key)
	case screenJoin:
		m.pressJoin(s, key)
	}
	return nil
}

// pressKey handles a key on the screen of a key.
func (m *Model) pressKey(s *screen, key string) {
	sec, ok := m.secret(s.key)
	switch key {
	case "v":
		s.reveal = !s.reveal
	case "e":
		if ok {
			m.edit(sec)
		}
	case "d":
		if ok {
			m.push(screen{kind: screenUnset, key: s.key})
		}
	case "h":
		m.openHistory(s.key)
	}
	c := s.conflict
	if c == nil {
		return
	}
	switch key {
	case "j", "down":
		s.cursor = clamp(s.cursor+1, len(c.Values)+1)
	case "k", "up":
		s.cursor = clamp(s.cursor-1, len(c.Values)+1)
	case "enter":
		if s.cursor == len(c.Values) {
			m.push(screen{kind: screenResolveValue, key: s.key, conflict: c})
			return
		}
		v := c.Values[s.cursor]
		m.resolve(*c, Edit{Key: c.Key, Value: v.Value, Unset: v.Unset})
	}
}

// resolve settles the Conflict c with e.
func (m *Model) resolve(c Conflict, e Edit) {
	notes, err := m.b.Resolve(c.In, e)
	m.notes(notes)
	if err != nil {
		m.fail(err)
		return
	}
	p, _ := m.selectedProject()
	m.log(markWrote, "Resolved %s on %s/%s", c.Key, p.Slug, c.InName)
	m.reread()
}

// whereSpaced names the Config in view as "project / config".
func (m *Model) whereSpaced() string {
	p, _ := m.selectedProject()
	_, c, _ := m.selectedConfig()
	return p.Slug + " / " + c.Name
}

// where names the Config in view as project/config.
func (m *Model) where() string {
	p, _ := m.selectedProject()
	_, c, _ := m.selectedConfig()
	return p.Slug + "/" + c.Name
}

// openHistory shows the history of key in the Config in view.
func (m *Model) openHistory(key string) {
	ref, _, _ := m.selectedConfig()
	m.openRows("History · "+key+" · "+m.whereSpaced(), key, func() ([]Change, error) { return m.b.History(ref, key) })
}

// openLog shows the log of the Config ref, called name.
func (m *Model) openLog(ref ConfigRef, name string) {
	p, _ := m.selectedProject()
	m.openRows("Log · "+p.Slug+" / "+name, "", func() ([]Change, error) { return m.b.Log(ref) })
}

// openRows shows the rows load reads under title.
func (m *Model) openRows(title, key string, load func() ([]Change, error)) {
	rows, err := load()
	if err != nil {
		m.fail(err)
		return
	}
	m.push(screen{kind: screenHistory, hist: &history{title: title, key: key, rows: rows, load: load}})
}

// pressHistory handles a key on the screen of a history or a log.
func (m *Model) pressHistory(s *screen, key string) {
	h := s.hist
	switch key {
	case "j", "down":
		h.cursor = clamp(h.cursor+1, len(h.rows))
		return
	case "k", "up":
		h.cursor = clamp(h.cursor-1, len(h.rows))
		return
	case "v":
		s.reveal = !s.reveal
		return
	}
	if len(h.rows) == 0 {
		return
	}
	row := h.rows[clamp(h.cursor, len(h.rows))]
	switch key {
	case "enter":
		m.push(screen{kind: screenChange, hist: h})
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
		m.push(screen{kind: screenConfirm, hist: h, plan: plan})
	}
}

// openConfigs opens the Config picker on the Config in view.
func (m *Model) openConfigs() {
	_, c, _ := m.selectedConfig()
	m.push(screen{kind: screenConfigs, cursor: max(0, slices.IndexFunc(m.configs(), func(x Config) bool { return x.ID == c.ID }))})
}

// pressConfigs handles a key on the Config picker: enter views the Config,
// space makes it the Active config.
func (m *Model) pressConfigs(s *screen, key string) {
	p, _ := m.selectedProject()
	cs := m.configs()
	s.cursor = clamp(s.cursor, len(cs))
	switch key {
	case "j", "down":
		s.cursor = clamp(s.cursor+1, len(cs))
	case "k", "up":
		s.cursor = clamp(s.cursor-1, len(cs))
	case "enter":
		if len(cs) > 0 {
			m.configID = cs[s.cursor].ID
			m.readSecrets()
			m.close()
		}
	case "space":
		if len(cs) == 0 {
			return
		}
		c := cs[s.cursor]
		notes, err := m.b.Use(ConfigRef{Project: p.ID, Config: c.ID})
		m.notes(notes)
		if err != nil {
			m.fail(err)
			return
		}
		m.log(markWrote, "Active config of %s is now %s", p.Slug, c.Name)
		m.load()
	}
}

// openProjects opens the Project picker on the Project in view.
func (m *Model) openProjects() {
	p, _ := m.selectedProject()
	m.push(screen{kind: screenProjects, cursor: max(0, slices.IndexFunc(m.projects(), func(x Project) bool { return x.ID == p.ID }))})
}

// pressProjects handles a key on the Project picker: enter views the
// Project, on its Active config.
func (m *Model) pressProjects(s *screen, key string) {
	ps := m.projects()
	// The row after the Projects joins one more.
	rows := len(ps) + 1
	s.cursor = clamp(s.cursor, rows)
	switch key {
	case "j", "down":
		s.cursor = clamp(s.cursor+1, rows)
	case "k", "up":
		s.cursor = clamp(s.cursor-1, rows)
	case "enter":
		if s.cursor == len(ps) {
			m.openJoinCode()
			return
		}
		if len(ps) > 0 {
			m.projectID = ps[s.cursor].ID
			m.selectActive()
			m.readSecrets()
			m.machine = 0
			m.close()
		}
	}
}

// pressAsking handles a key on a screen that asks something: text, or a
// yes before writing.
func (m Model) pressAsking(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	s := m.top()
	key := msg.String()
	switch s.kind {
	case screenUnset:
		if key == "y" {
			if m.write(Edit{Key: s.key, Unset: true}) {
				// The key is gone, and its screen with it.
				m.close()
				return m, nil
			}
		}
		m.pop()
		return m, nil
	case screenConfirm:
		switch key {
		case "v":
			s.reveal = !s.reveal
			return m, nil
		case "y":
			notes, err := s.plan.Write()
			m.notes(notes)
			if err != nil {
				m.fail(err)
			} else {
				m.log(markWrote, "%s", s.plan.Done)
			}
			m.load()
			m.readSecrets()
			if rows, err := s.hist.load(); err == nil {
				s.hist.rows = rows
			}
		}
		m.pop()
		return m, nil
	case screenRevokeInvites:
		if key == "y" {
			m.revokeInvites()
			return m, nil
		}
		m.pop()
		return m, nil
	case screenJoinDone:
		m.pressJoinDone(key)
		return m, nil
	case screenAsk:
		if key == "y" {
			notes, err := s.ask.Write()
			m.notes(notes)
			if err != nil {
				m.fail(err)
			} else {
				m.log(markWrote, "%s", s.ask.Done)
			}
			m.pop()
			m.reread()
			return m, nil
		}
		m.pop()
		return m, nil
	}
	switch key {
	case "esc":
		if s.kind == screenJoinCode && m.noProjects() && len(m.panel) == 1 {
			// Nothing under it to go back to.
			return m, nil
		}
		m.pop()
		return m, nil
	case "enter":
		value := m.input.Value()
		switch s.kind {
		case screenJoinCode:
			return m, m.startJoin(s)
		case screenMemberName:
			name := strings.TrimSpace(value)
			m.pop()
			if j := m.top(); j != nil && j.kind == screenJoin && name != "" {
				j.join.isNew, j.join.newName = true, name
			}
			return m, nil
		case screenAddKey:
			if k := strings.TrimSpace(value); k != "" {
				s.kind, s.key = screenAddValue, k
				m.input.SetValue("")
			}
			return m, nil
		case screenResolveValue:
			c := *s.conflict
			m.pop()
			m.resolve(c, Edit{Key: c.Key, Value: value})
			return m, nil
		}
		key := s.key
		m.pop()
		m.write(Edit{Key: key, Value: value})
		return m, nil
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

// write writes edits to the Config in view and reads it again, reporting
// whether it wrote.
func (m *Model) write(edits ...Edit) bool {
	ref, _, ok := m.selectedConfig()
	if !ok {
		return false
	}
	notes, err := m.b.Write(ref, edits...)
	m.notes(notes)
	if err != nil {
		m.fail(err)
		return false
	}
	for _, e := range edits {
		verb := "Set"
		if e.Unset {
			verb = "Unset"
		}
		m.log(markWrote, "%s %s on %s", verb, e.Key, m.where())
	}
	m.reread()
	for i, s := range m.secrets.Keys {
		if s.Key == edits[0].Key {
			m.key = i
		}
	}
	return true
}

func (m *Model) selectedSecret() (Secret, bool) {
	if m.secretsErr != nil || len(m.secrets.Keys) == 0 {
		return Secret{}, false
	}
	m.key = clamp(m.key, len(m.secrets.Keys))
	return m.secrets.Keys[m.key], true
}

func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	if x, y, ok := m.sessionCursor(); ok {
		v.Cursor = tea.NewCursor(x, y)
	}
	return v
}

// refreshEvery is how often Run reads the state on disk again, to show
// what the Agent synced meanwhile.
const refreshEvery = 5 * time.Second

// refresh is the timer of Run.
type refresh struct{}

// Run runs the TUI on b until the user quits, with opts for the program
// (input, output). It reads the state on disk again every few seconds.
// The Named commands still running when it quits are stopped, and cleaned
// up, before it returns.
func Run(b Backend, opts ...tea.ProgramOption) error {
	m := New(b)
	m.refresh = refreshEvery
	m.live = true
	final, err := tea.NewProgram(m, opts...).Run()
	if f, ok := final.(Model); ok {
		f.stopSessions()
	}
	return err
}

func (m Model) tick() tea.Cmd {
	if m.refresh == 0 {
		return nil
	}
	return tea.Tick(m.refresh, func(time.Time) tea.Msg { return refresh{} })
}
