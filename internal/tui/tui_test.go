package tui_test

import (
	"context"
	"fmt"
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
}

// Load returns a copy of the world, as a real Backend reads it afresh.
func (f *fake) Load() (tui.World, error) {
	w := f.world
	w.Projects = slices.Clone(w.Projects)
	for i := range w.Projects {
		w.Projects[i].Configs = slices.Clone(w.Projects[i].Configs)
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
// dev_alice, stg and an archived old; and shared, with no Grant on prd.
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
						{Name: "alice-mbp", Fingerprint: "ab12cd34ef56", Self: true, Grants: []string{"dev", "dev_alice", "stg"}},
						{Name: "bob-mbp", Fingerprint: "9f8e7d6c5b4a", Grants: []string{"dev"}},
					},
				},
				{
					ID: "p2", Slug: "shared",
					Configs: []tui.Config{{ID: "prd", Name: "prd"}},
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
}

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
	switch msg := cmd().(type) {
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

func TestOpensOnTheActiveConfigWithValuesMasked(t *testing.T) {
	d := start(t, newFake())
	d.wantLine("[1] Projects")
	d.wantLine("vet45", "apps/erp/kith.yaml")
	d.wantLine("[0] Secrets", "vet45 / dev")
	d.wantLine("dev", "●")
	d.wantLine("↳ dev_alice")
	d.wantLine("API_URL", "••••••••")
	d.wantNoLine("https://dev.example.com")
	d.wantLine("synced 3m ago")
}

func TestBrowsesConfigsAndProjectsWithKeys(t *testing.T) {
	d := start(t, newFake())
	d.press("2", "j")
	d.wantLine("[0] Secrets", "vet45 / dev_alice")
	d.wantLine("API_URL", "override")
	d.wantLine("STRIPE_KEY", "↳ dev")
	d.wantLine("never synced")

	d.press("j")
	d.wantLine("[0] Secrets", "vet45 / stg")

	d.press("1", "j")
	d.wantLine("[0] Secrets", "shared / prd")
	d.wantLine("no Grant")
}

func TestRevealsOneValueOrAllWithReferencesAsWritten(t *testing.T) {
	d := start(t, newFake())
	d.press("2", "j", "0", "v")
	d.wantLine("API_URL", "http://localhost:8080")
	d.wantNoLine("${shared.prd.SENTRY_DSN}")

	d.press("v")
	d.wantNoLine("http://localhost:8080")

	d.press("V")
	d.wantLine("API_URL", "http://localhost:8080")
	d.wantLine("SENTRY_DSN", "${shared.prd.SENTRY_DSN}", "↳ dev")
	d.wantLine("STRIPE_KEY", "sk_test_123")

	d.press("V")
	d.wantNoLine("sk_test_123")
}

func TestEditWritesTheNewValueAndLogsItInActivity(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("0", "j", "e")
	d.wantLine("Edit STRIPE_KEY", "vet45 / dev")
	d.press("backspace", "backspace", "backspace", "q0 4", "enter")
	if want := []string{"dev STRIPE_KEY=sk_test_q0 4"}; !slices.Equal(f.writes, want) {
		t.Fatalf("writes = %q, want %q", f.writes, want)
	}
	d.wantLine("[0] Secrets", "vet45 / dev")
	d.wantLine("Set STRIPE_KEY on vet45/dev")

	d.press("e", "x", "esc")
	if len(f.writes) != 1 {
		t.Errorf("esc wrote %q", f.writes[1:])
	}
	d.wantLine("[0] Secrets", "vet45 / dev")
}

func TestWriteErrorsGoToActivity(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("A", "2", "j", "j", "j")
	d.wantLine("[0] Secrets", "vet45 / old")
	d.press("0", "e", "2", "enter")
	d.wantLine(`config "old" is archived`)
}

func TestAddAsksForTheKeyThenItsValue(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("0", "a")
	d.wantLine("New key in vet45 / dev")
	d.press("DB_URL", "enter")
	d.wantLine("Value for DB_URL")
	d.press("postgres://x", "enter")
	if want := []string{"dev DB_URL=postgres://x"}; !slices.Equal(f.writes, want) {
		t.Fatalf("writes = %q, want %q", f.writes, want)
	}
	d.wantLine("DB_URL", "••••••••")
	d.wantLine("Set DB_URL on vet45/dev")
}

func TestUnsetAsksFirst(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("0", "j", "d")
	d.wantLine("Unset STRIPE_KEY in vet45 / dev?")
	d.press("n")
	if len(f.writes) != 0 {
		t.Fatalf("n wrote %q", f.writes)
	}
	d.wantLine("STRIPE_KEY", "••••••••")

	d.press("d", "y")
	if want := []string{"dev -STRIPE_KEY"}; !slices.Equal(f.writes, want) {
		t.Fatalf("writes = %q, want %q", f.writes, want)
	}
	d.wantNoLine("STRIPE_KEY", "••••••••")
	d.wantLine("Unset STRIPE_KEY on vet45/dev")
}

func TestSpaceMakesTheSelectedConfigActive(t *testing.T) {
	d := start(t, newFake())
	d.press("2", "j", "j")
	d.wantLine("[0] Secrets", "vet45 / stg")
	d.wantNoLine("stg", "●")
	d.press("space")
	d.wantLine("stg", "●")
	d.wantNoLine("dev ", "●")
	d.wantLine("Active config of vet45 is now stg")
}

func TestSelectingAConfigLeavesTheActiveConfigAlone(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("2", "j", "j", "k")
	if !f.world.Projects[0].Configs[0].Active {
		t.Errorf("moving the cursor changed the Active config")
	}
	d.wantLine("dev ", "●")
}

func TestArchivedConfigsShowOnlyWhenAsked(t *testing.T) {
	d := start(t, newFake())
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

func TestQuits(t *testing.T) {
	d := start(t, newFake())
	d.press("q")
	if !d.quit {
		t.Errorf("q did not quit")
	}
}

func TestMainPanelFollowsTheFocusedPanel(t *testing.T) {
	d := start(t, newFake())
	d.press("3", "j")
	d.wantLine("[0] Command · deploy")
	d.wantLine("run", "fastlane deploy")
	d.wantLine("runs only in: stg")

	d.press("4", "j")
	d.wantLine("[0] Machine · bob-mbp")
	d.wantLine("[x] dev")

	d.press("2")
	d.wantLine("[0] Secrets", "vet45 / dev")
}

func TestFooterTellsOfANewerKith(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.wantNoLine("available")
	f.world.Update = "v0.4.0"
	d.press("s")
	d.wantLine("q quit", "kith v0.4.0 available")
}

func TestSelectionStaysOnTheSameConfigWhenOthersArrive(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("2", "j", "j")
	d.wantLine("[0] Secrets", "vet45 / stg")
	p := &f.world.Projects[0]
	p.Configs = append([]tui.Config{{ID: "alpha", Name: "alpha", Readable: true}}, p.Configs...)
	d.press("s")
	d.wantLine("alpha")
	d.wantLine("[0] Secrets", "vet45 / stg")
	d.wantLine("▸stg")
}

func TestAConflictShowsAsBadgeBannerAndKeyFlag(t *testing.T) {
	d := start(t, withConflict(newFake()))
	d.wantLine("dev", "●", "⚠1")
	d.wantLine("⚠ 1 Conflict", "enter on the key")
	d.wantLine("STRIPE_KEY", "⚠ conflict")
	d.wantNoLine("API_URL", "conflict")
}

func TestConflictScreenListsTheValuesAndResolvesByPicking(t *testing.T) {
	f := withConflict(newFake())
	d := start(t, f)
	d.press("0", "j", "enter")
	d.wantLine("Conflict", "STRIPE_KEY", "vet45/dev")
	d.wantLine("▸", "••••••••", "bob-mbp", "5m ago", "(in use)")
	d.wantLine("••••••••", "alice-mini", "6m ago")
	d.wantLine("enter a new value…")
	d.wantLine("History")
	d.wantLine("alice-mini (alice)", "set")
	d.wantNoLine("sk_test_777")

	d.press("v")
	d.wantLine("sk_test_777", "alice-mini")

	d.press("j", "enter")
	if want := []string{"resolve dev STRIPE_KEY=sk_test_777"}; !slices.Equal(f.writes, want) {
		t.Fatalf("writes = %q, want %q", f.writes, want)
	}
	d.wantLine("[0] Secrets", "vet45 / dev")
	d.wantLine("Resolved STRIPE_KEY on vet45/dev")
}

func TestConflictScreenTakesANewValue(t *testing.T) {
	f := withConflict(newFake())
	d := start(t, f)
	d.press("0", "j", "enter", "j", "j", "enter")
	d.wantLine("New value for STRIPE_KEY")
	d.press("sk_new", "enter")
	if want := []string{"resolve dev STRIPE_KEY=sk_new"}; !slices.Equal(f.writes, want) {
		t.Fatalf("writes = %q, want %q", f.writes, want)
	}
}

func TestConflictScreenGoesBackWithEsc(t *testing.T) {
	f := withConflict(newFake())
	d := start(t, f)
	d.press("0", "j", "enter", "esc")
	d.wantLine("[0] Secrets", "vet45 / dev")
	if len(f.writes) != 0 {
		t.Errorf("esc wrote %q", f.writes)
	}
	// enter on a key in no Conflict opens nothing.
	d.press("k", "enter")
	d.wantLine("[0] Secrets", "vet45 / dev")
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
	d.wantLine("stg", "⟳", "✖2")
	d.press("2", "j", "j")
	d.wantLine("✖ 2 Changes rejected from revoked machine bob-old", "R to review")
	d.wantLine("⟳ key rotation pending", "2 keys to rotate")
	d.wantLine("requires (kith.yaml) missing: STRIPE_KEY")
	d.wantLine("3 Changes written by a newer kith", "kith self-update")
	d.wantLine("only one Admin machine, alice-mbp")
	d.wantLine("API_URL", "⟳ rotate")

	// The project warning shows on every Config of the Project.
	d.press("k")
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
	d.press("0", "j", "h")
	d.wantLine("History · STRIPE_KEY", "vet45 / dev")
	d.wantLine("▸", "c3c3c3c", "alice-mbp (alice)", "set", "••••••••")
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
	d.wantLine("[0] Secrets", "vet45 / dev")
}

func TestRollbackFromHistoryConfirmsWithADiffAndAFlagWarning(t *testing.T) {
	f := withLog(newFake())
	d := start(t, f)
	d.press("0", "j", "h", "j", "r")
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
	if len(f.writes) != 0 {
		t.Fatalf("esc wrote %q", f.writes)
	}

	d.press("r", "y")
	if want := []string{"plan rolled back STRIPE_KEY"}; !slices.Equal(f.writes, want) {
		t.Fatalf("writes = %q, want %q", f.writes, want)
	}
	d.wantLine("rolled back STRIPE_KEY")
	d.wantLine("History · STRIPE_KEY")
}

func TestConfigLogRollsBackEveryKeyAndReappliesRejectedChanges(t *testing.T) {
	f := withLog(newFake())
	d := start(t, f)
	d.press("0", "L")
	d.wantLine("Log · vet45 / dev")
	d.wantLine("c2c2c2c", "set API_URL, STRIPE_KEY")
	d.wantLine("p9p9p9p", "project: grant dev to bob-mbp")
	d.wantLine("c1c1c1c", "bob-old (bob)", "rejected")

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
	d.press("0", "R")
	d.wantLine("[0] Secrets", "vet45 / dev")

	f.devRejected = []tui.Rejected{{Machine: "bob-old", Count: 1, In: tui.ConfigRef{Project: "p1", Config: "dev"}}}
	d.press("s", "R")
	d.wantLine("Log · vet45 / dev")
	d.wantLine("▸", "c1c1c1c", "rejected")
}

func TestNewTroubleFromASyncGoesToActivity(t *testing.T) {
	f := newFake()
	d := start(t, f)
	dev, stg := &f.world.Projects[0].Configs[0], &f.world.Projects[0].Configs[2]
	dev.Conflicts, stg.Rejected, stg.RotationPending = 2, 1, true
	d.press("s")
	d.wantLine("⚠ 2 Conflicts in vet45/dev")
	d.wantLine("✖ 1 Change rejected from a revoked machine in vet45/stg")
	d.wantLine("⟳ key rotation pending in vet45/stg")

	// Only what is new: the same state read again says nothing more.
	d.press("s")
	if n := strings.Count(d.screen(), "Conflicts in vet45/dev"); n != 1 {
		t.Errorf("Activity says the Conflicts %d times, want once:\n%s", n, d.screen())
	}
}
