package config_test

import (
	"crypto/ed25519"
	"slices"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/config"
	"github.com/nd2204/kith/internal/project"
)

// project signs ops as the next Change of the Project log, by a.
func (w *world) project(t *testing.T, at time.Duration, ops ...project.Op) {
	t.Helper()
	c, err := project.Build(w.proj.NextDraft(ops, noon.Add(at)), w.a.key)
	if err != nil {
		t.Fatal(err)
	}
	w.log = append(w.log, c)
	if w.proj, err = project.Replay(w.log); err != nil {
		t.Fatal(err)
	}
	w.dev, _ = w.proj.ConfigByName("dev")
}

func (w *world) revoke(t *testing.T, key ed25519.PublicKey) {
	t.Helper()
	w.project(t, 150*time.Second, project.RevokeGrant{Config: w.dev.ID, Machine: key})
}

func rotate(t *testing.T, w *world, st *config.State, as box, at time.Duration) change.Change {
	t.Helper()
	c, err := st.Rotate(w.proj, w.dev, noon.Add(at), as.key)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// revoked returns dev granted to a and b, holding A=1 set by a, with b's
// Grant revoked since.
func revoked(t *testing.T) (w *world, genesis, set change.Change) {
	t.Helper()
	w = newWorld(t, grantBoth)
	genesis = w.create(t)
	set = write(t, w.replay(t, w.a, genesis), w.a, 3*time.Minute, config.Set{Key: "A", Value: "1"})
	w.revoke(t, w.b.public())
	return w, genesis, set
}

func TestRevocationLeavesTheDataKeyExposedUntilRotated(t *testing.T) {
	w, genesis, set := revoked(t)
	st := w.replay(t, w.a, genesis, set)
	if got := keysOf(st.Exposed(w.proj, w.dev)); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("Exposed = %v, want [b]", got)
	}
	rot := rotate(t, w, st, w.a, 4*time.Minute)
	st = w.replay(t, w.a, genesis, set, rot)
	if statusOf(t, st, rot) != config.Valid {
		t.Fatalf("rotation: %v", statusOf(t, st, rot))
	}
	if got := st.Exposed(w.proj, w.dev); len(got) != 0 {
		t.Errorf("Exposed after rotating = %v, want none", keysOf(got))
	}
	if got := st.Missing(w.proj, w.dev); len(got) != 0 {
		t.Errorf("Missing after rotating = %v, want none", keysOf(got))
	}
}

func TestRevokedMachineCannotReadWhatIsWrittenAfterTheRotation(t *testing.T) {
	w, genesis, set := revoked(t)
	rot := rotate(t, w, w.replay(t, w.a, genesis, set), w.a, 4*time.Minute)
	after := write(t, w.replay(t, w.a, genesis, set, rot), w.a, 5*time.Minute, config.Set{Key: "B", Value: "2"})

	if after.Header().Epoch != 2 {
		t.Errorf("epoch after rotating = %d, want 2", after.Header().Epoch)
	}
	if got, _ := w.replay(t, w.a, genesis, set, rot, after).Get("B"); got != "2" {
		t.Errorf("a reads B = %q, want 2", got)
	}
	bst := w.replay(t, w.b, genesis, set, rot, after)
	if statusOf(t, bst, after) != config.Unverified {
		t.Errorf("b sees the change after the rotation as %v, want unverified", statusOf(t, bst, after))
	}
	if _, ok := bst.Get("B"); ok {
		t.Errorf("b reads B written after its revocation")
	}
}

func TestMachineGrantedLaterReadsEveryEpoch(t *testing.T) {
	w, genesis, set := revoked(t)
	rot := rotate(t, w, w.replay(t, w.a, genesis, set), w.a, 4*time.Minute)
	after := write(t, w.replay(t, w.a, genesis, set, rot), w.a, 5*time.Minute, config.Set{Key: "B", Value: "2"})

	// b is granted again: it needs the new epoch's key, though it was
	// wrapped the first one before.
	w.project(t, 6*time.Minute, project.AddGrant{Config: w.dev.ID, Machine: w.b.public()})
	st := w.replay(t, w.a, genesis, set, rot, after)
	missing := st.Missing(w.proj, w.dev)
	if got := keysOf(missing); !slices.Equal(got, []string{"b"}) {
		t.Fatalf("Missing = %v, want [b]", got)
	}
	wrap, err := st.Wrap(missing, noon.Add(7*time.Minute), w.a.key)
	if err != nil {
		t.Fatal(err)
	}
	bst := w.replay(t, w.b, genesis, set, rot, after, wrap)
	for k, want := range map[string]string{"A": "1", "B": "2"} {
		if got, _ := bst.Get(k); got != want {
			t.Errorf("b reads %s = %q, want %q", k, got, want)
		}
	}
}

