package config_test

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/config"
)

func TestRollbackMarkShowsInHistory(t *testing.T) {
	w := newWorld(t, grantA)
	genesis := w.create(t)
	one := write(t, w.replay(t, w.a, genesis), w.a, 3*time.Minute, config.Set{Key: "K", Value: "1"})
	two := write(t, w.replay(t, w.a, genesis, one), w.a, 4*time.Minute, config.Set{Key: "K", Value: "2"})
	back := write(t, w.replay(t, w.a, genesis, one, two), w.a, 5*time.Minute,
		config.Rollback{To: []change.Hash{one.Hash()}}, config.Set{Key: "K", Value: "1"})

	st := w.replay(t, w.a, genesis, one, two, back)
	if v, _ := st.Get("K"); v != "1" {
		t.Errorf("K = %q, want 1", v)
	}
	h := st.History("K")
	last := h[len(h)-1]
	if last.Action != config.ActionRollback || !slices.Equal(last.Source, []change.Hash{one.Hash()}) || last.Value != "1" {
		t.Errorf("last event = %+v, want a rollback to %s", last, one.Hash())
	}
}

// restored lists a plan's restores as KEY=value, KEY=- for an unset, with
// ! when the key is in Conflict and ⚑ when the value is flagged again.
func restored(p config.Plan) []string {
	var out []string
	for _, r := range p.Restores {
		s := r.Key + "="
		if r.ToUnset {
			s += "-"
		} else {
			s += r.To
		}
		if r.Conflict {
			s += "!"
		}
		if r.Flagged {
			s += "⚑"
		}
		out = append(out, s)
	}
	return out
}

func TestRollingBackAConfigRestoresItsStateAtAChangeAndSettlesConflicts(t *testing.T) {
	w := newWorld(t, grantBoth)
	genesis := w.create(t)
	one := write(t, w.replay(t, w.a, genesis), w.a, 3*time.Minute,
		config.Set{Key: "A", Value: "1"}, config.Set{Key: "B", Value: "1"})
	two := write(t, w.replay(t, w.a, genesis, one), w.a, 4*time.Minute,
		config.Set{Key: "A", Value: "2"}, config.Set{Key: "C", Value: "3"})
	// B conflicts: a and b set it concurrently, b to its old value.
	fromA := write(t, w.replay(t, w.a, genesis, one, two), w.a, 5*time.Minute, config.Set{Key: "B", Value: "x"})
	fromB := write(t, w.replay(t, w.b, genesis, one, two), w.b, 6*time.Minute, config.Set{Key: "B", Value: "1"})
	log := []change.Change{genesis, one, two, fromA, fromB}
	st := w.replay(t, w.a, log...)

	at, err := st.At(one.Hash())
	if err != nil {
		t.Fatal(err)
	}
	p := st.RollbackTo(at)
	if got := restored(p); !slices.Equal(got, []string{"A=1", "B=1!", "C=-"}) {
		t.Fatalf("restores = %v, want A=1, B=1 settling its conflict, C unset", got)
	}
	back := write(t, st, w.a, 7*time.Minute, p.Ops()...)
	st = w.replay(t, w.b, append(log, back)...)
	for k, want := range map[string]string{"A": "1", "B": "1"} {
		if v, _ := st.Get(k); v != want {
			t.Errorf("%s = %q, want %q", k, v, want)
		}
	}
	if _, ok := st.Get("C"); ok {
		t.Errorf("C is still set")
	}
	if cs := st.Conflicts(); len(cs) != 0 {
		t.Errorf("Conflicts = %+v, want none", cs)
	}
	h := st.History("B")
	if last := h[len(h)-1]; last.Action != config.ActionRollback || !last.Resolves || !slices.Equal(last.Source, []change.Hash{one.Hash()}) {
		t.Errorf("last event of B = %+v, want a rollback to one that resolves", last)
	}
	if again := st.RollbackTo(at); len(again.Restores) != 0 {
		t.Errorf("rolling back again = %v, want nothing to do", restored(again))
	}
}

func TestRollbackKeepsFlagsAndFlagsAgainAValueFlaggedBefore(t *testing.T) {
	w := newWorld(t, grantA)
	genesis := w.create(t)
	one := write(t, w.replay(t, w.a, genesis), w.a, 3*time.Minute, config.Set{Key: "A", Value: "1"})
	flag := write(t, w.replay(t, w.a, genesis, one), w.a, 4*time.Minute, config.Flag{Key: "A"})
	two := write(t, w.replay(t, w.a, genesis, one, flag), w.a, 5*time.Minute, config.Set{Key: "A", Value: "2"})
	log := []change.Change{genesis, one, flag, two}
	st := w.replay(t, w.a, log...)
	if len(st.Flagged()) != 0 {
		t.Fatalf("Flagged = %v, want none once A is set again", st.Flagged())
	}

	at, err := st.At(one.Hash())
	if err != nil {
		t.Fatal(err)
	}
	p := st.RollbackTo(at)
	if got := restored(p); !slices.Equal(got, []string{"A=1⚑"}) {
		t.Fatalf("restores = %v, want A=1 flagged again: 1 was flagged", got)
	}
	back := write(t, st, w.a, 6*time.Minute, p.Ops()...)
	st = w.replay(t, w.a, append(log, back)...)
	if got := st.Flagged(); !slices.Equal(got, []string{"A"}) {
		t.Errorf("Flagged = %v, want [A]", got)
	}

	// Rolling forward to 2, never flagged, keeps the flag on A.
	at, err = st.At(two.Hash())
	if err != nil {
		t.Fatal(err)
	}
	p = st.RollbackTo(at)
	if got := restored(p); !slices.Equal(got, []string{"A=2"}) {
		t.Fatalf("restores = %v, want A=2, not flagged", got)
	}
	forth := write(t, st, w.a, 7*time.Minute, p.Ops()...)
	st = w.replay(t, w.a, append(log, back, forth)...)
	if v, _ := st.Get("A"); v != "2" || !slices.Equal(st.Flagged(), []string{"A"}) {
		t.Errorf("A = %q, Flagged = %v; want 2, still flagged: a rollback does not clear a flag", v, st.Flagged())
	}
}

