package replicate

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/config"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/store"
	"github.com/nd2204/kith/internal/transport"
)

var t0 = time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)

// tm is a test Machine: its keys, its store and its Node.
type tm struct {
	name     string
	key      ed25519.PrivateKey
	identity *age.X25519Identity
	store    *store.Store
	node     *Node
	addr     string
	clock    time.Time
}

func newTM(t *testing.T, name string) *tm {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	id, err := age.GenerateX25519Identity()
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := &tm{name: name, key: key, identity: id, store: s, clock: t0}
	m.node = &Node{
		Store:   s,
		Key:     key,
		Version: "test",
		Book:    OpenBook(t.TempDir() + "/addresses.json"),
		Dial:    transport.Loopback{}.Dial,
		Logf:    func(f string, args ...any) { t.Logf(name+": "+f, args...) },
	}
	return m
}

func (m *tm) pub() ed25519.PublicKey { return m.key.Public().(ed25519.PublicKey) }

func (m *tm) now() time.Time {
	m.clock = m.clock.Add(time.Second)
	return m.clock
}

// serve runs m's Node on a loopback port until the test ends, or until
// the returned stop is called.
func (m *tm) serve(t *testing.T) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	ln, err := transport.Loopback{}.Listen(ctx, 0)
	if err != nil {
		t.Fatal(err)
	}
	m.addr = ln.Addr().String()
	done := make(chan error)
	go func() { done <- m.node.Serve(ctx, ln) }()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			if err := <-done; err != nil {
				t.Errorf("%s: Serve: %v", m.name, err)
			}
		})
	}
	t.Cleanup(stop)
	return stop
}

func (m *tm) put(t *testing.T, cs ...change.Change) {
	t.Helper()
	for _, c := range cs {
		if err := m.store.Log(c.Header().Project, c.Header().Config).Put(c); err != nil {
			t.Fatalf("%s: put: %v", m.name, err)
		}
	}
}

func (m *tm) project(t *testing.T, id change.ProjectID) *project.State {
	t.Helper()
	st, err := m.node.project(id)
	if err != nil {
		t.Fatalf("%s: %v", m.name, err)
	}
	return st
}

// writeProject signs ops on top of m's Project log and stores the Change.
func (m *tm) writeProject(t *testing.T, id change.ProjectID, ops ...project.Op) change.Change {
	t.Helper()
	st := m.project(t, id)
	c, err := project.Build(st.NextDraft(ops, m.now()), m.key)
	if err != nil {
		t.Fatal(err)
	}
	m.put(t, c)
	return c
}

// configState replays a Config log as m reads it.
func (m *tm) configState(t *testing.T, id change.ProjectID, name string) *config.State {
	t.Helper()
	st := m.project(t, id)
	cfg, ok := st.ConfigByName(name)
	if !ok {
		t.Fatalf("%s: no config %q", m.name, name)
	}
	cs, err := m.store.Log(id, cfg.ID).All()
	if err != nil {
		t.Fatal(err)
	}
	cst, err := config.Replay(st, cfg, cs, m.identity)
	if err != nil {
		t.Fatal(err)
	}
	return cst
}

func (m *tm) setValue(t *testing.T, id change.ProjectID, name, key, value string) {
	t.Helper()
	c, err := m.configState(t, id, name).Write([]config.Op{config.Set{Key: key, Value: value}}, m.now(), m.key)
	if err != nil {
		t.Fatal(err)
	}
	m.put(t, c)
}

func (m *tm) heads(t *testing.T, p change.ProjectID, c change.ConfigID) []change.Hash {
	t.Helper()
	hs, err := m.store.Log(p, c).Heads()
	if err != nil {
		t.Fatal(err)
	}
	return hs
}

func (m *tm) sync(t *testing.T, to *tm) Report {
	t.Helper()
	rep, err := m.node.Sync(context.Background(), to.addr, to.pub())
	if err != nil {
		t.Fatalf("%s syncing with %s: %v", m.name, to.name, err)
	}
	return rep
}

