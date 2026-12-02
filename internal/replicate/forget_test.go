package replicate

import (
	"testing"

	"github.com/nd2204/kith/internal/change"
)

// holds reports whether m's store holds the Project log of id.
func (m *tm) holds(t *testing.T, id change.ProjectID) bool {
	t.Helper()
	ids, err := m.store.Projects()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range ids {
		if p == id {
			return true
		}
	}
	return false
}

func TestAForgottenProjectDoesNotComeBackBySync(t *testing.T) {
	b, a := newTM(t, "b"), newTM(t, "a")
	id := found(t, b, member{m: a, grant: true})
	// Another Project keeps a and b known to each other.
	found(t, b, member{m: a})
	a.serve(t)
	b.serve(t)
	b.sync(t, a)
	if len(a.heads(t, id, devID(t, b, id))) == 0 {
		t.Fatal("a did not get the dev log")
	}

	if err := a.store.Forget(id); err != nil {
		t.Fatal(err)
	}
	// b, still counting a as a Machine of the Project, writes and syncs.
	b.setValue(t, id, "dev", "API_KEY", "v1")
	b.writeProject(t, id)
	rep := b.sync(t, a)
	for _, l := range rep.Logs {
		if l.Project != id {
			continue
		}
		if !l.Refused || l.Pushed > 0 || l.Fetched > 0 {
			t.Errorf("log %s of the forgotten Project: %+v, want refused and nothing moved", l.Config, l)
		}
	}
	// a has nothing of the Project left to ask b for.
	a.sync(t, b)
	if a.holds(t, id) {
		t.Error("a holds the Project again")
	}
}

func TestJoiningAForgottenProjectAgainBringsItBack(t *testing.T) {
	b, a := newTM(t, "b"), newTM(t, "a")
	id := found(t, b, member{m: a})
	b.lobby(t, 5)
	b.serve(t)
	if err := a.store.Forget(id); err != nil {
		t.Fatal(err)
	}

	// a is still a Machine of the Project in b's log: a live Invite lets
	// it straight back in.
	res, err := a.join(b.invite(t, id))
	if err != nil || !res.Approved {
		t.Fatalf("Join = %+v, %v; want approved", res, err)
	}
	if !a.holds(t, id) {
		t.Error("a does not hold the Project after joining it again")
	}
}
