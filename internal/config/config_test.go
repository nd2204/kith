package config_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"strings"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/config"
	"github.com/nd2204/kith/internal/hlc"
	"github.com/nd2204/kith/internal/project"
)

var noon = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// box is one simulated Machine.
type box struct {
	key      ed25519.PrivateKey
	identity *age.X25519Identity
}

func newBox(t *testing.T) box {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	return box{key: key, identity: id}
}

func (b box) public() ed25519.PublicKey { return b.key.Public().(ed25519.PublicKey) }

// world is a Project founded by alice's machine a, with machine b of
// member alice too, and Environment dev granted to the machines in grants.
type world struct {
	a, b box
	proj *project.State
	dev  project.Config
	// log is the Project log behind proj.
	log []change.Change
}

func newWorld(t *testing.T, grant func(w *world) []ed25519.PublicKey) *world {
	t.Helper()
	w := &world{a: newBox(t), b: newBox(t)}
	genesis, err := project.Create(project.Founding{
		Slug: "vet45", Member: "alice", MachineName: "a", Recipient: w.a.identity.Recipient().String(), Now: noon,
	}, w.a.key)
	if err != nil {
		t.Fatal(err)
	}
	st, err := project.Replay([]change.Change{genesis})
	if err != nil {
		t.Fatal(err)
	}
	dev := project.NewConfigID()
	ops := []project.Op{
		project.AddMember{ID: project.MemberID{0xb0}, Name: "bob"},
		project.AddMachine{Key: w.b.public(), Recipient: w.b.identity.Recipient().String(), Name: "b", Member: project.MemberID{0xb0}},
		project.CreateEnvironment{Config: dev, Slug: "dev"},
	}
	for _, m := range grant(w) {
		ops = append(ops, project.AddGrant{Config: dev, Machine: m})
	}
	c, err := project.Build(project.Draft{
		Project: st.ID, Format: change.MaxFormat, Parents: st.Heads,
		Clock: hlc.Next(noon.Add(time.Minute)), Ops: ops,
	}, w.a.key)
	if err != nil {
		t.Fatal(err)
	}
	w.log = []change.Change{genesis, c}
	if w.proj, err = project.Replay(w.log); err != nil {
		t.Fatal(err)
	}
	w.dev, _ = w.proj.ConfigByName("dev")
	return w
}

// grant has a sign a Change of the Project log granting dev to key.
func (w *world) grant(t *testing.T, key ed25519.PublicKey) {
	t.Helper()
	d := w.proj.NextDraft([]project.Op{project.AddGrant{Config: w.dev.ID, Machine: key}}, noon.Add(90*time.Second))
	c, err := project.Build(d, w.a.key)
	if err != nil {
		t.Fatal(err)
	}
	w.log = append(w.log, c)
	if w.proj, err = project.Replay(w.log); err != nil {
		t.Fatal(err)
	}
	w.dev, _ = w.proj.ConfigByName("dev")
}

func keysOf(ms []project.Machine) []string {
	var out []string
	for _, m := range ms {
		out = append(out, m.Name)
	}
	return out
}

func grantA(w *world) []ed25519.PublicKey { return []ed25519.PublicKey{w.a.public()} }

