package tui_test

import (
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/nd2204/kith/internal/tui"
)

// fake is a Backend held in memory.
type fake struct {
	world   tui.World
	secrets map[string][]tui.Secret
	// writes are the edits written, as "config KEY=value" or "config -KEY".
	writes []string
	synced int
	// conflicts are by "config/KEY"; history by "config/KEY" and logs by
	// config.
	conflicts map[string]tui.Conflict
	history   map[string][]tui.Change
	logs      map[string][]tui.Change
	// planned are the plans asked for, as "rollback config change KEY" or
	// "reapply config change".
	planned []string
	// stgNotes are the banners of stg: its Secrets but the keys.
	stgNotes tui.Secrets
	// devRejected are the rejected Changes dev's Secrets report.
	devRejected []tui.Rejected
	// blocked are why Named commands cannot run, by name; sessions the
	// Named commands started, in order; startErr fails Start.
	blocked  map[string]string
	sessions []*fakeSession
	startErr error
	// issued are the Invites issued, as "project ttl"; revoked how many
	// were revoked; copied what went to the system clipboard, copyErr
	// failing it.
	issued  []string
	revoked int
	copied  []string
	copyErr error
	// tries are the outcomes of Join, one per try, the last repeated;
	// joined the codes it was tried with, installed set by InstallAgent.
	tries     []try
	joined    []string
	installed bool
}

// Load returns a copy of the world, as a real Backend reads it afresh.
func (f *fake) Load() (tui.World, error) {
	w := f.world
	w.Projects = slices.Clone(w.Projects)
	for i := range w.Projects {
		p := &w.Projects[i]
		p.Configs = slices.Clone(p.Configs)
		p.Joins = slices.Clone(p.Joins)
		p.Machines = slices.Clone(p.Machines)
		for j := range p.Machines {
			p.Machines[j].Grants = slices.Clone(p.Machines[j].Grants)
		}
	}
	return w, nil
}

func (f *fake) Secrets(r tui.ConfigRef) (tui.Secrets, error) {
	if c := f.config(r); !c.Readable {
		return tui.Secrets{}, fmt.Errorf("no Grant on config %q", c.Name)
	}
	out := tui.Secrets{Keys: f.secrets[r.Config]}
	if r.Config == "stg" {
		out.Rejected, out.Missing, out.Frozen = f.stgNotes.Rejected, f.stgNotes.Missing, f.stgNotes.Frozen
	}
	if r.Config == "dev" {
		out.Rejected = f.devRejected
	}
	return out, nil
}

func (f *fake) config(r tui.ConfigRef) *tui.Config {
	for i := range f.world.Projects {
		p := &f.world.Projects[i]
		for j := range p.Configs {
			if p.ID == r.Project && p.Configs[j].ID == r.Config {
				return &p.Configs[j]
			}
		}
	}
	panic("no config " + r.Config)
}

func (f *fake) Write(r tui.ConfigRef, edits ...tui.Edit) ([]string, error) {
	if f.config(r).Archived {
		return nil, fmt.Errorf("config %q is archived", f.config(r).Name)
	}
	keys := f.secrets[r.Config]
	for _, e := range edits {
		i := slices.IndexFunc(keys, func(s tui.Secret) bool { return s.Key == e.Key })
		switch {
		case e.Unset:
			f.writes = append(f.writes, r.Config+" -"+e.Key)
			if i >= 0 {
				keys = slices.Delete(keys, i, i+1)
			}
		default:
			f.writes = append(f.writes, r.Config+" "+e.Key+"="+e.Value)
			if i >= 0 {
				keys[i].Value = e.Value
			} else {
				keys = append(keys, tui.Secret{Key: e.Key, Value: e.Value})
				slices.SortFunc(keys, func(a, b tui.Secret) int { return strings.Compare(a.Key, b.Key) })
			}
		}
	}
	f.secrets[r.Config] = keys
	return nil, nil
}

func (f *fake) Use(r tui.ConfigRef) ([]string, error) {
	for i := range f.world.Projects {
		p := &f.world.Projects[i]
		if p.ID != r.Project {
			continue
		}
		for j := range p.Configs {
			p.Configs[j].Active = p.Configs[j].ID == r.Config
		}
	}
	return nil, nil
}

func (f *fake) Sync(context.Context) ([]string, error) {
	f.synced++
	return []string{"synced with bob-mbp: pulled 2, pushed 0"}, nil
}

func (f *fake) Conflict(r tui.ConfigRef, key string) (tui.Conflict, error) {
	c, ok := f.conflicts[r.Config+"/"+key]
	if !ok {
		return tui.Conflict{}, fmt.Errorf("no conflict on %s", key)
	}
	return c, nil
}

func (f *fake) Resolve(r tui.ConfigRef, e tui.Edit) ([]string, error) {
	if _, ok := f.conflicts[r.Config+"/"+e.Key]; !ok {
		return nil, fmt.Errorf("no conflict on %s in %s", e.Key, r.Config)
	}
	delete(f.conflicts, r.Config+"/"+e.Key)
	f.writes = append(f.writes, "resolve "+r.Config+" "+e.Key+"="+e.Value)
	for i, s := range f.secrets[r.Config] {
		if s.Key == e.Key {
			f.secrets[r.Config][i].Value, f.secrets[r.Config][i].Conflict = e.Value, false
		}
	}
	return nil, nil
}

func (f *fake) History(r tui.ConfigRef, key string) ([]tui.Change, error) {
	h, ok := f.history[r.Config+"/"+key]
	if !ok {
		return nil, fmt.Errorf("key %s has no history in config %q", key, r.Config)
	}
	return h, nil
}

func (f *fake) Log(r tui.ConfigRef) ([]tui.Change, error) { return f.logs[r.Config], nil }

func (f *fake) Rollback(r tui.ConfigRef, change, key string) (tui.Plan, error) {
	f.planned = append(f.planned, strings.TrimSpace("rollback "+r.Config+" "+change+" "+key))
	return f.plan("Roll back "+key+" in config \""+r.Config+"\" to "+change, "rolled back "+key), nil
}

func (f *fake) Reapply(r tui.ConfigRef, change string) (tui.Plan, error) {
	f.planned = append(f.planned, "reapply "+r.Config+" "+change)
	return f.plan("Reapply "+change+" to config \""+r.Config+"\"", "reapplied "+change), nil
}

