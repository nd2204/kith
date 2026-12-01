package project_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"testing"
	"time"

	"filippo.io/age"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/hlc"
	"github.com/nd2204/kith/internal/project"
)

var noon = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

// box is one simulated Machine: its signing key and age recipient.
type box struct {
	key       ed25519.PrivateKey
	recipient string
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
	return box{key: key, recipient: id.Recipient().String()}
}

func (b box) public() ed25519.PublicKey { return b.key.Public().(ed25519.PublicKey) }

// create founds Project slug on b, with member alice and machine name.
func (b box) create(t *testing.T, slug, name string) change.Change {
	t.Helper()
	c, err := project.Create(project.Founding{
		Slug: slug, Member: "alice", MachineName: name, Recipient: b.recipient, Now: noon,
	}, b.key)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// tick makes each written Change a minute later than the last, so clocks
// rise along every causal path as they do on a real Machine.
var tick time.Duration

// write signs ops on top of parents with b's key.
func (b box) write(t *testing.T, id change.ProjectID, ops []project.Op, parents ...change.Change) change.Change {
	t.Helper()
	tick += time.Minute
	d := project.Draft{Project: id, Format: change.MaxFormat, Ops: ops, Clock: hlc.Next(noon.Add(tick))}
	for _, p := range parents {
		d.Parents = append(d.Parents, p.Hash())
	}
	c, err := project.Build(d, b.key)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func replay(t *testing.T, cs ...change.Change) *project.State {
	t.Helper()
	st, err := project.Replay(cs)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func statusOf(t *testing.T, st *project.State, c change.Change) project.Status {
	t.Helper()
	for _, e := range st.Log {
		if e.Change.Hash() == c.Hash() {
			return e.Status
		}
	}
	t.Fatalf("change %s not in log", c.Hash())
	return 0
}

func memberNames(st *project.State) map[string]bool {
	out := map[string]bool{}
	for _, m := range st.Members {
		out[m.Name] = m.Admin
	}
	return out
}

func TestCreateFoundsProjectWithAdminMemberAndMachine(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "alices-macbook")
	st := replay(t, genesis)

	if st.Slug != "vet45" {
		t.Errorf("Slug = %q, want vet45", st.Slug)
	}
	if st.ID != genesis.Header().Project || st.ID == (change.ProjectID{}) {
		t.Errorf("ID = %v, want the genesis header's non-zero id", st.ID)
	}
	if st.FormatFloor != change.MaxFormat {
		t.Errorf("FormatFloor = %d, want %d", st.FormatFloor, change.MaxFormat)
	}
	if len(st.Members) != 1 || st.Members[0].Name != "alice" || !st.Members[0].Admin {
		t.Fatalf("Members = %+v, want one admin alice", st.Members)
	}
	if len(st.Machines) != 1 {
		t.Fatalf("Machines = %+v, want one", st.Machines)
	}
	m := st.Machines[0]
	if m.Name != "alices-macbook" || !m.Key.Equal(a.public()) || m.Recipient != a.recipient || m.Member != st.Members[0].ID {
		t.Errorf("Machine = %+v, want alices-macbook with a's keys in alice", m)
	}
	if len(st.Log) != 1 || st.Log[0].Status != project.Valid || st.Log[0].Clock.Time() != noon {
		t.Errorf("Log = %+v, want the genesis, valid, at noon", st.Log)
	}
	if !st.IsAdmin(a.public()) {
		t.Errorf("IsAdmin(founder) = false")
	}
}

func TestEachCreateGetsItsOwnID(t *testing.T) {
	a := newBox(t)
	if a.create(t, "vet45", "m").Header().Project == a.create(t, "vet45", "m").Header().Project {
		t.Error("two Projects created on one Machine share an id")
	}
}

func TestCreateRejectsBadNames(t *testing.T) {
	a := newBox(t)
	for _, f := range []project.Founding{
		{Slug: "Vet45", Member: "alice", MachineName: "m"},
		{Slug: "vet_45", Member: "alice", MachineName: "m"},
		{Slug: "-vet", Member: "alice", MachineName: "m"},
		{Slug: "vet45", Member: "Alice", MachineName: "m"},
		{Slug: "vet45", Member: "", MachineName: "m"},
	} {
		f.Recipient = a.recipient
		if _, err := project.Create(f, a.key); err == nil {
			t.Errorf("Create(%+v) succeeded", f)
		}
	}
}

func TestAdminCanAddMember(t *testing.T) {
	a, b := newBox(t), newBox(t)
	genesis := a.create(t, "vet45", "a")
	id := genesis.Header().Project
	bob := project.MemberID{0xb0}
	add := a.write(t, id, []project.Op{
		project.AddMember{ID: bob, Name: "bob"},
		project.AddMachine{Key: b.public(), Recipient: b.recipient, Name: "b", Member: bob},
	}, genesis)

	st := replay(t, genesis, add)
	if statusOf(t, st, add) != project.Valid {
		t.Fatalf("admin's change rejected: %+v", st.Log)
	}
	if got := memberNames(st); len(got) != 2 || got["bob"] {
		t.Errorf("members = %v, want alice and non-admin bob", got)
	}
	if st.IsAdmin(b.public()) {
		t.Error("bob's machine counts as admin")
	}
	if len(st.Heads) != 1 || st.Heads[0] != add.Hash() {
		t.Errorf("Heads = %v, want [%v]", st.Heads, add.Hash())
	}
}

func TestChangeFromMachineOutsideProjectIsRejected(t *testing.T) {
	a, stranger := newBox(t), newBox(t)
	genesis := a.create(t, "vet45", "a")
	id := genesis.Header().Project
	evil := project.MemberID{0xee}
	grab := stranger.write(t, id, []project.Op{
		project.AddMember{ID: evil, Name: "mallory", Admin: true},
		project.AddMachine{Key: stranger.public(), Recipient: stranger.recipient, Name: "evil", Member: evil},
	}, genesis)

	st := replay(t, genesis, grab)
	if statusOf(t, st, grab) != project.Rejected {
		t.Errorf("stranger's change not rejected")
	}
	if len(st.Members) != 1 || len(st.Machines) != 1 || st.IsAdmin(stranger.public()) {
		t.Errorf("stranger's change took effect: %+v %+v", st.Members, st.Machines)
	}
}

func TestChangeFromNonAdminMemberIsRejected(t *testing.T) {
	a, b, c := newBox(t), newBox(t), newBox(t)
	genesis := a.create(t, "vet45", "a")
	id := genesis.Header().Project
	bob, carol := project.MemberID{0xb0}, project.MemberID{0xc0}
	addBob := a.write(t, id, []project.Op{
		project.AddMember{ID: bob, Name: "bob"},
		project.AddMachine{Key: b.public(), Recipient: b.recipient, Name: "b", Member: bob},
	}, genesis)
	bobAddsCarol := b.write(t, id, []project.Op{
		project.AddMember{ID: carol, Name: "carol"},
		project.AddMachine{Key: c.public(), Recipient: c.recipient, Name: "c", Member: carol},
	}, addBob)

	st := replay(t, genesis, addBob, bobAddsCarol)
	if statusOf(t, st, bobAddsCarol) != project.Rejected {
		t.Errorf("non-admin's change not rejected")
	}
	if memberNames(st)["carol"] {
		t.Errorf("carol added by a non-admin")
	}
}

func TestPermissionIsJudgedByTheChangesParents(t *testing.T) {
	// A promotes bob to admin, but bob's change does not descend from that
	// promotion: by its own parents bob is no admin, so it is rejected.
	a, b, c := newBox(t), newBox(t), newBox(t)
	genesis := a.create(t, "vet45", "a")
	id := genesis.Header().Project
	bob, carol := project.MemberID{0xb0}, project.MemberID{0xc0}
	addBob := a.write(t, id, []project.Op{
		project.AddMember{ID: bob, Name: "bob", Admin: true},
		project.AddMachine{Key: b.public(), Recipient: b.recipient, Name: "b", Member: bob},
	}, genesis)
	concurrent := b.write(t, id, []project.Op{
		project.AddMember{ID: carol, Name: "carol"},
		project.AddMachine{Key: c.public(), Recipient: c.recipient, Name: "c", Member: carol},
	}, genesis)
	after := b.write(t, id, []project.Op{
		project.AddMember{ID: project.MemberID{0xd0}, Name: "dave"},
	}, addBob)

	st := replay(t, genesis, addBob, concurrent, after)
	if statusOf(t, st, concurrent) != project.Rejected {
		t.Errorf("change concurrent with bob's promotion accepted")
	}
	if statusOf(t, st, after) != project.Valid {
		t.Errorf("change after bob's promotion rejected")
	}
	if got := memberNames(st); got["carol"] || len(got) != 3 {
		t.Errorf("members = %v, want alice, bob and dave", got)
	}
}

func TestSecondRootForTheSameProjectIsRejected(t *testing.T) {
	// A stranger who knows the Project id signs a fresh root naming
	// themself admin. The id is bound to the founder's key, so it fails.
	a, stranger := newBox(t), newBox(t)
	genesis := a.create(t, "vet45", "a")
	id := genesis.Header().Project
	evil := project.MemberID{0xee}
	// Its clock is earlier than the real genesis, so it replays first.
	root, err := project.Build(project.Draft{
		Project: id, Format: change.MaxFormat, Clock: hlc.Next(noon.Add(-time.Hour)),
		Ops: []project.Op{
			project.CreateProject{Slug: "vet45", FormatFloor: change.MaxFormat},
			project.AddMember{ID: evil, Name: "mallory", Admin: true},
			project.AddMachine{Key: stranger.public(), Recipient: stranger.recipient, Name: "evil", Member: evil},
		},
	}, stranger.key)
	if err != nil {
		t.Fatal(err)
	}

	st := replay(t, genesis, root)
	if statusOf(t, st, root) != project.Rejected {
		t.Errorf("forged root not rejected")
	}
	if st.IsAdmin(stranger.public()) || len(st.Members) != 1 {
		t.Errorf("forged root took effect: %+v", st.Members)
	}
}

func TestCreateProjectOutsideTheRootIsRejected(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "a")
	again := a.write(t, genesis.Header().Project, []project.Op{
		project.CreateProject{Slug: "other", FormatFloor: change.MaxFormat},
	}, genesis)
	st := replay(t, genesis, again)
	if statusOf(t, st, again) != project.Rejected || st.Slug != "vet45" {
		t.Errorf("second CreateProject: status %v, slug %q", statusOf(t, st, again), st.Slug)
	}
}

func TestReplayWithoutGenesisFails(t *testing.T) {
	a, stranger := newBox(t), newBox(t)
	genesis := a.create(t, "vet45", "a")
	forged := stranger.write(t, genesis.Header().Project, []project.Op{
		project.CreateProject{Slug: "vet45", FormatFloor: change.MaxFormat},
	})
	for _, cs := range [][]change.Change{nil, {forged}} {
		if _, err := project.Replay(cs); !errors.Is(err, project.ErrNoGenesis) {
			t.Errorf("Replay(%d changes) error = %v, want ErrNoGenesis", len(cs), err)
		}
	}
}

func TestUnreadableChangeAndItsDescendantsAreSetAside(t *testing.T) {
	a, b := newBox(t), newBox(t)
	genesis := a.create(t, "vet45", "a")
	id := genesis.Header().Project
	future, err := change.New(change.Header{
		Format: change.MaxFormat + 1, Project: id, Parents: []change.Hash{genesis.Hash()},
	}, []byte("payload from a newer kith"), a.key)
	if err != nil {
		t.Fatal(err)
	}
	bob := project.MemberID{0xb0}
	child := a.write(t, id, []project.Op{
		project.AddMember{ID: bob, Name: "bob"},
		project.AddMachine{Key: b.public(), Recipient: b.recipient, Name: "b", Member: bob},
	}, future)

	st := replay(t, genesis, future, child)
	if statusOf(t, st, future) != project.Unreadable || statusOf(t, st, child) != project.Unreadable {
		t.Errorf("statuses = %v, %v; want both unreadable", statusOf(t, st, future), statusOf(t, st, child))
	}
	if len(st.Members) != 1 {
		t.Errorf("descendant of an unreadable change took effect")
	}
}

func TestClockNotAfterItsParentsIsRejected(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "a")
	back, err := project.Build(project.Draft{
		Project: genesis.Header().Project, Format: change.MaxFormat,
		Parents: []change.Hash{genesis.Hash()}, Clock: hlc.Next(noon.Add(-time.Hour)),
		Ops: []project.Op{project.AddMember{ID: project.MemberID{0xb0}, Name: "bob"}},
	}, a.key)
	if err != nil {
		t.Fatal(err)
	}
	if st := replay(t, genesis, back); statusOf(t, st, back) != project.Rejected {
		t.Errorf("change with a clock before its parent's accepted")
	}
}