func (w *world) create(t *testing.T) change.Change {
	t.Helper()
	c, err := config.Create(w.proj, w.dev, noon.Add(2*time.Minute), w.a.key)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func (w *world) replay(t *testing.T, as box, cs ...change.Change) *config.State {
	t.Helper()
	st, err := config.Replay(w.proj, w.dev, cs, as.identity)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func write(t *testing.T, st *config.State, as box, at time.Duration, ops ...config.Op) change.Change {
	t.Helper()
	c, err := st.Write(ops, noon.Add(at), as.key)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestGrantedMachineReadsWhatItWrote(t *testing.T) {
	w := newWorld(t, grantA)
	genesis := w.create(t)
	st := w.replay(t, w.a, genesis)
	set := write(t, st, w.a, 3*time.Minute, config.Set{Key: "A", Value: "1"})

	st = w.replay(t, w.a, genesis, set)
	if v, ok := st.Get("A"); !ok || v != "1" {
		t.Errorf("Get(A) = %q, %v; want 1", v, ok)
	}
	unset := write(t, st, w.a, 4*time.Minute, config.Unset{Key: "A"})
	st = w.replay(t, w.a, genesis, set, unset)
	if _, ok := st.Get("A"); ok {
		t.Errorf("A still set after unset")
	}
}

func statusOf(t *testing.T, st *config.State, c change.Change) config.Status {
	t.Helper()
	for _, e := range st.Log {
		if e.Change.Hash() == c.Hash() {
			return e.Status
		}
	}
	t.Fatalf("change %s not in log", c.Hash())
	return 0
}

// splice is c's body under another header: what an attacker with the
// ciphertext and a Machine key could build, re-signed so the frame checks.
func splice(t *testing.T, c change.Change, h change.Header, key ed25519.PrivateKey) change.Change {
	t.Helper()
	out, err := change.New(h, c.Body(), key)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestCiphertextMovedUnderAnotherHeaderIsRejected(t *testing.T) {
	w := newWorld(t, grantA)
	genesis := w.create(t)
	st := w.replay(t, w.a, genesis)
	first := write(t, st, w.a, 3*time.Minute, config.Set{Key: "A", Value: "1"})
	st = w.replay(t, w.a, genesis, first)
	second := write(t, st, w.a, 4*time.Minute, config.Set{Key: "A", Value: "2"})

	// Replay the second Change's ciphertext as if it had been written
	// directly on top of the genesis.
	h := second.Header()
	h.Parents = []change.Hash{genesis.Hash()}
	moved := splice(t, second, h, w.a.key)

	st = w.replay(t, w.a, genesis, first, moved)
	if s := statusOf(t, st, moved); s != config.Rejected {
		t.Errorf("moved change: status %v, want rejected", s)
	}
	if v, _ := st.Get("A"); v != "1" {
		t.Errorf("A = %q, want 1: the moved change must contribute nothing", v)
	}
}

func TestOnlyGrantedMachinesHoldTheDataKey(t *testing.T) {
	grantB := func(w *world) []ed25519.PublicKey { return []ed25519.PublicKey{w.b.public()} }
	w := newWorld(t, grantB)
	genesis := w.create(t) // a creates dev, but grants only b

	if st := w.replay(t, w.a, genesis); st.CanRead() {
		t.Errorf("creator without a Grant can read the Config")
	} else if _, err := st.Write([]config.Op{config.Set{Key: "A", Value: "1"}}, noon, w.a.key); err != config.ErrNoKey {
		t.Errorf("creator without a Grant writes: err = %v, want ErrNoKey", err)
	}
	st := w.replay(t, w.b, genesis)
	set := write(t, st, w.b, 3*time.Minute, config.Set{Key: "A", Value: "1"})
	if v, _ := w.replay(t, w.b, genesis, set).Get("A"); v != "1" {
		t.Errorf("granted machine reads A = %q, want 1", v)
	}
	if st := w.replay(t, w.a, genesis, set); statusOf(t, st, set) != config.Unverified || len(st.Keys()) != 0 {
		t.Errorf("machine without the key sees %v and keys %v, want unverified and none", statusOf(t, st, set), st.Keys())
	}
}

func TestKeyNamesAndValuesAreNotInTheClear(t *testing.T) {
	w := newWorld(t, grantA)
	genesis := w.create(t)
	st := w.replay(t, w.a, genesis)
	c := write(t, st, w.a, 3*time.Minute, config.Set{Key: "STRIPE_SECRET_KEY", Value: "sk_live_abcdef"})
	for _, s := range []string{"STRIPE_SECRET_KEY", "sk_live_abcdef"} {
		if bytes.Contains(c.Bytes(), []byte(s)) {
			t.Errorf("change bytes contain %q", s)
		}
	}
}

func TestWriteRejectsBadKeysAndValues(t *testing.T) {
	w := newWorld(t, grantA)
	st := w.replay(t, w.a, w.create(t))
	cases := map[string]config.Op{
		"NUL in value":      config.Set{Key: "A", Value: "a\x00b"},
		"invalid UTF-8":     config.Set{Key: "A", Value: "\xff\xfe"},
		"value over 64 KiB": config.Set{Key: "A", Value: strings.Repeat("x", 64<<10+1)},
		"key with dash":     config.Set{Key: "MY-KEY", Value: "1"},
		"key with digit":    config.Unset{Key: "1A"},
	}
	for name, op := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := st.Write([]config.Op{op}, noon, w.a.key); err == nil {
				t.Errorf("Write accepted %s", name)
			}
		})
	}
	if _, err := st.Write([]config.Op{config.Set{Key: "A", Value: strings.Repeat("x", 64<<10)}}, noon, w.a.key); err != nil {
		t.Errorf("Write rejected a value of exactly 64 KiB: %v", err)
	}
}

func TestChangeFromMachineWithoutGrantIsRejected(t *testing.T) {
	w := newWorld(t, grantA)
	genesis := w.create(t)
	st := w.replay(t, w.a, genesis)
	// b has somehow learned dev's data key, but has no Grant on dev.
	forged := write(t, st, w.b, 3*time.Minute, config.Set{Key: "A", Value: "evil"})
	st = w.replay(t, w.a, genesis, forged)
	if s := statusOf(t, st, forged); s != config.Rejected {
		t.Errorf("status = %v, want rejected", s)
	}
	if _, ok := st.Get("A"); ok {
		t.Errorf("A set by a machine without a Grant")
	}
}

func TestOnlyTheCreatorWritesTheFirstChange(t *testing.T) {
	both := func(w *world) []ed25519.PublicKey { return []ed25519.PublicKey{w.a.public(), w.b.public()} }
	w := newWorld(t, both)
	genesis := w.create(t)
	if _, err := config.Create(w.proj, w.dev, noon, w.b.key); err == nil {
		t.Errorf("Create by a machine that did not create the Config succeeded")
	}
	second := w.create(t)
	st := w.replay(t, w.a, genesis, second)
	valid := 0
	for _, e := range st.Log {
		if e.Status == config.Valid {
			valid++
		}
	}
	if valid != 1 {
		t.Errorf("%d valid first changes, want 1", valid)
	}
}

func TestHolderWrapsTheDataKeyForANewGrant(t *testing.T) {
	w := newWorld(t, grantA)
	genesis := w.create(t)
	set := write(t, w.replay(t, w.a, genesis), w.a, 3*time.Minute, config.Set{Key: "A", Value: "1"})
	w.grant(t, w.b.public())

	st := w.replay(t, w.a, genesis, set)
	missing := st.Missing(w.proj, w.dev)
	if got := keysOf(missing); len(got) != 1 || got[0] != "b" {
		t.Fatalf("Missing = %v, want [b]", got)
	}
	if st := w.replay(t, w.b, genesis, set); st.CanRead() {
		t.Fatalf("b reads dev before its key is wrapped")
	}
	wrap, err := st.Wrap(missing, noon.Add(4*time.Minute), w.a.key)
	if err != nil {
		t.Fatal(err)
	}

	bst := w.replay(t, w.b, genesis, set, wrap)
	if statusOf(t, bst, wrap) != config.Valid {
		t.Fatalf("wrap change: %v", statusOf(t, bst, wrap))
	}
	if v, ok := bst.Get("A"); !ok || v != "1" {
		t.Errorf("b reads A = %q, %v; want 1", v, ok)
	}
	if got := w.replay(t, w.a, genesis, set, wrap).Missing(w.proj, w.dev); len(got) != 0 {
		t.Errorf("Missing after the wrap = %v, want none", keysOf(got))
	}
}