// project is the Project with id.
func (f *fake) project(id string) *tui.Project {
	for i := range f.world.Projects {
		if f.world.Projects[i].ID == id {
			return &f.world.Projects[i]
		}
	}
	panic("no project " + id)
}

// machine is the Machine with fingerprint fp of Project id.
func (f *fake) machine(id, fp string) *tui.Machine {
	p := f.project(id)
	for i := range p.Machines {
		if p.Machines[i].Fingerprint == fp {
			return &p.Machines[i]
		}
	}
	panic("no machine " + fp)
}

func (f *fake) Grant(r tui.ConfigRef, fp string) (tui.Confirm, error) {
	m := f.machine(r.Project, fp)
	if slices.Contains(m.Grants, r.Config) {
		return tui.Confirm{}, fmt.Errorf("%s already has a Grant on %s", m.Name, r.Config)
	}
	return tui.Confirm{
		Title: "Grant " + r.Config + " to " + m.Name,
		Lines: []string{m.Name + " reads and writes " + r.Config + " once it syncs"},
		Done:  "Granted " + r.Config + " to " + m.Name,
		Write: func() ([]string, error) {
			m := f.machine(r.Project, fp)
			m.Grants = append(m.Grants, r.Config)
			f.writes = append(f.writes, "grant "+r.Config+" to "+m.Name)
			return nil, nil
		},
	}, nil
}

func (f *fake) Revoke(r tui.ConfigRef, fp string) (tui.Confirm, error) {
	m := f.machine(r.Project, fp)
	if !slices.Contains(m.Grants, r.Config) {
		return tui.Confirm{}, fmt.Errorf("%s has no Grant on %s", m.Name, r.Config)
	}
	return tui.Confirm{
		Title: "Revoke " + r.Config + " from " + m.Name,
		Lines: []string{"  " + r.Config + "'s data key will be rotated; 2 keys will be flagged as needing rotation"},
		Done:  "revoked " + r.Config + " from " + m.Name,
		Write: func() ([]string, error) {
			m := f.machine(r.Project, fp)
			m.Grants = slices.DeleteFunc(m.Grants, func(c string) bool { return c == r.Config })
			f.writes = append(f.writes, "revoke "+r.Config+" from "+m.Name)
			return nil, nil
		},
	}, nil
}

func (f *fake) Approve(id string, a tui.Approval) ([]string, error) {
	p := f.project(id)
	i := slices.IndexFunc(p.Joins, func(j tui.JoinRequest) bool { return j.Fingerprint == a.Fingerprint })
	if i < 0 {
		return nil, fmt.Errorf("no join request %s", a.Fingerprint)
	}
	same := ""
	var grants []string
	if a.SameAs != "" {
		m := f.machine(id, a.SameAs)
		same, grants = " same as "+m.Name, slices.Clone(m.Grants)
	}
	f.writes = append(f.writes, "approve "+p.Joins[i].Name+" as "+a.Member+same)
	p.Machines = append(p.Machines, tui.Machine{Name: p.Joins[i].Name, Fingerprint: a.Fingerprint, Member: a.Member, Grants: grants, Behind: -1})
	p.Joins = slices.Delete(p.Joins, i, i+1)
	return nil, nil
}

func (f *fake) Deny(id, fp string) ([]string, error) {
	p := f.project(id)
	i := slices.IndexFunc(p.Joins, func(j tui.JoinRequest) bool { return j.Fingerprint == fp })
	if i < 0 {
		return nil, fmt.Errorf("no join request %s", fp)
	}
	f.writes = append(f.writes, "deny "+p.Joins[i].Name)
	p.Joins = slices.Delete(p.Joins, i, i+1)
	return nil, nil
}

// plan restores STRIPE_KEY to sk_live_old, a value once flagged.
func (f *fake) plan(title, done string) tui.Plan {
	return tui.Plan{
		Title: title, Done: done,
		Restores: []tui.Restore{{Key: "STRIPE_KEY", From: "sk_test_123", To: "sk_live_old", Flagged: true}},
		Write: func() ([]string, error) {
			f.writes = append(f.writes, "plan "+done)
			return nil, nil
		},
	}
}

// newFake is two Projects: vet45 with dev (Active), its Branch config
// dev_alice, stg and an archived old, held by alice-mbp (this Machine, of
// the Admin alice) and bob-mbp; and shared, where alice is no Admin and has
// no Grant on prd.
func newFake() *fake {
	synced := time.Now().Add(-3 * time.Minute)
	return &fake{
		world: tui.World{
			Current: "p1",
			Projects: []tui.Project{
				{
					ID: "p1", Slug: "vet45", Setup: "apps/erp/kith.yaml",
					Configs: []tui.Config{
						{ID: "dev", Name: "dev", Active: true, Readable: true, LastSync: synced},
						{ID: "dev_alice", Name: "dev_alice", Root: "dev", Readable: true},
						{ID: "stg", Name: "stg", Readable: true},
						{ID: "old", Name: "old", Archived: true, Readable: true},
					},
					Commands: []tui.Command{
						{Name: "debug", Run: "flutter run", Description: "Run the app"},
						{Name: "deploy", Run: "fastlane deploy", Environments: []string{"stg"}},
					},
					Machines: []tui.Machine{
						{Name: "bob-mbp", Member: "bob", Fingerprint: "9f8e7d6c5b4a", Grants: []string{"dev"}, Behind: -1},
						{Name: "alice-mbp", Member: "alice", Admin: true, Fingerprint: "ab12cd34ef56", Self: true, Grants: []string{"dev", "dev_alice", "stg"}, Online: true, Behind: -1},
					},
					Members: []tui.Member{{Name: "alice", Admin: true}, {Name: "bob"}},
				},
				{
					ID: "p2", Slug: "shared",
					Configs:  []tui.Config{{ID: "prd", Name: "prd"}},
					Machines: []tui.Machine{{Name: "alice-mbp", Member: "alice", Self: true, Behind: -1}},
				},
			},
		},
		secrets: map[string][]tui.Secret{
			"dev": {
				{Key: "API_URL", Value: "https://dev.example.com"},
				{Key: "STRIPE_KEY", Value: "sk_test_123"},
			},
			"dev_alice": {
				{Key: "API_URL", Value: "http://localhost:8080", Override: true},
				{Key: "SENTRY_DSN", Value: "${shared.prd.SENTRY_DSN}", Inherited: "dev"},
				{Key: "STRIPE_KEY", Value: "sk_test_123", Inherited: "dev"},
			},
			"stg": {{Key: "API_URL", Value: "https://stg.example.com"}},
			"old": {{Key: "LEGACY", Value: "1"}},
		},
		conflicts: map[string]tui.Conflict{},
		history:   map[string][]tui.Change{},
		logs:      map[string][]tui.Change{},
	}
}

