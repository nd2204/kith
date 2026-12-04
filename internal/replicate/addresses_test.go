package replicate

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"net"
	"slices"
	"sync"
	"testing"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/project"
)

// entry is what m's address book holds for key.
func (m *tm) entry(t *testing.T, key ed25519.PublicKey) (Address, bool) {
	t.Helper()
	as, err := m.node.Book.Addresses()
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range as {
		if a.Machine.Equal(key) {
			return a, true
		}
	}
	return Address{}, false
}

// Two Machines that joined through the same Admin know only the Admin's
// address. Syncing with it, each hears where the other is, then syncs with
// it directly: a Change goes between them even with the Admin gone (PRD
// 11.4).
func TestMachinesLearnEachOtherThroughACommonOne(t *testing.T) {
	a, b, c := newTM(t, "alpha"), newTM(t, "bravo"), newTM(t, "charlie")
	id := found(t, a, member{m: b}, member{m: c})
	stopA := a.serve(t)
	b.serve(t)
	c.serve(t)
	a.sync(t, b)
	a.sync(t, c)

	b.sync(t, a)

	heard, ok := b.entry(t, c.pub())
	if !ok || heard.Heard != c.addr {
		t.Fatalf("bravo's book for charlie = %+v, want heard %s", heard, c.addr)
	}
	if !heard.Seen.IsZero() || heard.Addr != "" {
		t.Fatalf("bravo's book for charlie = %+v: an address heard of is not one reached", heard)
	}
	if _, ok := b.entry(t, b.pub()); ok {
		t.Fatal("bravo was told its own address")
	}

	stopA()
	b.writeProject(t, id, project.CreateEnvironment{Config: project.NewConfigID(), Slug: "prod"})
	results, err := b.node.SyncAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(results, func(r Result) bool { return r.Report.Machine.Equal(c.pub()) })
	if i < 0 || results[i].Err != nil {
		t.Fatalf("bravo did not sync with charlie: %+v", results)
	}
	if hb, hc := b.heads(t, id, change.ConfigID{}), c.heads(t, id, change.ConfigID{}); !slices.Equal(hb, hc) {
		t.Fatalf("charlie did not get bravo's Change: heads %v and %v", hb, hc)
	}
	reached, _ := b.entry(t, c.pub())
	if reached.Addr != c.addr || reached.Seen.IsZero() {
		t.Fatalf("bravo's book for charlie = %+v, want reached at %s", reached, c.addr)
	}
}

// An address told for a Machine but held by another computer fails the
// handshake, wanting the Machine's key: the book keeps nothing of that
// computer under the Machine, and keeps the address the Machine was
// reached at.
func TestAnAddressToldWrongIsNeverTakenForTheMachine(t *testing.T) {
	a, b, c, stranger := newTM(t, "alpha"), newTM(t, "bravo"), newTM(t, "charlie"), newTM(t, "stranger")
	found(t, a, member{m: b}, member{m: c})
	a.serve(t)
	stopC := c.serve(t)
	stranger.serve(t)
	b.sync(t, c)
	// alpha says charlie is where the stranger is.
	if err := a.node.Book.Record(Address{Machine: c.pub(), Addr: stranger.addr, Seen: a.now()}); err != nil {
		t.Fatal(err)
	}
	b.sync(t, a)
	stopC()
	dialed := dialLog(b)

	results, err := b.node.SyncAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if !slices.Contains(*dialed, stranger.addr) {
		t.Fatalf("bravo dialed %v: the address heard of charlie was not tried when its own failed", *dialed)
	}
	for _, r := range results {
		if r.Err == nil && r.Report.Machine.Equal(c.pub()) {
			t.Fatalf("bravo synced with charlie at %s, with charlie stopped", r.Addr)
		}
	}
	got, _ := b.entry(t, c.pub())
	if got.Addr != c.addr || got.Hello.Version != "test" {
		t.Fatalf("bravo's book for charlie = %+v, want still reached at %s", got, c.addr)
	}
	if _, ok := b.entry(t, stranger.pub()); ok {
		t.Fatal("bravo's book took in the stranger")
	}
}

