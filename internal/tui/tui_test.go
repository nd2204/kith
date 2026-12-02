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
	return tui.Secrets{Keys: f.secrets[r.Config]}, nil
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
	}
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