// withConflict puts STRIPE_KEY of dev in Conflict between bob-mbp's value,
// in use, and alice-mini's.
func withConflict(f *fake) *fake {
	now := time.Now()
	f.world.Projects[0].Configs[0].Conflicts = 1
	f.secrets["dev"][1].Conflict = true
	f.conflicts["dev/STRIPE_KEY"] = tui.Conflict{
		Key: "STRIPE_KEY", In: tui.ConfigRef{Project: "p1", Config: "dev"}, InName: "dev",
		Values: []tui.Contender{
			{Value: "sk_test_123", Machine: "bob-mbp", Time: now.Add(-5 * time.Minute)},
			{Value: "sk_test_777", Machine: "alice-mini", Time: now.Add(-6 * time.Minute)},
		},
	}
	f.history["dev/STRIPE_KEY"] = []tui.Change{
		{Short: "b0b0b0b", Time: now.Add(-5 * time.Minute), Machine: "bob-mbp (bob)", Op: "set", Value: "sk_test_123", Writes: true, Status: "valid", Notes: []string{"conflict"}},
		{Short: "a1a1a1a", Time: now.Add(-6 * time.Minute), Machine: "alice-mini (alice)", Op: "set", Value: "sk_test_777", Writes: true, Status: "valid", Notes: []string{"conflict"}},
	}
	return f
}

// driver runs a model the way Bubble Tea would, without a terminal:
// commands are run at once and their messages fed back.
type driver struct {
	t    *testing.T
	m    tea.Model
	quit bool
	// msgs are the messages commands returned, in order.
	msgs []tea.Msg
}

// masked is how a hidden value shows.
const masked = "••••••••"

func start(t *testing.T, b tui.Backend) *driver {
	t.Helper()
	d := &driver{t: t, m: tui.New(b)}
	d.send(tea.WindowSizeMsg{Width: 120, Height: 36})
	d.run(d.m.Init())
	return d
}

func (d *driver) send(msg tea.Msg) {
	var cmd tea.Cmd
	d.m, cmd = d.m.Update(msg)
	d.run(cmd)
}

// run runs cmd and what it leads to. A model from New never refreshes on a
// timer, so no command here waits.
func (d *driver) run(cmd tea.Cmd) {
	if cmd == nil {
		return
	}
	msg := cmd()
	if msg != nil {
		d.msgs = append(d.msgs, msg)
	}
	switch msg := msg.(type) {
	case nil:
	case tea.QuitMsg:
		d.quit = true
	case tea.BatchMsg:
		for _, c := range msg {
			d.run(c)
		}
	default:
		d.send(msg)
	}
}

// press types keys: names such as "tab", "enter", "esc", "space", or text,
// one key per rune.
func (d *driver) press(keys ...string) {
	for _, k := range keys {
		switch k {
		case "tab":
			d.send(tea.KeyPressMsg{Code: tea.KeyTab})
		case "enter":
			d.send(tea.KeyPressMsg{Code: tea.KeyEnter})
		case "esc":
			d.send(tea.KeyPressMsg{Code: tea.KeyEscape})
		case "space":
			d.send(tea.KeyPressMsg{Code: tea.KeySpace, Text: " "})
		case "backspace":
			d.send(tea.KeyPressMsg{Code: tea.KeyBackspace})
		case "up":
			d.send(tea.KeyPressMsg{Code: tea.KeyUp})
		case "down":
			d.send(tea.KeyPressMsg{Code: tea.KeyDown})
		default:
			for _, r := range k {
				d.send(tea.KeyPressMsg{Code: r, Text: string(r)})
			}
		}
	}
}

// screen is what the terminal shows, colours stripped.
func (d *driver) screen() string {
	return ansi.Strip(d.m.View().Content)
}

// line is the first line of the screen holding all of parts, or "".
func (d *driver) line(parts ...string) string {
	for _, l := range strings.Split(d.screen(), "\n") {
		if !slices.ContainsFunc(parts, func(p string) bool { return !strings.Contains(l, p) }) {
			return l
		}
	}
	return ""
}

func (d *driver) wantLine(parts ...string) {
	d.t.Helper()
	if d.line(parts...) == "" {
		d.t.Fatalf("no line with %q on screen:\n%s", parts, d.screen())
	}
}

func (d *driver) wantNoLine(parts ...string) {
	d.t.Helper()
	if l := d.line(parts...); l != "" {
		d.t.Fatalf("line %q has %q; want none:\n%s", l, parts, d.screen())
	}
}

// header is the first line of the screen.
func (d *driver) header() string {
	return strings.SplitN(d.screen(), "\n", 2)[0]
}

func (d *driver) wantHeader(parts ...string) {
	d.t.Helper()
	h := d.header()
	for _, p := range parts {
		if !strings.Contains(h, p) {
			d.t.Fatalf("header %q lacks %q:\n%s", h, p, d.screen())
		}
	}
}

func (d *driver) wantNoHeader(part string) {
	d.t.Helper()
	if h := d.header(); strings.Contains(h, part) {
		d.t.Fatalf("header %q has %q", h, part)
	}
}

// wantStyled fails unless text is drawn, somewhere, right after a style
// holding the SGR parameter code: "1" bold, "2" faint, "32" green, "35"
// magenta.
func (d *driver) wantStyled(text, code string) {
	d.t.Helper()
	re := regexp.MustCompile(`\x1b\[([0-9;]*)m` + regexp.QuoteMeta(text))
	for _, m := range re.FindAllStringSubmatch(d.m.View().Content, -1) {
		if slices.Contains(strings.Split(m[1], ";"), code) {
			return
		}
	}
	d.t.Fatalf("%q is never drawn in style %s", text, code)
}

// wantNotStyled fails if text is drawn right after a style holding the
// SGR parameter code.
func (d *driver) wantNotStyled(text, code string) {
	d.t.Helper()
	if !strings.Contains(d.m.View().Content, text) {
		d.t.Fatalf("%q is not drawn", text)
	}
	re := regexp.MustCompile(`\x1b\[([0-9;]*)m` + regexp.QuoteMeta(text))
	for _, m := range re.FindAllStringSubmatch(d.m.View().Content, -1) {
		if slices.Contains(strings.Split(m[1], ";"), code) {
			d.t.Fatalf("%q is drawn in style %s", text, code)
		}
	}
}

