package project_test

import (
	"testing"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/project"
)

// granted returns a Project founded by a, with machine b of member bob and
// Environment dev granted to both, and the Changes of its log.
func granted(t *testing.T) (a, b box, dev change.ConfigID, log []change.Change) {
	t.Helper()
	a, b = newBox(t), newBox(t)
	genesis := a.create(t, "vet45", "a")
	dev = newConfigID(t)
	bob := project.MemberID{0xb0}
	c := a.write(t, genesis.Header().Project, []project.Op{
		project.AddMember{ID: bob, Name: "bob"},
		project.AddMachine{Key: b.public(), Recipient: b.recipient, Name: "b", Member: bob},
		project.CreateEnvironment{Config: dev, Slug: "dev"},
		project.AddGrant{Config: dev, Machine: a.public()},
		project.AddGrant{Config: dev, Machine: b.public()},
	}, genesis)
	return a, b, dev, []change.Change{genesis, c}
}

func TestRevokeGrantTakesTheGrantAway(t *testing.T) {
	a, b, dev, log := granted(t)
	id := log[0].Header().Project
	revoke := a.write(t, id, []project.Op{project.RevokeGrant{Config: dev, Machine: b.public()}}, log[1])

	st := replay(t, append(log, revoke)...)
	if s := statusOf(t, st, revoke); s != project.Valid {
		t.Fatalf("revoke: %v", s)
	}
	if st.HasGrant(dev, b.public()) || st.CanRead(dev, b.public()) {
		t.Errorf("b still has a Grant on dev")
	}
	if !st.HasGrant(dev, a.public()) {
		t.Errorf("a lost its Grant on dev")
	}
	cfg, _ := st.Config(dev)
	if !cfg.WasRevoked(b.public()) || cfg.WasRevoked(a.public()) {
		t.Errorf("WasRevoked: b %v, a %v; want true, false", cfg.WasRevoked(b.public()), cfg.WasRevoked(a.public()))
	}

	// A Grant given again after the revocation stands.
	again := a.write(t, id, []project.Op{project.AddGrant{Config: dev, Machine: b.public()}}, revoke)
	if st := replay(t, append(log, revoke, again)...); !st.HasGrant(dev, b.public()) {
		t.Errorf("b has no Grant after being granted again")
	}
}

func TestRevokingAGrantThatDoesNotExistIsRejected(t *testing.T) {
	a, b, dev, log := granted(t)
	id := log[0].Header().Project
	once := a.write(t, id, []project.Op{project.RevokeGrant{Config: dev, Machine: b.public()}}, log[1])
	twice := a.write(t, id, []project.Op{project.RevokeGrant{Config: dev, Machine: b.public()}}, once)
	if s := statusOf(t, replay(t, append(log, once, twice)...), twice); s != project.Rejected {
		t.Errorf("second revoke: %v, want rejected", s)
	}
}

func TestOnlyAnAdminRevokes(t *testing.T) {
	_, b, dev, log := granted(t)
	revoke := b.write(t, log[0].Header().Project, []project.Op{project.RevokeGrant{Config: dev, Machine: b.public()}}, log[1])
	if s := statusOf(t, replay(t, append(log, revoke)...), revoke); s != project.Rejected {
		t.Errorf("revoke by a non-admin: %v, want rejected", s)
	}
}

func TestRevokeWinsOverAConcurrentGrant(t *testing.T) {
	a, b, dev, log := granted(t)
	id := log[0].Header().Project
	revoke := a.write(t, id, []project.Op{project.RevokeGrant{Config: dev, Machine: b.public()}}, log[1])
	// Revoked, then granted again on one side; revoked on the other.
	again := a.write(t, id, []project.Op{project.AddGrant{Config: dev, Machine: b.public()}}, revoke)
	other := a.write(t, id, []project.Op{project.RevokeGrant{Config: dev, Machine: b.public()}}, log[1])

	// Whatever order replay puts them in, the concurrent revoke wins.
	for _, cs := range [][]change.Change{
		append(append([]change.Change{}, log...), revoke, again, other),
		append(append([]change.Change{}, log...), other, revoke, again),
	} {
		st := replay(t, cs...)
		if st.HasGrant(dev, b.public()) {
			t.Errorf("b has a Grant on dev; the concurrent revoke should win")
		}
		// A Change on top of both sees no Grant either.
		top := a.write(t, id, []project.Op{project.AddMember{ID: project.MemberID{0xc0}, Name: "carol"}}, again, other)
		st = replay(t, append(cs, top)...)
		if st.HasGrant(dev, b.public()) {
			t.Errorf("after a later change, b has a Grant on dev")
		}
	}
}

func TestRevokeGrantRoundTrips(t *testing.T) {
	a, b, dev, log := granted(t)
	revoke := a.write(t, log[0].Header().Project, []project.Op{project.RevokeGrant{Config: dev, Machine: b.public()}}, log[1])
	st := replay(t, append(log, revoke)...)
	ops := st.Log[len(st.Log)-1].Ops
	if r, ok := ops[0].(project.RevokeGrant); len(ops) != 1 || !ok || r.Config != dev || !r.Machine.Equal(b.public()) {
		t.Errorf("ops = %+v, want the RevokeGrant back", ops)
	}
}
