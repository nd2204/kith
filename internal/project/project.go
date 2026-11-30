// Package project is the Project log: who belongs to a Project and what
// they may sign (PRD 9.2, 9.3, 10.1, 12.4). Its state is never stored, only
// replayed from the log's Changes.
//
// The log starts with a genesis Change: no parents, a CreateProject op and a
// founding Admin Member holding the signing Machine. The Project id is bound
// to that Machine's key,
//
//	id = SHA-256("kith/project-id/v1" ‖ founder Ed25519 key ‖ salt)[:16]
//
// so nobody else can sign a second root for the same id. Every later Change
// is valid only if, judged by its causal past alone, its author is a Machine
// of an Admin Member.
package project

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"filippo.io/age"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/hlc"
)

// NamePattern is the shape of a Project slug, a Member name and a Machine
// name (PRD 5.1, 10.8).
const NamePattern = "[a-z0-9][a-z0-9-]*"

var nameRE = regexp.MustCompile("^" + NamePattern + "$")

func checkName(what, name string) error {
	if !nameRE.MatchString(name) {
		return fmt.Errorf("invalid %s %q: must match %s", what, name, NamePattern)
	}
	return nil
}

// ValidateSlug reports whether slug can name a Project.
func ValidateSlug(slug string) error { return checkName("project slug", slug) }

// ValidateMemberName reports whether name can name a Member.
func ValidateMemberName(name string) error { return checkName("member name", name) }

// MemberID is a Member's random 128-bit id; names can change, ids do not.
type MemberID [16]byte

// Op is one operation in a Project Change.
type Op interface{ isOp() }

// CreateProject founds the Project; it is valid only in the genesis.
type CreateProject struct {
	// Salt makes the id unique among the founder's Projects.
	Salt        [16]byte
	Slug        string
	FormatFloor uint16
}

// AddMember adds a Member, an Admin or not.
type AddMember struct {
	ID    MemberID
	Name  string
	Admin bool
}

// AddMachine adds a Machine to an existing Member.
type AddMachine struct {
	// Key is the Machine's Ed25519 public key, its identity in the Project.
	Key ed25519.PublicKey
	// Recipient is the Machine's age X25519 recipient ("age1…").
	Recipient string
	Name      string
	Member    MemberID
}

func (CreateProject) isOp() {}
func (AddMember) isOp()     {}
func (AddMachine) isOp()    {}

// Draft is a Project Change before it is signed.
type Draft struct {
	Project change.ProjectID
	Format  uint16
	Parents []change.Hash
	Clock   hlc.Clock
	Ops     []Op
}

// Build encodes and signs d. It checks only the encoding: whether the log
// accepts the Change is Replay's business.
func Build(d Draft, key ed25519.PrivateKey) (change.Change, error) {
	body, err := encodePayload(payload{clock: d.Clock, ops: d.Ops})
	if err != nil {
		return change.Change{}, err
	}
	return change.New(change.Header{Format: d.Format, Project: d.Project, Parents: d.Parents}, body, key)
}

// Founding is what `kith projects create` asks for.
type Founding struct {
	Slug string
	// Member names the founding Admin Member.
	Member string
	// MachineName and Recipient describe the founding Machine.
	MachineName string
	Recipient   string
	Now         time.Time
}

// Create builds the genesis Change of a new Project, signed by key: a fresh
// id, the slug, a Format floor of the highest format this kith writes, and
// the founding Admin Member holding key's Machine.
func Create(f Founding, key ed25519.PrivateKey) (change.Change, error) {
	if err := ValidateSlug(f.Slug); err != nil {
		return change.Change{}, err
	}
	if err := ValidateMemberName(f.Member); err != nil {
		return change.Change{}, err
	}
	var salt [16]byte
	var member MemberID
	rand.Read(salt[:])
	rand.Read(member[:])
	pub := key.Public().(ed25519.PublicKey)
	return Build(Draft{
		Project: deriveID(pub, salt),
		Format:  change.MaxFormat,
		Clock:   hlc.Next(f.Now),
		Ops: []Op{
			CreateProject{Salt: salt, Slug: f.Slug, FormatFloor: change.MaxFormat},
			AddMember{ID: member, Name: f.Member, Admin: true},
			AddMachine{Key: pub, Recipient: f.Recipient, Name: f.MachineName, Member: member},
		},
	}, key)
}