func (d *driver) wantWrites(f *fake, want ...string) {
	d.t.Helper()
	if !slices.Equal(f.writes, want) {
		d.t.Fatalf("writes = %q, want %q", f.writes, want)
	}
}

func TestOpensOnTheActiveConfigWithValuesMasked(t *testing.T) {
	d := start(t, newFake())
	d.wantHeader("kith │ [p] vet45 › [c] dev ● active", "synced 3m ago")
	d.wantNoHeader("run on")
	// Tabs name their key, not how many rows they hold.
	d.wantLine("[1] Secrets", "[2] Machines")
	d.wantNoLine("Secrets 2")
	d.wantLine("API_URL", "••••••••")
	d.wantNoLine("https://dev.example.com")
	d.wantNoLine("dev_alice")
}

func TestHeaderSaysWhoThisMachineIsInTheProject(t *testing.T) {
	d := start(t, newFake())
	d.wantHeader("alice@alice-mbp · Admin")

	d.press("p", "j", "enter")
	d.wantHeader("[p] shared", "alice@alice-mbp · Member")
}

func TestANarrowHeaderDropsTheSyncBeforeTheConfig(t *testing.T) {
	d := start(t, newFake())
	// The count of commands goes first, then the sync.
	d.send(tea.WindowSizeMsg{Width: 100, Height: 20})
	d.wantHeader("[p] vet45 › [c] dev ● active   [r] run", "alice@alice-mbp · Admin", "peers")
	d.wantNoHeader("commands")
	d.wantNoHeader("synced")
	d.send(tea.WindowSizeMsg{Width: 75, Height: 20})
	d.wantHeader("[p] vet45 › [c] dev ● active   [r] run", "alice@alice-mbp · Admin")
	d.wantNoHeader("peers")
	d.send(tea.WindowSizeMsg{Width: 50, Height: 20})
	d.wantHeader("[p] vet45 › [c] dev ● active   [r] run")
	d.wantNoHeader("alice@")
}

func TestConfigPickerShowsTheTreeAndEnterChangesTheConfigInView(t *testing.T) {
	d := start(t, newFake())
	d.press("c")
	d.wantLine("Configs")
	d.wantLine("▌", "● dev")
	d.wantLine("└─ dev_alice")
	d.wantLine("stg")

	d.press("j", "enter")
	d.wantNoLine("Configs")
	d.wantHeader("[c] dev_alice ↳ dev", "[r] run on dev", "never synced")
	d.wantNoHeader("active")
	d.wantLine("API_URL", "override")
	d.wantLine("STRIPE_KEY", "↳ dev")

	d.press("c", "j", "enter")
	d.wantHeader("[c] stg", "[r] run on dev")
}

func TestProjectPickerViewsAnotherProjectOnItsActiveConfig(t *testing.T) {
	d := start(t, newFake())
	d.press("p")
	d.wantLine("▌", "vet45", "apps/erp/kith.yaml")
	d.press("j", "enter")
	d.wantHeader("[p] shared", "[c] prd", "no Grant")
	d.wantLine(`no Grant on config "prd"`)
}

func TestRevealsOneValueOrAllWithReferencesAsWritten(t *testing.T) {
	d := start(t, newFake())
	d.press("c", "j", "enter")
	// A reference is no secret: it shows as written, masked or not.
	d.wantLine("SENTRY_DSN", "${shared.prd.SENTRY_DSN}", "↳ dev")
	d.press("v")
	d.wantLine("API_URL", "http://localhost:8080")
	d.wantNoLine("sk_test_123")

	d.press("v")
	d.wantNoLine("http://localhost:8080")

	d.press("V")
	d.wantLine("API_URL", "http://localhost:8080")
	d.wantLine("SENTRY_DSN", "${shared.prd.SENTRY_DSN}", "↳ dev")
	d.wantLine("STRIPE_KEY", "sk_test_123")

	d.press("V")
	d.wantNoLine("sk_test_123")
}

func TestAValueWithAReferenceInItStaysMasked(t *testing.T) {
	f := newFake()
	f.secrets["dev"] = append(f.secrets["dev"], tui.Secret{Key: "DB_URL", Value: "postgres://u:${shared.prd.PW}@db"})
	d := start(t, f)
	d.wantLine("DB_URL", "••••••••")
	d.wantNoLine("postgres://")
}

func TestKeyTableCountsTheKeysAndShowsFromOnlyOnABranchConfig(t *testing.T) {
	d := start(t, newFake())
	d.wantLine("KEY · 2", "VALUE")
	d.wantNoLine("FROM")

	d.press("c", "j", "enter")
	d.wantLine("KEY · 3", "VALUE", "FROM")
	d.wantLine("API_URL", "override")
}

func TestKeyFlagsShowBesideThePanel(t *testing.T) {
	f := withConflict(newFake())
	f.secrets["dev"][0].Rotate = true
	d := start(t, f)
	d.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	d.press("enter")
	// Beside the panel a banner keeps what is wrong over the key to act.
	d.wantLine("⚠ 1 Conflict on STRIPE_KEY", "│")
	d.wantNoLine("enter on the key")
	// The flags are on the left of the list, which the panel narrows.
	for key, flag := range map[string]string{"API_URL": "⟳", "STRIPE_KEY": "⚠"} {
		l := d.line(key, "••••••••", "│")
		if left, _, _ := strings.Cut(l, "││"); !strings.Contains(left, flag) {
			t.Errorf("row of %s %q shows no %s left of the panel", key, l, flag)
		}
	}
}

func TestSecretsAreColouredByWhatTheyAre(t *testing.T) {
	d := start(t, newFake())
	// The row of the cursor is bold; a masked value faint.
	d.wantStyled("API_URL", "1")
	d.wantStyled(masked, "2")
	d.press("V")
	// A revealed value stands out of the masked ones: not faint.
	d.wantNotStyled("https://dev.example.com", "2")

	d.press("V", "c", "j", "enter")
	// A reference is magenta; an inherited row faint, an override not.
	d.wantStyled("${shared.prd.SENTRY_DSN}", "35")
	d.wantStyled("STRIPE_KEY", "2")
	d.wantStyled("↳ dev", "2")
}

