package config_test

import (
	"bytes"
	"crypto/ed25519"
	"math/rand/v2"
	"slices"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/config"
)

func grantBoth(w *world) []ed25519.PublicKey {
	return []ed25519.PublicKey{w.a.public(), w.b.public()}
}

func TestConcurrentSetsOfOneKeyMakeAConflict(t *testing.T) {
	w := newWorld(t, grantBoth)
	genesis := w.create(t)
	base := w.replay(t, w.a, genesis)
	fromA := write(t, base, w.a, 3*time.Minute, config.Set{Key: "K", Value: "a"})
	fromB := write(t, w.replay(t, w.b, genesis), w.b, 5*time.Minute, config.Set{Key: "K", Value: "b"})

	st := w.replay(t, w.a, genesis, fromA, fromB)
	// The later HLC wins for now: b wrote two minutes after a.
	if v, _ := st.Get("K"); v != "b" {
		t.Errorf("K = %q, want b", v)
	}
	cs := st.Conflicts()
	if len(cs) != 1 || cs[0].Key != "K" {
		t.Fatalf("Conflicts = %+v, want one on K", cs)
	}
	got := cs[0].Values
	if len(got) != 2 || got[0].Value != "b" || got[0].Change != fromB.Hash() || got[1].Value != "a" || !got[1].Author.Equal(w.a.public()) {
		t.Errorf("Values = %+v, want b (in use) then a", got)
	}
}

func TestConcurrentChangesToDifferentKeysMerge(t *testing.T) {
	w := newWorld(t, grantBoth)
	genesis := w.create(t)
	fromA := write(t, w.replay(t, w.a, genesis), w.a, 3*time.Minute, config.Set{Key: "A", Value: "1"})
	fromB := write(t, w.replay(t, w.b, genesis), w.b, 3*time.Minute, config.Set{Key: "B", Value: "2"})

	st := w.replay(t, w.b, genesis, fromA, fromB)
	if a, _ := st.Get("A"); a != "1" {
		t.Errorf("A = %q, want 1", a)
	}
	if b, _ := st.Get("B"); b != "2" {
		t.Errorf("B = %q, want 2", b)
	}
	if cs := st.Conflicts(); len(cs) != 0 {
		t.Errorf("Conflicts = %+v, want none", cs)
	}
}

func TestConcurrentSetAndUnsetConflict(t *testing.T) {
	w := newWorld(t, grantBoth)
	genesis := w.create(t)
	set := write(t, w.replay(t, w.a, genesis), w.a, 3*time.Minute, config.Set{Key: "K", Value: "1"})
	st := w.replay(t, w.a, genesis, set)
	unset := write(t, st, w.a, 4*time.Minute, config.Unset{Key: "K"})
	reset := write(t, st, w.b, 6*time.Minute, config.Set{Key: "K", Value: "2"})

	st = w.replay(t, w.a, genesis, set, unset, reset)
	if v, _ := st.Get("K"); v != "2" {
		t.Errorf("K = %q, want 2", v)
	}
	cs := st.Conflicts()
	if len(cs) != 1 || len(cs[0].Values) != 2 || !cs[0].Values[1].Unset {
		t.Fatalf("Conflicts = %+v, want K between 2 and unset", cs)
	}

	// The unset wins when it is later: K is gone, the Conflict stays.
	late := write(t, w.replay(t, w.a, genesis, set), w.a, 8*time.Minute, config.Unset{Key: "K"})
	st = w.replay(t, w.a, genesis, set, reset, late)
	if v, ok := st.Get("K"); ok {
		t.Errorf("K = %q, want unset", v)
	}
	if cs := st.Conflicts(); len(cs) != 1 || !cs[0].Values[0].Unset {
		t.Errorf("Conflicts = %+v, want K with unset in use", cs)
	}
}

func TestConcurrentSetsOfTheSameValueDoNotConflict(t *testing.T) {
	w := newWorld(t, grantBoth)
	genesis := w.create(t)
	fromA := write(t, w.replay(t, w.a, genesis), w.a, 3*time.Minute, config.Set{Key: "K", Value: "same"})
	fromB := write(t, w.replay(t, w.b, genesis), w.b, 4*time.Minute, config.Set{Key: "K", Value: "same"})
	if cs := w.replay(t, w.a, genesis, fromA, fromB).Conflicts(); len(cs) != 0 {
		t.Errorf("Conflicts = %+v, want none", cs)
	}
}

