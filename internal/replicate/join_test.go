package replicate

import (
	"context"
	"crypto/rand"
	"errors"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/invite"
	"github.com/nd2204/kith/internal/machine"
	"github.com/nd2204/kith/internal/project"
)

// lobby makes m take join requests, at most limit pending per Invite.
func (m *tm) lobby(t *testing.T, limit int) {
	t.Helper()
	m.node.Lobby = &Lobby{Invites: invite.OpenLedger(t.TempDir() + "/invites.json"), Limit: limit}
	m.node.WhoIs = func(context.Context, net.Addr) string { return "someone@" + m.name }
	m.node.Now = func() time.Time { return m.clock }
}

// invite issues an Invite for id on m, which must already serve.
func (m *tm) invite(t *testing.T, id change.ProjectID) invite.Code {
	t.Helper()
	s, err := m.node.Lobby.Invites.Issue(id, 1e12, m.now())
	if err != nil {
		t.Fatal(err)
	}
	host, port, _ := net.SplitHostPort(m.addr)
	p, _ := strconv.Atoi(port)
	return invite.Code{Project: id, Admin: machine.FingerprintOf(m.pub()), Secret: s, Host: host, Port: uint16(p)}
}

func (m *tm) join(code invite.Code) (JoinResult, error) {
	return m.node.Join(context.Background(), code, m.name, m.identity.Recipient().String())
}