func TestRevokedMachinesChangeConcurrentWithTheRotationIsRejected(t *testing.T) {
	w := newWorld(t, grantBoth)
	genesis := w.create(t)
	// b wrote before its revocation, and again without having seen it.
	before := write(t, w.replay(t, w.b, genesis), w.b, 3*time.Minute, config.Set{Key: "A", Value: "1"})
	w.revoke(t, w.b.public())
	rot := rotate(t, w, w.replay(t, w.a, genesis, before), w.a, 4*time.Minute)
	stale := write(t, w.replay(t, w.b, genesis, before), w.b, 5*time.Minute, config.Set{Key: "A", Value: "evil"})

	st := w.replay(t, w.a, genesis, before, rot, stale)
	if statusOf(t, st, before) != config.Valid {
		t.Errorf("b's change before the revocation: %v, want valid", statusOf(t, st, before))
	}
	if statusOf(t, st, stale) != config.Rejected {
		t.Errorf("b's change after the revocation: %v, want rejected", statusOf(t, st, stale))
	}
	if got, _ := st.Get("A"); got != "1" {
		t.Errorf("A = %q, want 1", got)
	}
	rej := st.RejectedFromRevoked()
	if len(rej) != 1 || rej[0].Change.Hash() != stale.Hash() {
		t.Errorf("RejectedFromRevoked = %d changes, want the stale one", len(rej))
	}
}

func TestRotationFlagsTheKeysAndASetClearsTheFlag(t *testing.T) {
	w, genesis, set := revoked(t)
	more := write(t, w.replay(t, w.a, genesis, set), w.a, 3*time.Minute+30*time.Second, config.Set{Key: "C", Value: "3"})
	rot := rotate(t, w, w.replay(t, w.a, genesis, set, more), w.a, 4*time.Minute)
	st := w.replay(t, w.a, genesis, set, more, rot)
	if got := st.Flagged(); !slices.Equal(got, []string{"A", "C"}) {
		t.Fatalf("Flagged = %v, want [A C]", got)
	}

	reset := write(t, st, w.a, 5*time.Minute, config.Set{Key: "A", Value: "new"})
	st = w.replay(t, w.a, genesis, set, more, rot, reset)
	if got := st.Flagged(); !slices.Equal(got, []string{"C"}) {
		t.Errorf("Flagged after setting A = %v, want [C]", got)
	}

	// A set concurrent with the rotation, not after it, leaves the flag.
	early := write(t, w.replay(t, w.a, genesis, set, more), w.a, 4*time.Minute+30*time.Second, config.Set{Key: "C", Value: "4"})
	st = w.replay(t, w.a, genesis, set, more, rot, early)
	if !slices.Contains(st.Flagged(), "A") {
		t.Errorf("Flagged = %v, want A still flagged", st.Flagged())
	}
}

func TestFlagAndUnflagByHand(t *testing.T) {
	w := newWorld(t, grantBoth)
	genesis := w.create(t)
	set := write(t, w.replay(t, w.a, genesis), w.a, 3*time.Minute, config.Set{Key: "A", Value: "1"}, config.Set{Key: "B", Value: "2"})
	flag := write(t, w.replay(t, w.a, genesis, set), w.b, 4*time.Minute, config.Flag{Key: "A"}, config.Flag{Key: "B"})
	st := w.replay(t, w.a, genesis, set, flag)
	if got := st.Flagged(); !slices.Equal(got, []string{"A", "B"}) {
		t.Fatalf("Flagged = %v, want [A B]", got)
	}
	if v, _ := st.Get("A"); v != "1" {
		t.Errorf("A = %q after flagging, want 1", v)
	}
	unflag := write(t, st, w.a, 5*time.Minute, config.Unflag{Key: "B"})
	st = w.replay(t, w.a, genesis, set, flag, unflag)
	if got := st.Flagged(); !slices.Equal(got, []string{"A"}) {
		t.Errorf("Flagged after unflagging B = %v, want [A]", got)
	}
	if v, _ := st.Get("B"); v != "2" {
		t.Errorf("B = %q after unflagging, want 2", v)
	}
	if cs := st.Conflicts(); len(cs) != 0 {
		t.Errorf("Conflicts = %+v, want none", cs)
	}
}