// member describes a Machine added to the fixture Project.
type member struct {
	m     *tm
	admin bool
	// grant gives the Machine a Grant on the Config "dev".
	grant bool
}

// found makes a Project founded by admin, with each member's Machine in it
// under a Member of its own, and a Config "dev" granted to admin and to the
// members with grant set. Every Machine gets a copy of the Project log, as
// joining would give it; only admin holds the Config log.
func found(t *testing.T, admin *tm, members ...member) change.ProjectID {
	t.Helper()
	genesis, err := project.Create(project.Founding{
		Slug: "app", Member: admin.name, MachineName: admin.name,
		Recipient: admin.identity.Recipient().String(), Now: admin.now(),
	}, admin.key)
	if err != nil {
		t.Fatal(err)
	}
	admin.put(t, genesis)
	id := genesis.Header().Project
	var ops []project.Op
	for _, mb := range members {
		var mid project.MemberID
		rand.Read(mid[:])
		ops = append(ops,
			project.AddMember{ID: mid, Name: mb.m.name, Admin: mb.admin},
			project.AddMachine{Key: mb.m.pub(), Recipient: mb.m.identity.Recipient().String(), Name: mb.m.name, Member: mid})
	}
	dev := project.NewConfigID()
	ops = append(ops, project.CreateEnvironment{Config: dev, Slug: "dev"}, project.AddGrant{Config: dev, Machine: admin.pub()})
	for _, mb := range members {
		if mb.grant {
			ops = append(ops, project.AddGrant{Config: dev, Machine: mb.m.pub()})
		}
	}
	admin.writeProject(t, id, ops...)
	st := admin.project(t, id)
	cfg, _ := st.Config(dev)
	first, err := config.Create(st, cfg, admin.now(), admin.key)
	if err != nil {
		t.Fatal(err)
	}
	admin.put(t, first)
	cs, err := admin.store.Log(id, change.ConfigID{}).All()
	if err != nil {
		t.Fatal(err)
	}
	log := map[change.Hash]change.Change{}
	for _, c := range cs {
		log[c.Hash()] = c
	}
	for _, mb := range members {
		mb.m.put(t, parentsFirst(log)...)
	}
	return id
}

func devID(t *testing.T, m *tm, id change.ProjectID) change.ConfigID {
	t.Helper()
	cfg, ok := m.project(t, id).ConfigByName("dev")
	if !ok {
		t.Fatal("no dev config")
	}
	return cfg.ID
}

func TestSyncConvergesBothWays(t *testing.T) {
	a, b := newTM(t, "alpha"), newTM(t, "bravo")
	id := found(t, a, member{m: b, admin: true, grant: true})
	dev := devID(t, a, id)
	a.setValue(t, id, "dev", "FROM_A", "1")
	// bravo writes to the Project log while alpha writes to dev: neither
	// has the other's Change.
	b.writeProject(t, id, project.CreateEnvironment{Config: project.NewConfigID(), Slug: "prod"})
	a.serve(t)

	rep := b.sync(t, a)
	if rep.Fetched() == 0 || rep.Pushed() == 0 {
		t.Fatalf("report %+v: want Changes moved both ways", rep.Logs)
	}
	for _, c := range []change.ConfigID{{}, dev} {
		if ha, hb := a.heads(t, id, c), b.heads(t, id, c); !slices.Equal(ha, hb) || len(ha) == 0 {
			t.Fatalf("log %s: heads differ after sync: alpha %v, bravo %v", c, ha, hb)
		}
	}
	if v, _ := b.configState(t, id, "dev").Get("FROM_A"); v != "1" {
		t.Fatalf("bravo reads FROM_A = %q, want 1", v)
	}
	if _, ok := a.project(t, id).ConfigByName("prod"); !ok {
		t.Fatal("alpha did not get bravo's Project Change")
	}

	// Concurrent writes on both sides merge into two heads on both.
	a.setValue(t, id, "dev", "A2", "x")
	b.setValue(t, id, "dev", "B2", "y")
	b.sync(t, a)
	ha, hb := a.heads(t, id, dev), b.heads(t, id, dev)
	if !slices.Equal(ha, hb) || len(ha) != 2 {
		t.Fatalf("after concurrent writes: alpha heads %v, bravo heads %v; want the same two", ha, hb)
	}
	for _, m := range []*tm{a, b} {
		st := m.configState(t, id, "dev")
		if v1, _ := st.Get("A2"); v1 != "x" {
			t.Errorf("%s: A2 = %q", m.name, v1)
		}
		if v2, _ := st.Get("B2"); v2 != "y" {
			t.Errorf("%s: B2 = %q", m.name, v2)
		}
	}

	// A second sync has nothing left to move.
	if rep := b.sync(t, a); rep.Fetched() != 0 || rep.Pushed() != 0 {
		t.Fatalf("idle sync moved Changes: %+v", rep.Logs)
	}
}