func deriveID(founder ed25519.PublicKey, salt [16]byte) change.ProjectID {
	d := sha256.New()
	d.Write([]byte("kith/project-id/v1"))
	d.Write(founder)
	d.Write(salt[:])
	return change.ProjectID(d.Sum(nil)[:16])
}

// Status is what replay made of a Change.
type Status int

const (
	// Valid Changes make up the state.
	Valid Status = iota + 1
	// Rejected Changes are signed but break a rule; they stay in the DAG and
	// are replicated, but contribute nothing.
	Rejected
	// Unreadable Changes come from a newer kith. They, and every Change
	// descending from them, are set aside until this kith can read them
	// (PRD 14.3).
	Unreadable
)

func (s Status) String() string {
	switch s {
	case Valid:
		return "valid"
	case Rejected:
		return "rejected"
	case Unreadable:
		return "unreadable"
	}
	return fmt.Sprintf("Status(%d)", int(s))
}

// Entry is one Change of the log as replay saw it.
type Entry struct {
	Change change.Change
	Status Status
	// Reason says why a Change was rejected or set aside.
	Reason string
	// Clock and Ops are zero for an Unreadable or malformed Change.
	Clock hlc.Clock
	Ops   []Op
}

// Member is a Member of the Project.
type Member struct {
	ID    MemberID
	Name  string
	Admin bool
}

// Machine is a Machine of the Project.
type Machine struct {
	Key       ed25519.PublicKey
	Recipient string
	Name      string
	Member    MemberID
}

// State is the Project as its log says it is now.
type State struct {
	ID          change.ProjectID
	Slug        string
	FormatFloor uint16
	// Members and Machines are in the order they were added.
	Members  []Member
	Machines []Machine
	// Heads are the log's heads, ascending: the parents of the next Change.
	Heads []change.Hash
	// Log holds every Change in replay order: causal, then by clock, author
	// key and hash among concurrent Changes.
	Log []Entry
}

// IsAdmin reports whether key is a Machine of an Admin Member.
func (s *State) IsAdmin(key ed25519.PublicKey) bool {
	m := s.machine(key)
	if m == nil {
		return false
	}
	mem := s.member(m.Member)
	return mem != nil && mem.Admin
}

// MachineName returns the name of the Machine with key, if it is in the
// Project.
func (s *State) MachineName(key ed25519.PublicKey) (string, bool) {
	if m := s.machine(key); m != nil {
		return m.Name, true
	}
	return "", false
}

func (s *State) machine(key ed25519.PublicKey) *Machine {
	for i := range s.Machines {
		if s.Machines[i].Key.Equal(key) {
			return &s.Machines[i]
		}
	}
	return nil
}

func (s *State) member(id MemberID) *Member {
	for i := range s.Members {
		if s.Members[i].ID == id {
			return &s.Members[i]
		}
	}
	return nil
}

func (s *State) clone() *State {
	return &State{
		ID:          s.ID,
		Slug:        s.Slug,
		FormatFloor: s.FormatFloor,
		Members:     slices.Clone(s.Members),
		Machines:    slices.Clone(s.Machines),
	}
}

// ErrNoGenesis means the Changes hold no valid genesis: there is no Project.
var ErrNoGenesis = errors.New("project log has no valid genesis")