func TestMachinesMarkThisMachineInTheAccentAndAdminsBold(t *testing.T) {
	d := start(t, newFake())
	d.press("2")
	d.wantStyled("★", "32")
	d.wantStyled("you", "32")
	d.wantStyled("Admin", "1")
	d.wantStyled("bob", "2")
}

// below is the line of the screen right after the first holding text.
func (d *driver) below(text string) string {
	lines := strings.Split(d.screen(), "\n")
	for i, l := range lines[:len(lines)-1] {
		if strings.Contains(l, text) {
			return lines[i+1]
		}
	}
	d.t.Fatalf("no line with %q on screen:\n%s", text, d.screen())
	return ""
}

func TestTableHeadersAreFaintAndRuledOffFromTheRows(t *testing.T) {
	d := start(t, newFake())
	// Faint, never bold: bold is the row of the cursor.
	d.wantStyled("KEY · 2", "2")
	d.wantNotStyled("KEY · 2", "1")
	if l := d.below("KEY · 2"); !strings.HasPrefix(strings.TrimSpace(strings.Trim(l, "│")), "────") {
		t.Errorf("line under the header = %q, want a rule", l)
	}

	d.press("2")
	d.wantStyled("MACHINE", "2")
	if l := d.below("MACHINE"); !strings.HasPrefix(strings.TrimSpace(strings.Trim(l, "│")), "────") {
		t.Errorf("line under the header = %q, want a rule", l)
	}
	// This machine is set apart from the others by a dashed rule.
	if l := d.below("alice-mbp you"); !strings.HasPrefix(strings.TrimSpace(strings.Trim(l, "│")), "┄┄┄┄") {
		t.Errorf("line under this machine = %q, want a dashed rule", l)
	}
}

// panel is the text inside the box of the right panel, line by line: the
// rows where the box of the list meets it, "││".
func (d *driver) panel() []string {
	var out []string
	for _, l := range strings.Split(d.screen(), "\n") {
		if _, right, ok := strings.Cut(l, "││"); ok {
			right = strings.TrimPrefix(strings.TrimSuffix(right, "│"), " ")
			out = append(out, strings.TrimRight(right, " "))
		}
	}
	return out
}

func TestKeyPanelWrapsALongValueInsteadOfCuttingIt(t *testing.T) {
	f := newFake()
	long := strings.Repeat("abcdefghij", 10) + " tail  with  spaces"
	f.secrets["dev"][0].Value = long
	d := start(t, f)
	d.send(tea.WindowSizeMsg{Width: 80, Height: 30})
	d.press("enter", "v")
	got := strings.Join(d.panel(), "")
	if !strings.Contains(got, long) {
		t.Errorf("the panel does not show the whole value %q:\n%s", long, d.screen())
	}
	for _, l := range d.panel() {
		if strings.Contains(l, "abcde") && strings.HasSuffix(l, "…") {
			t.Errorf("value row %q is cut, not wrapped", l)
		}
	}
}

func TestEditInThePanelWritesTheNewValueAndLogsItInActivity(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("j", "e")
	d.wantLine("│", "Edit STRIPE_KEY in vet45 / dev")
	d.press("backspace", "backspace", "backspace", "q0 4", "enter")
	d.wantWrites(f, "dev STRIPE_KEY=sk_test_q0 4")
	d.wantNoLine("Edit STRIPE_KEY")
	d.wantLine("Set STRIPE_KEY on vet45/dev")

	d.press("e", "x", "esc")
	d.wantWrites(f, "dev STRIPE_KEY=sk_test_q0 4")
	d.wantNoLine("Edit STRIPE_KEY")
}

func TestWriteErrorsGoToActivity(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("A", "c", "j", "j", "j", "enter")
	d.wantHeader("[c] old", "archived", "[r] run on dev")
	d.press("e", "2", "enter")
	d.wantLine(`config "old" is archived`)
}

func TestAddAsksForTheKeyThenItsValue(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("a")
	d.wantLine("│", "New key in vet45 / dev")
	d.press("DB_URL", "enter")
	d.wantLine("│", "Value for DB_URL")
	d.press("postgres://x", "enter")
	d.wantWrites(f, "dev DB_URL=postgres://x")
	d.wantLine("▌", "DB_URL", "••••••••")
	d.wantLine("Set DB_URL on vet45/dev")
}

func TestUnsetAsksFirst(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("j", "d")
	d.wantLine("│", "Unset STRIPE_KEY in vet45 / dev?")
	d.press("n")
	d.wantWrites(f)
	d.wantNoLine("Unset STRIPE_KEY")
	d.wantLine("STRIPE_KEY", "••••••••")

	d.press("d", "y")
	d.wantWrites(f, "dev -STRIPE_KEY")
	d.wantNoLine("STRIPE_KEY", "••••••••")
	d.wantLine("Unset STRIPE_KEY on vet45/dev")
}

func TestSpaceInTheConfigPickerMakesTheConfigActiveWithoutViewingIt(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("c", "j", "j")
	d.wantNoLine("●", "stg")
	d.press("space")
	d.wantLine("● stg")
	d.wantNoLine("● dev")
	d.wantLine("Active config of vet45 is now stg")
	d.wantHeader("[c] dev", "[r] run on stg")
	d.wantNoHeader("active")
	if !f.world.Projects[0].Configs[2].Active {
		t.Errorf("space did not make stg the Active config")
	}
}

func TestViewingAConfigLeavesTheActiveConfigAlone(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("c", "j", "j", "enter")
	d.wantHeader("[c] stg", "[r] run on dev")
	if !f.world.Projects[0].Configs[0].Active {
		t.Errorf("viewing stg changed the Active config")
	}
	d.press("c")
	d.wantLine("● dev")
}

func TestArchivedConfigsShowOnlyWhenAsked(t *testing.T) {
	d := start(t, newFake())
	d.press("c")
	d.wantNoLine("old")
	d.press("A")
	d.wantLine("old", "archived")
	d.press("A")
	d.wantNoLine("old")
}

func TestSyncReportsInActivityAndReadsAgain(t *testing.T) {
	f := newFake()
	d := start(t, f)
	f.secrets["dev"] = append(f.secrets["dev"], tui.Secret{Key: "ZZ_FROM_BOB", Value: "1"})
	d.press("s")
	if f.synced != 1 {
		t.Fatalf("synced %d times, want 1", f.synced)
	}
	d.wantLine("synced with bob-mbp: pulled 2, pushed 0")
	d.wantLine("ZZ_FROM_BOB")
}