func (m *tm) pending(t *testing.T) []JoinRequest {
	t.Helper()
	rs, err := m.node.Lobby.Pending(m.clock)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// approve adds s's Machine to the Project on admin under a new Member.
func approve(t *testing.T, admin, s *tm, id change.ProjectID) {
	t.Helper()
	var mid project.MemberID
	rand.Read(mid[:])
	admin.writeProject(t, id,
		project.AddMember{ID: mid, Name: s.name},
		project.AddMachine{Key: s.pub(), Recipient: s.identity.Recipient().String(), Name: s.name, Member: mid})
	if err := admin.node.Lobby.Resolve(s.pub(), true); err != nil {
		t.Fatal(err)
	}
}

func TestStrangerWithAnInviteFilesAJoinRequestAndNothingElse(t *testing.T) {
	a, s := newTM(t, "alpha"), newTM(t, "stranger")
	id := found(t, a)
	a.lobby(t, 5)
	a.serve(t)
	code := a.invite(t, id)

	res, err := s.join(code)
	if err != nil || res.Approved {
		t.Fatalf("Join = %+v, %v; want a pending request", res, err)
	}
	rs := a.pending(t)
	if len(rs) != 1 || !rs[0].Machine.Equal(s.pub()) || rs[0].Name != "stranger" || rs[0].Project != id || rs[0].WhoIs != "someone@alpha" || rs[0].Addr != "127.0.0.1" {
		t.Fatalf("pending = %+v, want stranger's request with its WhoIs and address", rs)
	}
	// Asking again refreshes the request rather than filing a second one.
	if _, err := s.join(code); err != nil {
		t.Fatal(err)
	}
	if rs := a.pending(t); len(rs) != 1 {
		t.Fatalf("pending = %d requests after asking twice, want 1", len(rs))
	}
	// Every other endpoint stays shut to the stranger.
	if _, err := s.node.Sync(context.Background(), a.addr, a.pub()); err == nil {
		t.Fatal("stranger synced with alpha")
	}
	if s.store.Log(id, change.ConfigID{}).Has(a.project(t, id).Heads[0]) {
		t.Fatal("stranger got the Project log before approval")
	}
}

func TestJoinWithoutALiveInviteIsRefused(t *testing.T) {
	a, s := newTM(t, "alpha"), newTM(t, "stranger")
	id := found(t, a)
	a.lobby(t, 5)
	a.serve(t)
	code := a.invite(t, id)

	forged := code
	forged.Secret = invite.Secret{}
	if _, err := s.join(forged); !errors.Is(err, ErrJoinRefused) {
		t.Fatalf("Join with a forged secret = %v, want ErrJoinRefused", err)
	}
	other := code
	other.Project = change.ProjectID{9}
	if _, err := s.join(other); !errors.Is(err, ErrJoinRefused) {
		t.Fatalf("Join for another Project = %v, want ErrJoinRefused", err)
	}

	if _, err := s.join(code); err != nil {
		t.Fatal(err)
	}
	if _, err := a.node.Lobby.Invites.Revoke(id, a.clock); err != nil {
		t.Fatal(err)
	}
	if rs := a.pending(t); len(rs) != 0 {
		t.Fatalf("pending = %+v after revoke, want none: requests end with their Invite", rs)
	}
	if _, err := s.join(code); !errors.Is(err, ErrJoinRefused) {
		t.Fatalf("Join after revoke = %v, want ErrJoinRefused", err)
	}
}

func TestJoinChecksTheAdminsFingerprint(t *testing.T) {
	a, b, s := newTM(t, "alpha"), newTM(t, "bravo"), newTM(t, "stranger")
	id := found(t, a, member{m: b})
	a.lobby(t, 5)
	a.serve(t)
	code := a.invite(t, id)
	code.Admin = machine.FingerprintOf(b.pub())
	if _, err := s.join(code); err == nil {
		t.Fatal("joined through a Machine whose key is not the one in the Invite")
	}
	if rs := a.pending(t); len(rs) != 0 {
		t.Fatalf("pending = %+v, want none", rs)
	}
}

func TestPendingRequestsPerInviteAreCapped(t *testing.T) {
	a := newTM(t, "alpha")
	id := found(t, a)
	a.lobby(t, 2)
	a.serve(t)
	code := a.invite(t, id)
	for i, name := range []string{"one", "two", "three"} {
		_, err := newTM(t, name).join(code)
		if i < 2 && err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if i == 2 && !errors.Is(err, ErrJoinRefused) {
			t.Fatalf("third request = %v, want ErrJoinRefused", err)
		}
	}
	// Another Invite has room of its own.
	if _, err := newTM(t, "four").join(a.invite(t, id)); err != nil {
		t.Fatal(err)
	}
}

func TestDeniedRequestIsDroppedAndStaysDenied(t *testing.T) {
	a, s := newTM(t, "alpha"), newTM(t, "stranger")
	id := found(t, a)
	a.lobby(t, 5)
	a.serve(t)
	code := a.invite(t, id)
	if _, err := s.join(code); err != nil {
		t.Fatal(err)
	}
	if err := a.node.Lobby.Resolve(s.pub(), false); err != nil {
		t.Fatal(err)
	}
	if rs := a.pending(t); len(rs) != 0 {
		t.Fatalf("pending = %+v after deny", rs)
	}
	if _, err := s.join(code); !errors.Is(err, ErrJoinRefused) {
		t.Fatalf("Join after deny = %v, want ErrJoinRefused", err)
	}
	if err := a.node.Lobby.Resolve(s.pub(), false); !errors.Is(err, ErrNoJoinRequest) {
		t.Fatalf("Resolve of no request = %v, want ErrNoJoinRequest", err)
	}
}

func TestApprovedJoinPullsTheProjectLog(t *testing.T) {
	a, s := newTM(t, "alpha"), newTM(t, "stranger")
	id := found(t, a)
	a.lobby(t, 5)
	a.serve(t)
	code := a.invite(t, id)
	if _, err := s.join(code); err != nil {
		t.Fatal(err)
	}
	approve(t, a, s, id)

	res, err := s.join(code)
	if err != nil || !res.Approved {
		t.Fatalf("Join after approval = %+v, %v; want approved", res, err)
	}
	st := s.project(t, id)
	if m, ok := st.Machine(s.pub()); !ok || m.Name != "stranger" {
		t.Fatalf("stranger's Project log lacks it: %+v", st.Machines)
	}
	if st.CanRead(devID(t, s, id), s.pub()) {
		t.Error("the new machine has a Grant")
	}
	if s.store.Log(id, devID(t, s, id)).Has(a.heads(t, id, devID(t, a, id))[0]) {
		t.Error("the new machine got a Config log it has no Grant on")
	}
	addrs, err := s.node.Book.Addresses()
	if err != nil || len(addrs) != 1 || !addrs[0].Machine.Equal(a.pub()) || addrs[0].Addr != a.addr {
		t.Fatalf("stranger's address book = %+v, %v; want alpha at %s", addrs, err, a.addr)
	}
	// From now on it syncs like any Machine.
	if _, err := s.node.Sync(context.Background(), a.addr, a.pub()); err != nil {
		t.Fatal(err)
	}
}