// Replay computes the state of the Project log made of cs, which must be
// closed under ancestry and all belong to one Project.
func Replay(cs []change.Change) (*State, error) {
	order, err := sortCausally(cs)
	if err != nil {
		return nil, err
	}
	entries := make([]Entry, len(order))
	index := make(map[change.Hash]int, len(order))
	haveGenesis := false
	for i, n := range order {
		index[n.c.Hash()] = i
		e := Entry{Change: n.c, Clock: n.clock, Ops: n.ops}
		switch {
		case n.unreadable:
			e.Status, e.Reason = Unreadable, "written by a newer kith"
		case slices.ContainsFunc(n.c.Header().Parents, func(p change.Hash) bool {
			return entries[index[p]].Status == Unreadable
		}):
			e.Status, e.Reason = Unreadable, "descends from an unreadable change"
		case n.malformed != nil:
			e.Status, e.Reason = Rejected, n.malformed.Error()
		default:
			// A Change without parents has an empty past: it can only be
			// the genesis, and the first valid one is.
			var past *State
			if ps := n.c.Header().Parents; len(ps) > 0 {
				past = pastState(entries, index, ps)
			}
			err := check(past, e)
			if err == nil && past == nil && haveGenesis {
				err = errors.New("the Project already has a genesis")
			}
			if err != nil {
				e.Status, e.Reason = Rejected, err.Error()
			} else {
				e.Status = Valid
				haveGenesis = haveGenesis || past == nil
			}
		}
		entries[i] = e
	}
	if !haveGenesis {
		return nil, ErrNoGenesis
	}
	st := &State{}
	for _, e := range entries {
		if e.Status == Valid {
			apply(st, e)
		}
	}
	st.Log = entries
	st.Heads = heads(order)
	return st, nil
}

// pastState replays the valid Changes among parents and their ancestors,
// all of which come before the Change being judged in entries.
func pastState(entries []Entry, index map[change.Hash]int, parents []change.Hash) *State {
	past := make([]bool, len(entries))
	stack := slices.Clone(parents)
	for len(stack) > 0 {
		j := index[stack[len(stack)-1]]
		stack = stack[:len(stack)-1]
		if !past[j] {
			past[j] = true
			stack = append(stack, entries[j].Change.Header().Parents...)
		}
	}
	st := &State{}
	for j, in := range past {
		if in && entries[j].Status == Valid {
			apply(st, entries[j])
		}
	}
	return st
}

// check reports why e is not a valid next Change on top of past, its causal
// past's state. A nil past means e has no parents and must be the genesis.
func check(past *State, e Entry) error {
	h := e.Change.Header()
	author := h.Author
	var st *State
	if past == nil {
		create, ok := firstOp[CreateProject](e.Ops)
		if !ok {
			return errors.New("a change without parents must create the Project")
		}
		if deriveID(author, create.Salt) != h.Project {
			return errors.New("project id is not bound to the author's key")
		}
		st = &State{}
	} else {
		if !past.IsAdmin(author) {
			return errors.New("author is not a machine of an admin member")
		}
		st = past.clone()
	}
	for k, op := range e.Ops {
		if err := applyOp(st, h, op, past == nil && k == 0); err != nil {
			return err
		}
	}
	if h.Format < st.FormatFloor {
		return fmt.Errorf("format %d is below the Project's format floor %d", h.Format, st.FormatFloor)
	}
	if past == nil && !st.IsAdmin(author) {
		return errors.New("the genesis must make its author a machine of an admin member")
	}
	return nil
}

func firstOp[T Op](ops []Op) (T, bool) {
	var zero T
	if len(ops) == 0 {
		return zero, false
	}
	op, ok := ops[0].(T)
	return op, ok
}

// apply folds a valid Change into st. An op that clashes with a concurrent
// Change applied earlier (the same id or name added twice) is skipped.
func apply(st *State, e Entry) {
	h := e.Change.Header()
	for k, op := range e.Ops {
		_ = applyOp(st, h, op, len(h.Parents) == 0 && k == 0)
	}
}