// A lie that puts a Machine where another one was reached does not keep
// bravo from syncing with the one really there.
func TestAnAddressToldWrongDoesNotCrowdOutTheMachineThere(t *testing.T) {
	a, b, c, d := newTM(t, "alpha"), newTM(t, "bravo"), newTM(t, "charlie"), newTM(t, "delta")
	// The book lists Machines by key: put charlie's entry, with the lie,
	// before delta's.
	if bytes.Compare(c.pub(), d.pub()) > 0 {
		c, d = d, c
	}
	found(t, a, member{m: b}, member{m: c}, member{m: d})
	a.serve(t)
	d.serve(t)
	b.sync(t, d)
	// alpha says charlie, whom bravo never reached, is where delta is.
	if err := a.node.Book.Record(Address{Machine: c.pub(), Addr: d.addr, Seen: a.now()}); err != nil {
		t.Fatal(err)
	}
	b.sync(t, a)

	results, err := b.node.SyncAll(context.Background())
	if err != nil {
		t.Fatal(err)
	}

	if i := slices.IndexFunc(results, func(r Result) bool { return r.Report.Machine.Equal(d.pub()) }); i < 0 || results[i].Err != nil {
		t.Fatalf("bravo did not sync with delta: %+v", results)
	}
}

// dialLog records the addresses m's Node dials from now on.
func dialLog(m *tm) *[]string {
	var mu sync.Mutex
	var out []string
	dial := m.node.Dial
	m.node.Dial = func(ctx context.Context, addr string) (net.Conn, error) {
		mu.Lock()
		out = append(out, addr)
		mu.Unlock()
		return dial(ctx, addr)
	}
	return &out
}

// alpha holds two Projects: one with bravo, one with charlie. Bravo does
// not hold charlie's, so it hears nothing of charlie.
func TestOnlyMachinesOfASharedProjectAreTold(t *testing.T) {
	a, b, c := newTM(t, "alpha"), newTM(t, "bravo"), newTM(t, "charlie")
	found(t, a, member{m: b})
	found(t, c, member{m: a})
	a.serve(t)
	b.serve(t)
	c.serve(t)
	a.sync(t, b)
	a.sync(t, c)

	b.sync(t, a)
	a.sync(t, b)

	if got, ok := b.entry(t, c.pub()); ok {
		t.Fatalf("bravo heard of charlie, of a Project it does not hold: %+v", got)
	}
}

// A sync works both ways: the Machine called hears too, and calls
// OnAddress so its Agent tries the address soon.
func TestTheMachineCalledHearsToo(t *testing.T) {
	a, b, c := newTM(t, "alpha"), newTM(t, "bravo"), newTM(t, "charlie")
	found(t, a, member{m: b}, member{m: c})
	b.serve(t)
	c.serve(t)
	a.sync(t, c)
	told := 0
	b.node.OnAddress = func() { told++ }

	a.sync(t, b)
	a.sync(t, b)

	if got, _ := b.entry(t, c.pub()); got.Heard != c.addr {
		t.Fatalf("bravo's book for charlie = %+v, want heard %s", got, c.addr)
	}
	if told != 1 {
		t.Fatalf("OnAddress called %d times, want once: the second sync told nothing new", told)
	}
}

// A kith speaking only minor 0 has no POST /addresses: it syncs with one
// speaking minor 1 as before, and neither hears anything.
func TestAPeerAtMinorZeroSyncsWithoutAddresses(t *testing.T) {
	a, b, c := newTM(t, "alpha"), newTM(t, "bravo"), newTM(t, "charlie")
	id := found(t, a, member{m: b}, member{m: c})
	b.node.Minors = &[2]int{0, 0}
	a.serve(t)
	b.serve(t)
	c.serve(t)
	a.sync(t, c)
	b.sync(t, c)
	a.writeProject(t, id, project.CreateEnvironment{Config: project.NewConfigID(), Slug: "prod"})

	b.sync(t, a)
	b.writeProject(t, id, project.CreateEnvironment{Config: project.NewConfigID(), Slug: "stage"})
	a.sync(t, b)

	if ha, hb := a.heads(t, id, change.ConfigID{}), b.heads(t, id, change.ConfigID{}); !slices.Equal(ha, hb) {
		t.Fatalf("alpha and bravo did not converge: %v and %v", ha, hb)
	}
	if got, _ := a.entry(t, b.pub()); got.Minor != 0 {
		t.Fatalf("alpha's book for bravo = %+v, want minor 0", got)
	}
	if got, _ := b.entry(t, c.pub()); got.Heard != "" {
		t.Fatalf("bravo, at minor 0, heard of charlie: %+v", got)
	}
	if got, _ := a.entry(t, c.pub()); got.Heard != "" {
		t.Fatalf("alpha heard of charlie from bravo at minor 0: %+v", got)
	}
}