func TestSyncFetchesLongHistoryInBatches(t *testing.T) {
	a, b := newTM(t, "alpha"), newTM(t, "bravo")
	defer func(n int) { batchSize = n }(batchSize)
	batchSize = 3
	id := found(t, a, member{m: b, grant: true})
	for i := range 3*batchSize + 1 {
		a.setValue(t, id, "dev", "K", strings.Repeat("v", i%7+1))
	}
	a.serve(t)
	b.sync(t, a)
	dev := devID(t, a, id)
	if ha, hb := a.heads(t, id, dev), b.heads(t, id, dev); !slices.Equal(ha, hb) {
		t.Fatalf("heads differ: %v vs %v", ha, hb)
	}
	// And back: bravo pushes its own long history in batches too.
	for range 2*batchSize + 1 {
		b.setValue(t, id, "dev", "K", "b")
	}
	if rep := b.sync(t, a); rep.Pushed() != 2*batchSize+1 {
		t.Fatalf("pushed %d Changes, want %d", rep.Pushed(), 2*batchSize+1)
	}
	if ha, hb := a.heads(t, id, dev), b.heads(t, id, dev); !slices.Equal(ha, hb) {
		t.Fatalf("heads differ after pushing back: %v vs %v", ha, hb)
	}
}

func TestStrangerFailsTheHandshake(t *testing.T) {
	a, b, c := newTM(t, "alpha"), newTM(t, "bravo"), newTM(t, "charlie")
	found(t, a, member{m: b})
	found(t, c) // charlie has a Project of its own, without alpha
	a.serve(t)
	c.serve(t)

	if _, err := c.node.Sync(context.Background(), a.addr, nil); err == nil {
		t.Fatal("alpha let in charlie, who is in none of its Projects")
	}
	if _, err := a.node.Sync(context.Background(), c.addr, nil); !errors.Is(err, ErrUnknownMachine) {
		t.Fatalf("alpha syncing with charlie = %v, want ErrUnknownMachine", err)
	}
	addrs, err := a.node.Book.Addresses()
	if err != nil {
		t.Fatal(err)
	}
	if len(addrs) != 0 {
		t.Fatalf("alpha's address book recorded %d Machines after refusals", len(addrs))
	}
	// bravo is in alpha's Project, but is not the Machine alpha asked for.
	b.serve(t)
	if _, err := a.node.Sync(context.Background(), b.addr, c.pub()); err == nil {
		t.Fatal("sync accepted a Machine other than the one wanted")
	}
}