// applyOp applies one op to st. genesis is true only for the first op of a
// parentless Change, the one place CreateProject may appear.
func applyOp(st *State, h change.Header, op Op, genesis bool) error {
	switch op := op.(type) {
	case CreateProject:
		if !genesis {
			return errors.New("the Project is already created")
		}
		if err := ValidateSlug(op.Slug); err != nil {
			return err
		}
		if op.FormatFloor < 1 {
			return errors.New("format floor must be at least 1")
		}
		st.ID, st.Slug, st.FormatFloor = h.Project, op.Slug, op.FormatFloor
	case AddMember:
		if err := ValidateMemberName(op.Name); err != nil {
			return err
		}
		if st.member(op.ID) != nil {
			return errors.New("member id already in use")
		}
		if slices.ContainsFunc(st.Members, func(m Member) bool { return m.Name == op.Name }) {
			return fmt.Errorf("member name %q already in use", op.Name)
		}
		st.Members = append(st.Members, Member(op))
	case AddMachine:
		if err := checkName("machine name", op.Name); err != nil {
			return err
		}
		if _, err := age.ParseX25519Recipient(op.Recipient); err != nil {
			return fmt.Errorf("machine %q: bad age recipient", op.Name)
		}
		if st.member(op.Member) == nil {
			return fmt.Errorf("machine %q: no such member", op.Name)
		}
		if st.machine(op.Key) != nil {
			return errors.New("machine already in the Project")
		}
		if slices.ContainsFunc(st.Machines, func(m Machine) bool { return m.Name == op.Name }) {
			return fmt.Errorf("machine name %q already in use", op.Name)
		}
		st.Machines = append(st.Machines, Machine(op))
	default:
		return fmt.Errorf("unknown op %T", op)
	}
	return nil
}

// node is a Change with its payload decoded, if it could be.
type node struct {
	c          change.Change
	unreadable bool
	malformed  error
	clock      hlc.Clock
	ops        []Op
}

// sortCausally orders cs parents first; among Changes ready at the same time
// the smallest (clock, author key, hash) goes first. It also rejects a Change
// whose clock is not after every parent's.
func sortCausally(cs []change.Change) ([]node, error) {
	byHash := make(map[change.Hash]*node, len(cs))
	for _, c := range cs {
		if c.Header().Project != cs[0].Header().Project || !c.IsProject() {
			return nil, fmt.Errorf("change %s is not in the log of Project %s", c.Hash(), cs[0].Header().Project)
		}
		if _, dup := byHash[c.Hash()]; dup {
			continue
		}
		n := &node{c: c, unreadable: !c.Readable()}
		if !n.unreadable {
			if p, err := decodePayload(c.Body()); err != nil {
				n.malformed = err
			} else {
				n.clock, n.ops = p.clock, p.ops
			}
		}
		byHash[c.Hash()] = n
	}
	waiting := map[change.Hash]int{}
	children := map[change.Hash][]*node{}
	var ready []*node
	for _, n := range byHash {
		ps := n.c.Header().Parents
		for _, p := range ps {
			if _, ok := byHash[p]; !ok {
				return nil, fmt.Errorf("change %s: parent %s missing from the log", n.c.Hash(), p)
			}
			children[p] = append(children[p], n)
		}
		waiting[n.c.Hash()] = len(ps)
		if len(ps) == 0 {
			ready = append(ready, n)
		}
	}
	less := func(a, b *node) int {
		if r := a.clock.Compare(b.clock); r != 0 {
			return r
		}
		if r := bytes.Compare(a.c.Header().Author, b.c.Header().Author); r != 0 {
			return r
		}
		ha, hb := a.c.Hash(), b.c.Hash()
		return bytes.Compare(ha[:], hb[:])
	}
	out := make([]node, 0, len(byHash))
	for len(ready) > 0 {
		i := 0
		for j := range ready {
			if less(ready[j], ready[i]) < 0 {
				i = j
			}
		}
		n := ready[i]
		ready = slices.Delete(ready, i, i+1)
		if n.malformed == nil && !n.unreadable {
			for _, p := range n.c.Header().Parents {
				if pn := byHash[p]; pn.malformed == nil && !pn.unreadable && n.clock.Compare(pn.clock) <= 0 {
					n.malformed = errors.New("clock is not after its parents'")
				}
			}
		}
		out = append(out, *n)
		for _, ch := range children[n.c.Hash()] {
			if waiting[ch.c.Hash()]--; waiting[ch.c.Hash()] == 0 {
				ready = append(ready, ch)
			}
		}
	}
	return out, nil
}

func heads(order []node) []change.Hash {
	isParent := map[change.Hash]bool{}
	for _, n := range order {
		for _, p := range n.c.Header().Parents {
			isParent[p] = true
		}
	}
	var out []change.Hash
	for _, n := range order {
		if !isParent[n.c.Hash()] {
			out = append(out, n.c.Hash())
		}
	}
	slices.SortFunc(out, func(a, b change.Hash) int { return bytes.Compare(a[:], b[:]) })
	return out
}