func TestRollbackFlagsAgainAValueARotationFlagged(t *testing.T) {
	w, genesis, set := revoked(t)
	rot := rotate(t, w, w.replay(t, w.a, genesis, set), w.a, 4*time.Minute)
	reset := write(t, w.replay(t, w.a, genesis, set, rot), w.a, 5*time.Minute, config.Set{Key: "A", Value: "new"})
	st := w.replay(t, w.a, genesis, set, rot, reset)
	at, err := st.At(set.Hash())
	if err != nil {
		t.Fatal(err)
	}
	if got := restored(st.RollbackTo(at)); !slices.Equal(got, []string{"A=1⚑"}) {
		t.Errorf("restores = %v, want A=1 flagged again: the revoked machine read it", got)
	}
}

func TestReapplyWritesARejectedChangeAgain(t *testing.T) {
	w := newWorld(t, grantBoth)
	genesis := w.create(t)
	before := write(t, w.replay(t, w.b, genesis), w.b, 3*time.Minute, config.Set{Key: "A", Value: "1"})
	w.revoke(t, w.b.public())
	rot := rotate(t, w, w.replay(t, w.a, genesis, before), w.a, 4*time.Minute)
	stale := write(t, w.replay(t, w.b, genesis, before), w.b, 5*time.Minute,
		config.Set{Key: "A", Value: "2"}, config.Set{Key: "B", Value: "3"})
	log := []change.Change{genesis, before, rot, stale}
	st := w.replay(t, w.a, log...)

	if _, err := st.At(stale.Hash()); !errors.Is(err, config.ErrNotValid) {
		t.Errorf("At(rejected) error = %v, want ErrNotValid", err)
	}
	if _, err := st.Reapply(before.Hash()); err == nil {
		t.Errorf("Reapply(valid change) succeeded, want an error")
	}
	p, err := st.Reapply(stale.Hash())
	if err != nil {
		t.Fatal(err)
	}
	if got := restored(p); !slices.Equal(got, []string{"A=2", "B=3"}) {
		t.Fatalf("restores = %v, want A=2 and B=3", got)
	}
	again := write(t, st, w.a, 6*time.Minute, p.Ops()...)
	st = w.replay(t, w.a, append(log, again)...)
	if v, _ := st.Get("A"); v != "2" {
		t.Errorf("A = %q after reapply, want 2", v)
	}
	h := st.History("B")
	if last := h[len(h)-1]; last.Action != config.ActionReapply || !slices.Equal(last.Source, []change.Hash{stale.Hash()}) {
		t.Errorf("last event of B = %+v, want a reapply of the stale change", last)
	}
}

func TestBeforeIsTheValueOfAKeyBeforeItsLatestWrite(t *testing.T) {
	w := newWorld(t, grantA)
	genesis := w.create(t)
	one := write(t, w.replay(t, w.a, genesis), w.a, 3*time.Minute, config.Set{Key: "K", Value: "1"})
	two := write(t, w.replay(t, w.a, genesis, one), w.a, 4*time.Minute, config.Set{Key: "K", Value: "2"}, config.Set{Key: "L", Value: "x"})
	same := write(t, w.replay(t, w.a, genesis, one, two), w.a, 5*time.Minute, config.Set{Key: "K", Value: "2"})
	st := w.replay(t, w.a, genesis, one, two, same)

	snap, err := st.Before("K")
	if err != nil {
		t.Fatal(err)
	}
	if v, _ := snap.Get("K"); v != "1" || !slices.Equal(snap.Heads, []change.Hash{one.Hash()}) {
		t.Errorf("Before(K) = %q at %v, want 1 at one: a write of the same value is skipped", v, snap.Heads)
	}
	if got := restored(st.RollbackTo(snap, "K")); !slices.Equal(got, []string{"K=1"}) {
		t.Errorf("restores = %v, want K=1 only", got)
	}
	// Before its first write, L was not set.
	snap, err = st.Before("L")
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := snap.Get("L"); ok || !slices.Equal(snap.Heads, []change.Hash{one.Hash()}) {
		t.Errorf("Before(L) = %q at %v, want unset as of one", v, snap.Heads)
	}
	if _, err := st.Before("NOPE"); err == nil {
		t.Errorf("Before(NOPE) succeeded; NOPE was never written")
	}
}