func TestQuitsOnQUnlessTyping(t *testing.T) {
	d := start(t, newFake())
	d.press("a", "q")
	if d.quit {
		t.Fatalf("q quit while typing a key name")
	}
	d.press("esc", "q")
	if !d.quit {
		t.Errorf("q did not quit")
	}
}

func TestMachinesTabListsThisMachineFirst(t *testing.T) {
	d := start(t, newFake())
	d.press("2")
	d.wantLine("▌", "★ alice-mbp you", "alice · Admin")
	if s := d.screen(); strings.Index(s, "bob-mbp") < strings.Index(s, "alice-mbp you") {
		t.Errorf("bob-mbp lists before this machine:\n%s", s)
	}
	d.wantNoLine("API_URL")

	d.press("tab")
	d.wantLine("API_URL")
}

func TestKeyBarKeepsTheKeysOfTheScreenOverTheCommonOnes(t *testing.T) {
	d := start(t, newFake())
	d.wantLine("enter open", "e edit", "h/H history/log", "s sync", "q quit")

	d.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	d.wantLine("enter open", "e edit")
	d.wantNoLine("q quit")
	// Narrower than its own keys, the bar drops whole ones from the end.
	d.send(tea.WindowSizeMsg{Width: 40, Height: 24})
	lines := strings.Split(d.screen(), "\n")
	if bar := lines[len(lines)-1]; !strings.Contains(bar, "e edit") || strings.Contains(bar, "…") {
		t.Errorf("key bar at 40 columns = %q, want whole keys only", bar)
	}

	// A screen asking something has only its own keys.
	d.send(tea.WindowSizeMsg{Width: 120, Height: 36})
	d.press("j", "d")
	d.wantLine("y unset", "n cancel")
	d.wantNoLine("s sync")
}

func TestFooterTellsOfANewerKith(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.wantNoLine("available")
	f.world.Update = "v0.4.0"
	d.press("s")
	d.wantLine("enter open", "kith v0.4.0 available")
}

func TestTheConfigInViewStaysWhenOthersArrive(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("c", "j", "j", "enter")
	d.wantHeader("[c] stg", "[r] run on dev")
	p := &f.world.Projects[0]
	p.Configs = append([]tui.Config{{ID: "alpha", Name: "alpha", Readable: true}}, p.Configs...)
	d.press("s")
	d.wantHeader("[c] stg", "[r] run on dev")
	d.press("c")
	d.wantLine("alpha")
	d.wantLine("▌", "stg")
}

func TestActivityShowsTheTwoLatestEventsAndLWidensIt(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.wantLine("─ Activity ─")
	d.wantNoLine("L more")
	d.wantLine("nothing yet this session")
	for _, k := range []string{"ONE", "TWO", "THREE"} {
		d.press("a", k, "enter", "x", "enter")
	}
	d.wantLine("─ Activity ─", "L more ─")
	d.wantLine("✓ Set THREE on vet45/dev")
	d.wantLine("✓ Set TWO on vet45/dev")
	d.wantNoLine("Set ONE on vet45/dev")
	if s := d.screen(); strings.Index(s, "Set THREE") > strings.Index(s, "Set TWO") {
		t.Errorf("Activity is not newest first:\n%s", s)
	}
	// The time is the minute, at the end of the line.
	if l := d.line("Set THREE"); !regexp.MustCompile(`Set THREE on vet45/dev +\d\d:\d\d │$`).MatchString(l) {
		t.Errorf("Activity line %q does not end in its time", l)
	}

	d.press("L")
	d.wantLine("─ Activity ─", "L fold ─")
	d.wantLine("Set ONE on vet45/dev")
	d.press("L")
	d.wantNoLine("Set ONE on vet45/dev")
}

func TestActivityMarksEachEventByWhatItIs(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("s")
	d.wantLine("⇅ synced with bob-mbp: pulled 2, pushed 0")

	f.world.Projects[0].Configs[0].Conflicts = 1
	d.press("s")
	d.wantLine("⚠ 1 Conflict in vet45/dev")

	d.press("A", "c", "j", "j", "j", "enter", "e", "2", "enter")
	d.wantLine(`✗ config "old" is archived`)
}

func TestAConflictShowsAsBadgeBannerAndKeyFlag(t *testing.T) {
	d := start(t, withConflict(newFake()))
	d.wantHeader("[c] dev ● active  ⚠1")
	d.wantLine("⚠ 1 Conflict on STRIPE_KEY", "enter on the key")
	d.wantLine("⚠", "STRIPE_KEY", "••••••••")
	d.wantNoLine("⚠", "API_URL")
}

func TestKeyPanelListsTheConflictingValuesAndResolvesByPicking(t *testing.T) {
	f := withConflict(newFake())
	d := start(t, f)
	d.press("j", "enter")
	// The list stays on the left, its row still marked.
	d.wantLine("▌", "⚠", "STRIPE_KEY", "│", "STRIPE_KEY")
	d.wantLine("KEEP ONE", "Conflict on dev")
	d.wantLine("▌", "••••••••", "bob-mbp", "5m ago", "(in use)")
	d.wantLine("••••••••", "alice-mini", "6m ago")
	d.wantLine("enter a new value…")
	d.wantLine("─ History ─")
	d.wantLine("a1a1a1a", "set")
	if l := d.below("a1a1a1a"); !strings.Contains(l, "alice-mini (alice)") {
		t.Errorf("line under a1a1a1a = %q, want who wrote it", l)
	}
	d.wantNoLine("sk_test_777")

	d.press("v")
	d.wantLine("sk_test_777", "alice-mini")

	d.press("j", "enter")
	d.wantWrites(f, "resolve dev STRIPE_KEY=sk_test_777")
	d.wantLine("Resolved STRIPE_KEY on vet45/dev")
	// The panel stays on the key, now out of Conflict.
	d.wantLine("│", "in dev")
	d.wantNoLine("KEEP ONE")
}

func TestKeyPanelTakesANewValueForTheConflict(t *testing.T) {
	f := withConflict(newFake())
	d := start(t, f)
	d.press("j", "enter", "j", "j", "enter")
	d.wantLine("New value for STRIPE_KEY")
	d.press("esc")
	d.wantLine("KEEP ONE")
	d.press("enter", "sk_new", "enter")
	d.wantWrites(f, "resolve dev STRIPE_KEY=sk_new")
}