func TestMalformedPayloadIsRejected(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "a")
	junk, err := change.New(change.Header{
		Format: change.MaxFormat, Project: genesis.Header().Project, Parents: []change.Hash{genesis.Hash()},
	}, []byte("not a payload"), a.key)
	if err != nil {
		t.Fatal(err)
	}
	st := replay(t, genesis, junk)
	if statusOf(t, st, junk) != project.Rejected {
		t.Errorf("malformed payload not rejected")
	}
}

func TestFounderCannotSignASecondRoot(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "a")
	create := replay(t, genesis).Log[0].Ops[0].(project.CreateProject)
	create.Slug = "renamed"
	m := project.MemberID{0x01}
	again := a.write(t, genesis.Header().Project, []project.Op{
		create,
		project.AddMember{ID: m, Name: "alice2", Admin: true},
		project.AddMachine{Key: a.public(), Recipient: a.recipient, Name: "a", Member: m},
	})
	st := replay(t, genesis, again)
	if statusOf(t, st, again) != project.Rejected || st.Slug != "vet45" {
		t.Errorf("second root: status %v, slug %q", statusOf(t, st, again), st.Slug)
	}
}

func TestAdminChangeWithoutParentsIsRejected(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "a")
	orphan := a.write(t, genesis.Header().Project, []project.Op{
		project.AddMember{ID: project.MemberID{0xb0}, Name: "bob"},
	})
	st := replay(t, genesis, orphan)
	if statusOf(t, st, orphan) != project.Rejected || len(st.Members) != 1 {
		t.Errorf("parentless non-genesis change accepted")
	}
}

func TestMachineCannotAddAMachineToItsOwnMember(t *testing.T) {
	a, thief := newBox(t), newBox(t)
	genesis := a.create(t, "vet45", "a")
	st := replay(t, genesis)
	alice := st.Members[0].ID
	add := a.write(t, st.ID, []project.Op{
		project.AddMachine{Key: thief.public(), Recipient: thief.recipient, Name: "laptop", Member: alice},
	}, genesis)

	st = replay(t, genesis, add)
	if statusOf(t, st, add) != project.Rejected {
		t.Fatal("a machine added a machine to its own member")
	}
	if _, ok := st.Machine(thief.public()); ok {
		t.Error("the rejected change took effect")
	}
}