func TestOtherProtocolMajorFailsTheHandshake(t *testing.T) {
	a, b := newTM(t, "alpha"), newTM(t, "bravo")
	found(t, a, member{m: b})
	a.serve(t)
	cfg, err := b.node.tlsConfig(false, nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg.NextProtos = []string{"kith/2"}
	conn, err := transport.Loopback{}.Dial(context.Background(), a.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := tls.Client(conn, cfg).Handshake(); err == nil {
		t.Fatal("handshake offering only kith/2 succeeded")
	}
}

func TestConfigLogIsNeverSentWithoutGrant(t *testing.T) {
	a, b := newTM(t, "alpha"), newTM(t, "bravo")
	id := found(t, a, member{m: b}) // bravo has no Grant on dev
	dev := devID(t, a, id)
	a.setValue(t, id, "dev", "SECRET", "s3cret")
	a.serve(t)
	b.serve(t)

	rep := b.sync(t, a)
	for _, l := range rep.Logs {
		if l.Config == dev {
			t.Fatalf("bravo synced dev: %+v", l)
		}
	}
	a.sync(t, b) // alpha must not push dev either
	if hs := b.heads(t, id, dev); len(hs) != 0 {
		t.Fatalf("bravo holds %d dev heads without a Grant", len(hs))
	}

	// Asking anyway is refused by alpha, whatever bravo thinks it may hold.
	s, err := b.node.open(context.Background(), a.addr, b.node.trustMachine(a.pub()))
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	path := logPath(id, dev)
	var hb headsBody
	if err := s.call(context.Background(), "GET", path+"/heads", nil, &hb); !errors.Is(err, errRefused) {
		t.Fatalf("heads of dev without a Grant = %v, want refused", err)
	}
	var cb changesBody
	heads := a.heads(t, id, dev)
	if err := s.call(context.Background(), "POST", path+"/fetch", fetchBody{Hashes: hexHashes(heads)}, &cb); !errors.Is(err, errRefused) {
		t.Fatalf("fetch from dev without a Grant = %v, want refused", err)
	}
}

func TestRejectedChangesAreStoredAndReplicated(t *testing.T) {
	a, b, c := newTM(t, "alpha"), newTM(t, "bravo"), newTM(t, "charlie")
	id := found(t, a, member{m: b}, member{m: c, admin: true})
	// bravo is not an Admin: its Project Change breaks the causal rule.
	var mid project.MemberID
	rand.Read(mid[:])
	bad := b.writeProject(t, id, project.AddMember{ID: mid, Name: "eve", Admin: true})
	a.serve(t)
	b.sync(t, a)
	c.sync(t, a)

	for _, m := range []*tm{a, c} {
		st := m.project(t, id)
		i := slices.IndexFunc(st.Log, func(e project.Entry) bool { return e.Change.Hash() == bad.Hash() })
		if i < 0 {
			t.Fatalf("%s does not hold bravo's rejected Change", m.name)
		}
		if st.Log[i].Status != project.Rejected {
			t.Fatalf("%s: bravo's Change is %v, want rejected", m.name, st.Log[i].Status)
		}
	}
}

func TestBadChangesAreDropped(t *testing.T) {
	a, b := newTM(t, "alpha"), newTM(t, "bravo")
	id := found(t, a, member{m: b, admin: true})
	a.serve(t)
	s, err := b.node.open(context.Background(), a.addr, b.node.trustMachine(a.pub()))
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()

	good := b.writeProject(t, id, project.CreateEnvironment{Config: project.NewConfigID(), Slug: "prod"})
	forged := good.Bytes()
	forged[len(forged)-1] ^= 1 // break the signature
	other := newTM(t, "other")
	otherID := found(t, other)
	foreign, err := other.store.Log(otherID, change.ConfigID{}).All()
	if err != nil {
		t.Fatal(err)
	}
	var res pushResult
	body := changesBody{Changes: [][]byte{forged, foreign[0].Bytes(), []byte("junk")}}
	if err := s.call(context.Background(), "POST", logPath(id, change.ConfigID{})+"/push", body, &res); err != nil {
		t.Fatal(err)
	}
	if res.Stored != 0 || res.Dropped != 3 {
		t.Fatalf("push result %+v, want all three dropped", res)
	}
	if a.store.Log(id, change.ConfigID{}).Has(good.Hash()) {
		t.Fatal("alpha stored a Change with a broken signature")
	}
}

func TestHelloIsRecordedInTheAddressBook(t *testing.T) {
	a, b := newTM(t, "alpha"), newTM(t, "bravo")
	found(t, a, member{m: b})
	a.node.Port = 5484
	b.node.Port = 6000
	a.serve(t)
	b.sync(t, a)

	got, err := b.node.Book.Addresses()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Machine.Equal(a.pub()) || got[0].Addr != a.addr || got[0].Hello.Port != 5484 || got[0].Hello.Format != change.MaxFormat {
		t.Fatalf("bravo's book = %+v, want alpha at %s", got, a.addr)
	}
	got, err = a.node.Book.Addresses()
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || !got[0].Machine.Equal(b.pub()) || got[0].Addr != "127.0.0.1:6000" {
		t.Fatalf("alpha's book = %+v, want bravo at 127.0.0.1:6000", got)
	}
}

func TestHelloMinor(t *testing.T) {
	h := func(lo, hi int) Hello { return Hello{Protocol: [2]int{lo, hi}} }
	if m, err := h(0, 3).Minor(h(1, 5)); err != nil || m != 3 {
		t.Fatalf("Minor = %d, %v; want 3", m, err)
	}
	if _, err := h(0, 1).Minor(h(2, 3)); err == nil {
		t.Fatal("disjoint minors agreed")
	}
}

// blackhole is an address that takes connections and never answers, like
// a peer whose computer hangs.
func blackhole(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	var held []net.Conn
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			held = append(held, c)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return ln.Addr().String()
}

func TestSyncAllDoesNotWaitOnOnePeerToReachTheNext(t *testing.T) {
	a, b := newTM(t, "alpha"), newTM(t, "bravo")
	id := found(t, a, member{m: b, grant: true})
	b.serve(t)
	a.setValue(t, id, "dev", "K", "v")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	results, err := a.node.SyncAll(ctx, blackhole(t), b.addr)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range results {
		if r.Addr == b.addr && r.Err != nil {
			t.Errorf("sync with bravo: %v; a hung peer before it must not hold it up", r.Err)
		}
	}
	if got, _ := b.configState(t, id, "dev").Get("K"); got != "v" {
		t.Errorf("bravo has K = %q, want v", got)
	}
}

func TestPeersOfDifferentMinorsSyncAtTheHighestCommonOne(t *testing.T) {
	a, b := newTM(t, "alpha"), newTM(t, "bravo")
	id := found(t, a, member{m: b})
	a.node.Minors = &[2]int{0, 2}
	b.node.Minors = &[2]int{1, 3}
	a.serve(t)
	c := a.writeProject(t, id, project.AddMember{ID: project.MemberID{0xcc}, Name: "carol"})
	b.sync(t, a)
	if !b.store.Log(id, change.ConfigID{}).Has(c.Hash()) {
		t.Fatal("bravo did not get alpha's Change")
	}

	for _, m := range []*tm{a, b} {
		got, err := m.node.Book.Addresses()
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != 1 || got[0].Minor != 2 {
			t.Errorf("%s's book = %+v, want minor 2", m.name, got)
		}
	}
}

func TestPeersWithoutACommonMinorDoNotSync(t *testing.T) {
	a, b := newTM(t, "alpha"), newTM(t, "bravo")
	found(t, a, member{m: b})
	a.node.Minors = &[2]int{0, 1}
	b.node.Minors = &[2]int{2, 3}
	a.serve(t)
	if _, err := b.node.Sync(context.Background(), a.addr, a.pub()); err == nil || !strings.Contains(err.Error(), "no common protocol minor") {
		t.Errorf("Sync error = %v, want no common protocol minor", err)
	}
}