func TestEscGoesBackToTheScreenBefore(t *testing.T) {
	f := withLog(withConflict(newFake()))
	d := start(t, f)
	d.press("j", "enter", "e")
	d.wantLine("Edit STRIPE_KEY")
	d.press("esc")
	d.wantLine("KEEP ONE")

	d.press("h", "enter")
	d.wantLine("Change c3c3c3c")
	d.press("esc")
	d.wantLine("History · STRIPE_KEY")
	d.press("esc")
	d.wantLine("KEEP ONE")
	d.press("esc")
	d.wantNoLine("esc back")
	d.wantWrites(f)

	// enter on a key in no Conflict opens it with no KEEP ONE.
	d.press("k", "enter")
	d.wantLine("│", "API_URL")
	d.wantNoLine("KEEP ONE")
}

func TestEditFromTheKeyPanelGoesBackToItReadAgain(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("enter", "e", "backspace", "backspace", "backspace", "org", "enter")
	d.wantWrites(f, "dev API_URL=https://dev.example.org")
	d.press("v")
	d.wantLine("│", "https://dev.example.org")
}

func TestBannersSayWhatNeedsSomeoneInTheConfig(t *testing.T) {
	f := newFake()
	stg := &f.world.Projects[0].Configs[2]
	stg.Rejected, stg.RotationPending = 2, true
	f.secrets["stg"] = []tui.Secret{
		{Key: "API_URL", Value: "https://stg.example.com", Rotate: true},
		{Key: "DB_URL", Value: "postgres://stg", Rotate: true},
	}
	f.stgNotes = tui.Secrets{
		Rejected: []tui.Rejected{{Machine: "bob-old", Count: 2, In: tui.ConfigRef{Project: "p1", Config: "stg"}}},
		Missing:  []string{"STRIPE_KEY"},
		Frozen:   3,
	}
	f.world.Projects[0].Warnings = []string{"only one Admin machine, alice-mbp"}
	d := start(t, f)
	d.press("c")
	d.wantLine("stg", "⟳", "✖2")
	d.press("j", "j", "enter")
	d.wantHeader("[c] stg", "⟳", "✖2", "[r] run on dev")
	d.wantLine("✖ 2 Changes rejected from revoked machine bob-old", "R review")
	d.wantLine("⟳ key rotation pending", "2 keys to rotate")
	d.wantLine("requires (kith.yaml) missing: STRIPE_KEY")
	d.wantLine("3 Changes written by a newer kith", "kith self-update")
	d.wantLine("only one Admin machine, alice-mbp")
	d.wantLine("⟳", "API_URL", "••••••••")

	// The project warning shows on every Config of the Project.
	d.press("c", "k", "k", "enter")
	d.wantHeader("[c] dev ● active")
	d.wantLine("only one Admin machine, alice-mbp")
	d.wantNoLine("rejected from revoked")
}

// withLog gives dev a log of three Changes, the oldest rejected, and
// STRIPE_KEY a history of two.
func withLog(f *fake) *fake {
	now := time.Now()
	dev := tui.ConfigRef{Project: "p1", Config: "dev"}
	f.logs["dev"] = []tui.Change{
		{Hash: "c3", Short: "c3c3c3c", In: dev, Time: now.Add(-time.Minute), Machine: "alice-mbp (alice)", Text: "set STRIPE_KEY", Status: "valid",
			Keys: []tui.KeyOp{{Op: "set", Key: "STRIPE_KEY"}}},
		{Hash: "p9", Short: "p9p9p9p", Project: true, Time: now.Add(-2 * time.Minute), Machine: "alice-mbp (alice)", Text: "project: grant dev to bob-mbp", Status: "valid"},
		{Hash: "c2", Short: "c2c2c2c", In: dev, Time: now.Add(-time.Hour), Machine: "alice-mbp (alice)", Text: "set API_URL, STRIPE_KEY", Status: "valid",
			Keys: []tui.KeyOp{{Op: "set", Key: "API_URL"}, {Op: "set", Key: "STRIPE_KEY"}}},
		{Hash: "c1", Short: "c1c1c1c", In: dev, Time: now.Add(-2 * time.Hour), Machine: "bob-old (bob)", Text: "set API_URL", Status: "rejected",
			Keys: []tui.KeyOp{{Op: "set", Key: "API_URL"}}},
	}
	f.history["dev/STRIPE_KEY"] = []tui.Change{
		{Hash: "c3", Short: "c3c3c3c", In: dev, Time: now.Add(-time.Minute), Machine: "alice-mbp (alice)", Op: "set", Value: "sk_test_123", Writes: true, Status: "valid",
			Keys: []tui.KeyOp{{Op: "set", Key: "STRIPE_KEY"}}},
		{Hash: "c2", Short: "c2c2c2c", In: dev, Time: now.Add(-time.Hour), Machine: "alice-mbp (alice)", Op: "set", Value: "sk_live_old", Writes: true, Status: "valid",
			Keys: []tui.KeyOp{{Op: "set", Key: "API_URL"}, {Op: "set", Key: "STRIPE_KEY"}}},
	}
	return f
}

func TestHistoryOfAKeyShowsItsChangesNewestFirst(t *testing.T) {
	d := start(t, withLog(newFake()))
	d.press("j", "h")
	d.wantLine("History · STRIPE_KEY", "vet45 / dev")
	// What a Change did first, then, below, when and who.
	d.wantLine("▌", "c3c3c3c", "set", "••••••••")
	if l := d.below("c3c3c3c"); !strings.Contains(l, "1m ago · alice-mbp (alice)") || strings.Contains(l, "set") {
		t.Errorf("line under c3c3c3c = %q, want only when and who", l)
	}
	d.wantLine("c2c2c2c", "set", "••••••••")
	d.press("v")
	d.wantLine("c2c2c2c", "sk_live_old")

	d.press("j", "enter")
	d.wantLine("Change c2c2c2c")
	d.wantLine("set", "API_URL")
	d.wantLine("set", "STRIPE_KEY")
	d.press("esc")
	d.wantLine("History · STRIPE_KEY")
	d.press("esc")
	d.wantNoLine("History · STRIPE_KEY")
	d.wantNoLine("esc back")
}

