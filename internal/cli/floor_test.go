package cli_test

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/machine"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/replicate"
	"github.com/nd2204/kith/internal/store"
)

// fromTheFuture does on b's store what a newer kith on b's Machine would:
// raise the Format floor of b's only Project to MaxFormat+1, then write a
// Change at that format into Config cfg.
func fromTheFuture(t *testing.T, b *box, cfg string) {
	t.Helper()
	_, keys, err := machine.Load(b.dataDir, b.keyring)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(b.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := s.Projects()
	if err != nil || len(ids) != 1 {
		t.Fatalf("projects = %v, %v", ids, err)
	}
	plog := s.Log(ids[0], change.ConfigID{})
	cs, err := plog.All()
	if err != nil {
		t.Fatal(err)
	}
	st, err := project.Replay(cs)
	if err != nil {
		t.Fatal(err)
	}
	raise, err := project.Build(st.NextDraft([]project.Op{project.RaiseFormatFloor{Floor: change.MaxFormat + 1}}, time.Now().Add(time.Second)), keys.Signing)
	if err != nil {
		t.Fatal(err)
	}
	if err := plog.Put(raise); err != nil {
		t.Fatal(err)
	}
	c, ok := st.ConfigByName(cfg)
	if !ok {
		t.Fatalf("no config %q", cfg)
	}
	clog := s.Log(st.ID, c.ID)
	heads, err := clog.Heads()
	if err != nil {
		t.Fatal(err)
	}
	future, err := change.New(change.Header{
		Format: change.MaxFormat + 1, Project: st.ID, Config: c.ID, Epoch: 1, Parents: heads,
	}, []byte("sealed by a newer kith"), keys.Signing)
	if err != nil {
		t.Fatal(err)
	}
	if err := clog.Put(future); err != nil {
		t.Fatal(err)
	}
}

func TestAnOldKithReadsAndRunsAFrozenConfigButRefusesToWrite(t *testing.T) {
	b := withDev(t)
	fromTheFuture(t, b, "dev")

	code, stdout, stderr := b.run(t, append([]string{"run", "-c", "dev", "--"}, helperArgs("env")...)...)
	if code != 0 {
		t.Fatalf("run: exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "A=1") {
		t.Errorf("run: child env lacks A=1:\n%s", stdout)
	}
	if !strings.Contains(stderr, "newer kith") || !strings.Contains(stderr, "kith self-update") {
		t.Errorf("run: stderr = %q, want a warning that dev is frozen, naming kith self-update", stderr)
	}
	if got := b.get(t, "dev", "A"); got != "1" {
		t.Errorf("secrets get A = %q, want 1", got)
	}

	for name, args := range map[string][]string{
		"secrets set":         {"secrets", "set", "-c", "dev", "A", "2"},
		"environments create": {"environments", "create", "staging"},
	} {
		code, _, stderr := b.run(t, args...)
		if code == 0 || !strings.Contains(stderr, "kith self-update") {
			t.Errorf("%s: exit %d, stderr %q; want a refusal naming kith self-update", name, code, stderr)
		}
	}
}

// heard writes into b's address book that the Machine of other said hello
// as kith version, reading up to format.
func heard(t *testing.T, b, other *box, version string, format int) {
	t.Helper()
	m, _, err := machine.Load(other.dataDir, other.keyring)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(b.stateDir, "addresses.json")
	book := map[string]any{}
	if data, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(data, &book); err != nil {
			t.Fatal(err)
		}
	}
	book[hex.EncodeToString(m.SigningKey)] = map[string]any{
		"seen":  time.Now().UTC(),
		"hello": map[string]any{"version": version, "protocol": []int{0, 0}, "format": format},
	}
	data, err := json.Marshal(book)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// told writes into b's address book that another Machine said the Machine
// of other is at addr, never reached there.
func told(t *testing.T, b, other *box, addr string) {
	t.Helper()
	m, _, err := machine.Load(other.dataDir, other.keyring)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := replicate.OpenBook(filepath.Join(b.stateDir, "addresses.json")).Hear(m.SigningKey, addr); err != nil {
		t.Fatal(err)
	}
}

func TestProjectsUpgradeListsWhoIsReadyAndAsksFirst(t *testing.T) {
	a := founded(t)
	// alpha plays a kith that writes one format more than the floor.
	a.formats = change.MaxFormat + 1
	bravo, charlie, delta := newBox(t, "bravo"), newBox(t, "charlie"), newBox(t, "delta")
	admit(t, a, bravo, "bob", false)
	admit(t, a, charlie, "carol", false)
	admit(t, a, delta, "dave", false)
	heard(t, a, bravo, "v1.1.0", change.MaxFormat+1)
	heard(t, a, charlie, "v1.0.0", change.MaxFormat)
	// An address heard of is not a Machine seen: it said no hello.
	told(t, a, delta, "100.64.0.4:5484")

	code, stdout, stderr := a.runIn(t, "n\n", "projects", "upgrade")
	if code == 0 {
		t.Errorf("upgrade answered no: exit 0, want non-zero")
	}
	out := stdout + stderr
	for _, want := range []string{"ready", "alices-macbook", "bravo", "not ready", "charlie", "v1.0.0", "never seen", "delta"} {
		if !strings.Contains(out, want) {
			t.Errorf("upgrade output lacks %q:\n%s", want, out)
		}
	}
	ready, notReady, never := strings.Index(out, "ready ("), strings.Index(out, "not ready ("), strings.Index(out, "never seen (")
	if !(ready >= 0 && ready < strings.Index(out, "bravo") && strings.Index(out, "bravo") < notReady &&
		notReady < strings.Index(out, "charlie") && strings.Index(out, "charlie") < never && never < strings.Index(out, "delta")) {
		t.Errorf("machines are not grouped ready / not ready / never seen:\n%s", out)
	}
	if floor := floorOf(t, a); floor != change.MaxFormat {
		t.Fatalf("floor after answering no = %d, want %d", floor, change.MaxFormat)
	}

	a.mustRun(t, "", "projects", "upgrade", "--yes")
	if floor := floorOf(t, a); floor != change.MaxFormat+1 {
		t.Errorf("floor after upgrade --yes = %d, want %d", floor, change.MaxFormat+1)
	}
	if log := a.mustRun(t, "", "projects", "log"); !strings.Contains(log, fmt.Sprintf("raise format floor to %d", change.MaxFormat+1)) {
		t.Errorf("projects log lacks the raise:\n%s", log)
	}
	if log := a.mustRun(t, "", "projects", "log", "--json"); !strings.Contains(log, `"op": "raise_format_floor"`) {
		t.Errorf("projects log --json lacks the raise:\n%s", log)
	}
	code, _, stderr = a.run(t, "projects", "upgrade", "--yes")
	if code == 0 || !strings.Contains(stderr, "already") {
		t.Errorf("upgrade at the highest format: exit %d, stderr %q; want a refusal", code, stderr)
	}
}

func TestOnlyAnAdminUpgrades(t *testing.T) {
	a, b := founded(t), newBox(t, "bravo")
	admit(t, a, b, "bob", false)
	b.formats = change.MaxFormat + 1
	code, _, stderr := b.run(t, "projects", "upgrade", "--yes")
	if code == 0 || !strings.Contains(stderr, "Admin") {
		t.Errorf("upgrade by a non-Admin: exit %d, stderr %q; want a refusal", code, stderr)
	}
}

func floorOf(t *testing.T, b *box) uint16 {
	t.Helper()
	s, err := store.Open(b.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := s.Projects()
	if err != nil || len(ids) != 1 {
		t.Fatalf("projects = %v, %v", ids, err)
	}
	cs, err := s.Log(ids[0], change.ConfigID{}).All()
	if err != nil {
		t.Fatal(err)
	}
	st, err := project.Replay(cs)
	if err != nil {
		t.Fatal(err)
	}
	return st.FormatFloor
}

func TestConfirmationWithoutTerminalAsksForYes(t *testing.T) {
	a := founded(t)
	a.formats = change.MaxFormat + 1

	code, _, stderr := a.runWith(t, noTerminal(t), "projects", "upgrade")
	if code == 0 {
		t.Fatalf("upgrade without a terminal or --yes: exit 0, want an error")
	}
	for _, want := range []string{"Raise the format floor", "--yes"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q: %q", want, stderr)
		}
	}
	if floor := floorOf(t, a); floor != change.MaxFormat {
		t.Errorf("floor = %d, want %d unchanged", floor, change.MaxFormat)
	}
}