func TestAChangeOnTopOfEveryContenderResolvesTheConflict(t *testing.T) {
	w := newWorld(t, grantBoth)
	genesis := w.create(t)
	fromA := write(t, w.replay(t, w.a, genesis), w.a, 3*time.Minute, config.Set{Key: "K", Value: "a"})
	fromB := write(t, w.replay(t, w.b, genesis), w.b, 5*time.Minute, config.Set{Key: "K", Value: "b"})
	merged := w.replay(t, w.a, genesis, fromA, fromB)

	// Touching another key on top of both leaves K in conflict.
	other := write(t, merged, w.a, 6*time.Minute, config.Set{Key: "L", Value: "x"})
	st := w.replay(t, w.a, genesis, fromA, fromB, other)
	if cs := st.Conflicts(); len(cs) != 1 {
		t.Fatalf("after writing L: Conflicts = %+v, want K still", cs)
	}

	// Choosing the losing value on top of every head resolves it.
	resolved := write(t, st, w.b, 7*time.Minute, config.Set{Key: "K", Value: "a"})
	st = w.replay(t, w.b, genesis, fromA, fromB, other, resolved)
	if cs := st.Conflicts(); len(cs) != 0 {
		t.Errorf("after resolving: Conflicts = %+v, want none", cs)
	}
	if v, _ := st.Get("K"); v != "a" {
		t.Errorf("K = %q, want a", v)
	}
}

func TestRejectedChangesDoNotConflict(t *testing.T) {
	w := newWorld(t, grantA)
	genesis := w.create(t)
	st := w.replay(t, w.a, genesis)
	good := write(t, st, w.a, 3*time.Minute, config.Set{Key: "K", Value: "good"})
	// b has no Grant: its Change is rejected.
	forged := write(t, st, w.b, 5*time.Minute, config.Set{Key: "K", Value: "evil"})
	st = w.replay(t, w.a, genesis, good, forged)
	if cs := st.Conflicts(); len(cs) != 0 {
		t.Errorf("Conflicts = %+v, want none", cs)
	}
	if v, _ := st.Get("K"); v != "good" {
		t.Errorf("K = %q, want good", v)
	}
}

// TestWinnerDoesNotDependOnReceiptOrder replays one DAG of concurrent
// writes in many orders: every Machine must reach the same values and the
// same Conflicts, whatever order sync delivered the Changes in.
func TestWinnerDoesNotDependOnReceiptOrder(t *testing.T) {
	w := newWorld(t, grantBoth)
	genesis := w.create(t)
	base := w.replay(t, w.a, genesis)
	// a and b write K at the same instant: the HLCs tie, the author key
	// decides.
	a1 := write(t, base, w.a, 3*time.Minute, config.Set{Key: "K", Value: "a1"}, config.Set{Key: "L", Value: "a"})
	b1 := write(t, base, w.b, 3*time.Minute, config.Set{Key: "K", Value: "b1"})
	a2 := write(t, w.replay(t, w.a, genesis, a1), w.a, 4*time.Minute, config.Unset{Key: "L"}, config.Set{Key: "M", Value: "a"})
	b2 := write(t, w.replay(t, w.b, genesis, b1), w.b, 2*time.Minute, config.Set{Key: "L", Value: "b"})
	all := []change.Change{genesis, a1, b1, a2, b2}

	want := w.replay(t, w.a, all...)
	wantConflicts := conflictKeys(want)
	if len(wantConflicts) != 2 {
		t.Fatalf("Conflicts = %v, want K and L", wantConflicts)
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 50 {
		cs := slices.Clone(all)
		rng.Shuffle(len(cs), func(i, j int) { cs[i], cs[j] = cs[j], cs[i] })
		as := w.a
		if rng.IntN(2) == 0 {
			as = w.b
		}
		got := w.replay(t, as, cs...)
		for _, k := range []string{"K", "L", "M"} {
			gv, gok := got.Get(k)
			wv, wok := want.Get(k)
			if gv != wv || gok != wok {
				t.Fatalf("order %v: %s = %q, %v; want %q, %v", hashes(cs), k, gv, gok, wv, wok)
			}
		}
		if g := conflictKeys(got); !slices.Equal(g, wantConflicts) {
			t.Fatalf("order %v: Conflicts = %v, want %v", hashes(cs), g, wantConflicts)
		}
	}
	// The tie on K goes to the larger author key.
	winner := "a1"
	if bytes.Compare(w.b.public(), w.a.public()) > 0 {
		winner = "b1"
	}
	if v, _ := want.Get("K"); v != winner {
		t.Errorf("K = %q, want %q", v, winner)
	}
}

// conflictKeys lists each Conflict as its key and contenders in order.
func conflictKeys(st *config.State) []string {
	var out []string
	for _, c := range st.Conflicts() {
		s := c.Key + ":"
		for _, v := range c.Values {
			s += " " + v.Change.String()[:8]
		}
		out = append(out, s)
	}
	return out
}

func hashes(cs []change.Change) []string {
	var out []string
	for _, c := range cs {
		out = append(out, c.Hash().String()[:8])
	}
	return out
}