func TestHistoryWrapsALongValueInsteadOfCuttingIt(t *testing.T) {
	f := withLog(newFake())
	long := strings.Repeat("0123456789", 8)
	f.history["dev/STRIPE_KEY"][1].Value = long
	f.history["dev/STRIPE_KEY"][1].Notes = []string{"conflict", "rolled back to a1a1a1a"}
	d := start(t, f)
	d.send(tea.WindowSizeMsg{Width: 80, Height: 30})
	d.press("j", "h", "v")
	panel := d.panel()
	if got := strings.Join(panel, ""); !strings.Contains(strings.ReplaceAll(got, " ", ""), long) {
		t.Errorf("the history does not show the whole value %q:\n%s", long, d.screen())
	}
	for _, l := range panel {
		if strings.HasSuffix(l, "…") {
			t.Errorf("history row %q is cut, not wrapped", l)
		}
		if strings.HasSuffix(l, "·") {
			t.Errorf("history row %q breaks after a separator", l)
		}
	}
}

func TestPanelTitlesAndSectionsStandApartFromTheText(t *testing.T) {
	d := start(t, withLog(withConflict(newFake())))
	d.press("j", "enter")
	// Sections of the key panel are titled rules, as Activity is.
	d.wantLine("│", "─ KEEP ONE ─", "Conflict on dev")
	d.wantLine("│", "─ History ─")
	d.wantNoLine("HISTORY")

	// The title of a panel is in the accent, not bold alone like the row
	// of the cursor.
	d.press("h")
	d.wantStyled("History · STRIPE_KEY · vet45 / dev", "32")
}

func TestRollbackFromHistoryConfirmsWithADiffAndAFlagWarning(t *testing.T) {
	f := withLog(newFake())
	d := start(t, f)
	d.press("j", "h", "j", "r")
	if want := []string{"rollback dev c2 STRIPE_KEY"}; !slices.Equal(f.planned, want) {
		t.Fatalf("planned %q, want %q", f.planned, want)
	}
	d.wantLine(`Roll back STRIPE_KEY in config "dev" to c2`)
	d.wantLine("STRIPE_KEY", "••••••••", "→", "••••••••")
	d.wantLine("⟳ STRIPE_KEY", "flagged for rotation")
	d.press("v")
	d.wantLine("STRIPE_KEY", "sk_test_123", "→", "sk_live_old")

	d.press("esc")
	d.wantLine("History · STRIPE_KEY")
	d.wantWrites(f)

	d.press("r", "y")
	d.wantWrites(f, "plan rolled back STRIPE_KEY")
	d.wantLine("rolled back STRIPE_KEY")
	d.wantLine("History · STRIPE_KEY")
}

func TestConfigLogOnHRollsBackEveryKeyAndReappliesRejectedChanges(t *testing.T) {
	f := withLog(newFake())
	d := start(t, f)
	d.press("H")
	d.wantLine("Log · vet45 / dev")
	d.wantLine("c2c2c2c", "set API_URL, STRIPE_KEY")
	d.wantLine("p9p9p9p", "project: grant dev to bob-mbp")
	d.wantLine("c1c1c1c", "set API_URL")
	if l := d.below("c1c1c1c"); !strings.Contains(l, "bob-old (bob)") || !strings.Contains(l, "rejected") {
		t.Errorf("line under c1c1c1c = %q, want who wrote it and that it was rejected", l)
	}

	d.press("j", "r")
	d.wantLine("a change of the Project log")
	d.press("j", "r", "y")
	d.press("j", "R", "y")
	want := []string{"rollback dev c2", "reapply dev c1"}
	if !slices.Equal(f.planned, want) {
		t.Fatalf("planned %q, want %q", f.planned, want)
	}
	d.wantLine("reapplied c1")
}

func TestRInTheSecretsOpensTheLogOnTheRejectedChange(t *testing.T) {
	f := withLog(newFake())
	d := start(t, f)
	// dev has no Rejected in its Secrets: R does nothing.
	d.press("R")
	d.wantNoLine("esc back")

	f.devRejected = []tui.Rejected{{Machine: "bob-old", Count: 1, In: tui.ConfigRef{Project: "p1", Config: "dev"}}}
	d.press("s", "R")
	d.wantLine("Log · vet45 / dev")
	d.wantLine("▌", "c1c1c1c")
	if l := d.below("c1c1c1c"); !strings.Contains(l, "rejected") {
		t.Errorf("line under c1c1c1c = %q, want rejected", l)
	}
}

func TestChangesFromOtherMachinesGoToActivity(t *testing.T) {
	f := newFake()
	dev, stg := &f.world.Projects[0].Configs[0], &f.world.Projects[0].Configs[2]
	dev.Received, stg.Received = map[string]int{"alpha": 3}, map[string]int{}
	d := start(t, f)
	d.press("L")
	d.wantNoLine("from alpha")

	// What the Agent brought in since the last read, by Machine.
	dev.Received = map[string]int{"alpha": 4, "bravo": 2}
	stg.Received = map[string]int{"alpha": 1}
	// A Config read for the first time, as when just granted, brings its
	// whole log: not news.
	f.world.Projects[0].Configs[1].Received = map[string]int{"alpha": 5}
	d.press("s")
	d.wantLine("⇅ 1 Change from alpha in vet45/dev")
	d.wantLine("⇅ 2 Changes from bravo in vet45/dev")
	d.wantLine("⇅ 1 Change from alpha in vet45/stg")
	d.wantNoLine("5 Changes from alpha")

	// Only what is new: the same state read again says nothing more.
	d.press("s")
	if n := strings.Count(d.screen(), "from alpha in vet45/dev"); n != 1 {
		t.Errorf("Activity says the Change from alpha %d times, want once:\n%s", n, d.screen())
	}
}

func TestNewTroubleFromASyncGoesToActivity(t *testing.T) {
	f := newFake()
	d := start(t, f)
	dev, stg := &f.world.Projects[0].Configs[0], &f.world.Projects[0].Configs[2]
	dev.Conflicts, stg.Rejected, stg.RotationPending = 2, 1, true
	d.press("s", "L")
	d.wantLine("⚠ 2 Conflicts in vet45/dev")
	d.wantLine("✖ 1 Change rejected from a revoked machine in vet45/stg")
	d.wantLine("⟳ key rotation pending in vet45/stg")

	// Only what is new: the same state read again says nothing more.
	d.press("s")
	if n := strings.Count(d.screen(), "Conflicts in vet45/dev"); n != 1 {
		t.Errorf("Activity says the Conflicts %d times, want once:\n%s", n, d.screen())
	}
}
