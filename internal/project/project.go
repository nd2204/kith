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
	"github.com/nd2204/kith/internal/dag"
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

// ValidateEnvironment reports whether slug can name an Environment, and so
// its root Config.
func ValidateEnvironment(slug string) error { return checkName("environment slug", slug) }

// BranchPattern is the shape of a Branch config's name: its root's name,
// then `_`, then a suffix (PRD 5.1). The first `_` always splits the root's
// name from the suffix, since an Environment slug has none.
const BranchPattern = "<env>_[a-z0-9][a-z0-9_-]*"

var branchRE = regexp.MustCompile("^(" + NamePattern + ")_[a-z0-9][a-z0-9_-]*$")

// ValidateBranch reports whether name can name a Branch config, and returns
// the name of the root Config it inherits from.
func ValidateBranch(name string) (root string, err error) {
	m := branchRE.FindStringSubmatch(name)
	if m == nil {
		return "", fmt.Errorf("invalid branch config name %q: must match %s", name, BranchPattern)
	}
	return m[1], nil
}

// ValidateMemberName reports whether name can name a Member.
func ValidateMemberName(name string) error { return checkName("member name", name) }

// ValidateMachineName reports whether name can name a Machine.
func ValidateMachineName(name string) error { return checkName("machine name", name) }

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

// CreateEnvironment creates an Environment and its root Config, both named
// Slug (PRD 5.1). The signing Machine becomes the Config's creator: the one
// Machine allowed to write the first Change of the Config's log.
type CreateEnvironment struct {
	// Config is the root Config's random id: its log's name.
	Config change.ConfigID
	Slug   string
}

// AddGrant gives a Machine read and write access to a Config (PRD 9.4).
type AddGrant struct {
	Config  change.ConfigID
	Machine ed25519.PublicKey
}

// RevokeGrant takes a Machine's Grant on a Config away (PRD 9.6). Of a
// revocation and a concurrent Grant of the same Machine on the same Config,
// the revocation wins (PRD 12.4).
type RevokeGrant struct {
	Config  change.ConfigID
	Machine ed25519.PublicKey
}

// CreateBranch creates a Branch config inheriting from Root, a root Config
// of the same Environment (PRD 5.1). Name must be Root's name, `_` and a
// suffix. Like CreateEnvironment, the signing Machine becomes the Config's
// creator.
type CreateBranch struct {
	Config change.ConfigID
	Root   change.ConfigID
	Name   string
}

// ArchiveConfig archives a Config (PRD 13.4). Archiving a root Config
// archives its Branch configs that are not archived yet, in the same stroke.
type ArchiveConfig struct {
	Config change.ConfigID
}

// UnarchiveConfig brings back a Config and everything the Change that
// archived it archived along with it. It fails while the Config's root or
// the Project is archived.
type UnarchiveConfig struct {
	Config change.ConfigID
}

// ArchiveProject archives the Project and every Config of it not archived
// yet (PRD 13.4).
type ArchiveProject struct{}

// UnarchiveProject brings back the Project and the Configs the Change that
// archived it archived along with it.
type UnarchiveProject struct{}

// RaiseFormatFloor raises the Project's Format floor (PRD 14.2): from the
// Change that carries it on, every Change of the Project log and of its
// Config logs is written at Floor or above. The floor only rises; of two
// concurrent raises the higher wins. The Change itself is written at the
// floor it raises from, so every kith of the Project can read it.
type RaiseFormatFloor struct {
	Floor uint16
}

func (CreateProject) isOp()     {}
func (RaiseFormatFloor) isOp()  {}
func (CreateBranch) isOp()      {}
func (AddMember) isOp()         {}
func (AddMachine) isOp()        {}
func (CreateEnvironment) isOp() {}
func (AddGrant) isOp()          {}
func (RevokeGrant) isOp()       {}
func (ArchiveConfig) isOp()     {}
func (UnarchiveConfig) isOp()   {}
func (ArchiveProject) isOp()    {}
func (UnarchiveProject) isOp()  {}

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
	if err := change.Writable(d.Format); err != nil {
		return change.Change{}, err
	}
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
	// Environments are created in the genesis too, each granted to the
	// founding Machine.
	Environments []string
	Now          time.Time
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
	ops := []Op{
		CreateProject{Salt: salt, Slug: f.Slug, FormatFloor: change.MaxFormat},
		AddMember{ID: member, Name: f.Member, Admin: true},
		AddMachine{Key: pub, Recipient: f.Recipient, Name: f.MachineName, Member: member},
	}
	for _, env := range f.Environments {
		if err := ValidateEnvironment(env); err != nil {
			return change.Change{}, err
		}
		cfg := NewConfigID()
		ops = append(ops, CreateEnvironment{Config: cfg, Slug: env}, AddGrant{Config: cfg, Machine: pub})
	}
	return Build(Draft{
		Project: deriveID(pub, salt),
		Format:  change.MaxFormat,
		Clock:   hlc.Next(f.Now),
		Ops:     ops,
	}, key)
}

// NewConfigID returns a fresh random Config id.
func NewConfigID() change.ConfigID {
	var id change.ConfigID
	rand.Read(id[:])
	return id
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

// Config is a Config of the Project.
type Config struct {
	ID   change.ConfigID
	Name string
	// Environment is the name of the Environment the Config belongs to; for
	// a root Config it is the Config's own name.
	Environment string
	// Root is the root Config a Branch config inherits from; zero for a
	// root Config.
	Root change.ConfigID
	// Creator is the Machine that signed the Change creating the Config; it
	// alone may write the first Change of the Config's log.
	Creator ed25519.PublicKey
	// Grants are the Machines with a Grant on the Config, in grant order.
	Grants []ed25519.PublicKey
	// Revoked are the Machines whose Grant on the Config was ever revoked,
	// granted again since or not: a Config log rejects their Changes
	// written after the revocation (PRD 12.4).
	Revoked []ed25519.PublicKey
	// ArchivedBy is the Change that archived the Config, zero while it is
	// not archived. Unarchiving brings back every Config that Change
	// archived.
	ArchivedBy change.Hash
}

// WasRevoked reports whether the Machine with key ever had its Grant on c
// revoked.
func (c Config) WasRevoked(key ed25519.PublicKey) bool {
	return slices.ContainsFunc(c.Revoked, func(r ed25519.PublicKey) bool { return r.Equal(key) })
}

// Archived reports whether c is archived.
func (c Config) Archived() bool { return c.ArchivedBy != change.Hash{} }

// State is the Project as its log says it is now.
type State struct {
	ID          change.ProjectID
	Slug        string
	FormatFloor uint16
	// Members, Machines and Configs are in the order they were added.
	Members  []Member
	Machines []Machine
	Configs  []Config
	// Heads are the log's heads, ascending: the parents of the next Change.
	Heads []change.Hash
	// Log holds every Change in replay order: causal, then by clock, author
	// key and hash among concurrent Changes.
	Log []Entry
	// ArchivedBy is the Change that archived the Project, zero while it is
	// not archived.
	ArchivedBy change.Hash
}

// Archived reports whether the Project is archived.
func (s *State) Archived() bool { return s.ArchivedBy != change.Hash{} }

// NextDraft returns a Draft of ops on top of the log's heads, at the
// Project's Format floor, with a clock after every head's.
func (s *State) NextDraft(ops []Op, now time.Time) Draft {
	var clocks []hlc.Clock
	for _, e := range s.Log {
		if slices.Contains(s.Heads, e.Change.Hash()) {
			clocks = append(clocks, e.Clock)
		}
	}
	return Draft{Project: s.ID, Format: s.FormatFloor, Parents: s.Heads, Clock: hlc.Next(now, clocks...), Ops: ops}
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

// Machine returns the Machine with key, if it is in the Project.
func (s *State) Machine(key ed25519.PublicKey) (Machine, bool) {
	if m := s.machine(key); m != nil {
		return *m, true
	}
	return Machine{}, false
}

// ConfigByName returns the Config called name.
func (s *State) ConfigByName(name string) (Config, bool) {
	for _, c := range s.Configs {
		if c.Name == name {
			return c, true
		}
	}
	return Config{}, false
}

// HasGrant reports whether the Machine with key has a Grant on config.
func (s *State) HasGrant(config change.ConfigID, key ed25519.PublicKey) bool {
	c := s.config(config)
	return c != nil && slices.ContainsFunc(c.Grants, func(g ed25519.PublicKey) bool { return g.Equal(key) })
}

// CanRead reports whether the Machine with key may read config: it has a
// Grant on it, or on a Branch config of it (PRD 9.4).
func (s *State) CanRead(config change.ConfigID, key ed25519.PublicKey) bool {
	if s.HasGrant(config, key) {
		return true
	}
	return slices.ContainsFunc(s.Configs, func(c Config) bool { return c.Root == config && s.HasGrant(c.ID, key) })
}

// Config returns the Config with id.
func (s *State) Config(id change.ConfigID) (Config, bool) {
	if c := s.config(id); c != nil {
		return *c, true
	}
	return Config{}, false
}

// IsBranch reports whether c is a Branch config.
func (c Config) IsBranch() bool { return !c.Root.IsZero() }

func (s *State) config(id change.ConfigID) *Config {
	for i := range s.Configs {
		if s.Configs[i].ID == id {
			return &s.Configs[i]
		}
	}
	return nil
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
		Configs:     cloneConfigs(s.Configs),
		ArchivedBy:  s.ArchivedBy,
	}
}

func cloneConfigs(cs []Config) []Config {
	out := slices.Clone(cs)
	for i := range out {
		out[i].Grants = slices.Clone(out[i].Grants)
		out[i].Revoked = slices.Clone(out[i].Revoked)
	}
	return out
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
	all := make([]bool, len(entries))
	for i := range all {
		all[i] = true
	}
	st := fold(entries, index, all)
	st.Log = entries
	st.Heads = dag.Heads(cs)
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
	return fold(entries, index, past)
}

// fold replays the valid entries among those in, in order. A Grant that is
// concurrent with a valid revocation of the same Grant among in (neither
// has the other in its causal past) is skipped: the revocation wins (PRD
// 12.4), whichever replay order put first.
func fold(entries []Entry, index map[change.Hash]int, in []bool) *State {
	type grant struct {
		config  change.ConfigID
		machine string
	}
	type revoke struct {
		at   int
		past map[int]bool
	}
	revokes := map[grant][]revoke{}
	for j, e := range entries {
		if !in[j] || e.Status != Valid {
			continue
		}
		for _, op := range e.Ops {
			if r, ok := op.(RevokeGrant); ok {
				g := grant{r.Config, string(r.Machine)}
				revokes[g] = append(revokes[g], revoke{at: j, past: ancestors(entries, index, j)})
			}
		}
	}
	st := &State{}
	for j, e := range entries {
		if !in[j] || e.Status != Valid {
			continue
		}
		var past map[int]bool
		overruled := func(op AddGrant) bool {
			rs := revokes[grant{op.Config, string(op.Machine)}]
			if len(rs) == 0 {
				return false
			}
			if past == nil {
				past = ancestors(entries, index, j)
			}
			return slices.ContainsFunc(rs, func(r revoke) bool { return !past[r.at] && !r.past[j] })
		}
		apply(st, e, overruled)
	}
	return st
}

// ancestors returns the positions in entries of the ancestors of entries[i].
func ancestors(entries []Entry, index map[change.Hash]int, i int) map[int]bool {
	out := map[int]bool{}
	stack := slices.Clone(entries[i].Change.Header().Parents)
	for len(stack) > 0 {
		j := index[stack[len(stack)-1]]
		stack = stack[:len(stack)-1]
		if !out[j] {
			out[j] = true
			stack = append(stack, entries[j].Change.Header().Parents...)
		}
	}
	return out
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
		// An old Machine may not vouch for a new one of its own Member: a
		// thief holding it could otherwise add a machine of theirs (PRD
		// 10.2).
		own := past.machine(author).Member
		for _, op := range e.Ops {
			if add, ok := op.(AddMachine); ok && add.Member == own {
				return errors.New("a machine cannot add a machine to its own member")
			}
		}
		st = past.clone()
	}
	// The floor a Change answers to is its causal past's: a raise is
	// written at the floor it raises from.
	floor := st.FormatFloor
	for k, op := range e.Ops {
		if err := applyOp(st, e.Change, op, past == nil && k == 0); err != nil {
			return err
		}
	}
	if past == nil {
		floor = st.FormatFloor
	}
	if h.Format < floor {
		return fmt.Errorf("format %d is below the Project's format floor %d", h.Format, floor)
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
// Change applied earlier (the same id or name added twice) is skipped, and
// so is a Grant that overruled says a concurrent revocation beats.
func apply(st *State, e Entry, overruled func(AddGrant) bool) {
	genesis := len(e.Change.Header().Parents) == 0
	for k, op := range e.Ops {
		if g, ok := op.(AddGrant); ok && overruled(g) {
			continue
		}
		_ = applyOp(st, e.Change, op, genesis && k == 0)
	}
}

// applyOp applies one op to st. genesis is true only for the first op of a
// parentless Change, the one place CreateProject may appear.
func applyOp(st *State, c change.Change, op Op, genesis bool) error {
	h := c.Header()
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
	case CreateEnvironment:
		if err := ValidateEnvironment(op.Slug); err != nil {
			return err
		}
		if err := checkNewConfig(st, op.Config, op.Slug); err != nil {
			return err
		}
		st.Configs = append(st.Configs, Config{ID: op.Config, Name: op.Slug, Environment: op.Slug, Creator: h.Author})
	case CreateBranch:
		env, err := ValidateBranch(op.Name)
		if err != nil {
			return err
		}
		if err := checkNewConfig(st, op.Config, op.Name); err != nil {
			return err
		}
		root := st.config(op.Root)
		if root == nil || root.IsBranch() {
			return fmt.Errorf("branch config %q: its root is not a root Config of the Project", op.Name)
		}
		if root.Name != env {
			return fmt.Errorf("branch config %q must inherit from %q, not %q", op.Name, env, root.Name)
		}
		st.Configs = append(st.Configs, Config{ID: op.Config, Name: op.Name, Environment: root.Environment, Root: op.Root, Creator: h.Author})
	case AddGrant:
		c := st.config(op.Config)
		if c == nil {
			return errors.New("grant on a config that does not exist")
		}
		m := st.machine(op.Machine)
		if m == nil {
			return errors.New("grant to a machine not in the Project")
		}
		if slices.ContainsFunc(c.Grants, func(g ed25519.PublicKey) bool { return g.Equal(op.Machine) }) {
			return fmt.Errorf("machine %q already has a Grant on %q", m.Name, c.Name)
		}
		c.Grants = append(c.Grants, op.Machine)
	case RevokeGrant:
		c := st.config(op.Config)
		if c == nil {
			return errors.New("revocation on a config that does not exist")
		}
		i := slices.IndexFunc(c.Grants, func(g ed25519.PublicKey) bool { return g.Equal(op.Machine) })
		if i < 0 {
			return errors.New("revocation of a Grant that does not exist")
		}
		c.Grants = slices.Delete(c.Grants, i, i+1)
		if !c.WasRevoked(op.Machine) {
			c.Revoked = append(c.Revoked, op.Machine)
		}
	case ArchiveConfig:
		cfg := st.config(op.Config)
		if cfg == nil {
			return errors.New("archive of a config that does not exist")
		}
		if cfg.Archived() {
			return fmt.Errorf("config %q is already archived", cfg.Name)
		}
		by := c.Hash()
		cfg.ArchivedBy = by
		for i := range st.Configs {
			if b := &st.Configs[i]; b.Root == op.Config && !b.Archived() {
				b.ArchivedBy = by
			}
		}
	case UnarchiveConfig:
		cfg := st.config(op.Config)
		if cfg == nil {
			return errors.New("unarchive of a config that does not exist")
		}
		if !cfg.Archived() {
			return fmt.Errorf("config %q is not archived", cfg.Name)
		}
		if st.Archived() {
			return fmt.Errorf("config %q: the Project is archived", cfg.Name)
		}
		if root := st.config(cfg.Root); root != nil && root.Archived() {
			return fmt.Errorf("config %q: its root %q is archived", cfg.Name, root.Name)
		}
		st.unarchive(cfg.ArchivedBy)
	case ArchiveProject:
		if st.Archived() {
			return errors.New("the Project is already archived")
		}
		st.ArchivedBy = c.Hash()
		for i := range st.Configs {
			if !st.Configs[i].Archived() {
				st.Configs[i].ArchivedBy = st.ArchivedBy
			}
		}
	case RaiseFormatFloor:
		if op.Floor <= st.FormatFloor {
			return fmt.Errorf("format floor is already %d; it only rises", st.FormatFloor)
		}
		st.FormatFloor = op.Floor
	case UnarchiveProject:
		if !st.Archived() {
			return errors.New("the Project is not archived")
		}
		st.unarchive(st.ArchivedBy)
		st.ArchivedBy = change.Hash{}
	default:
		return fmt.Errorf("unknown op %T", op)
	}
	return nil
}

// unarchive brings back every Config the Change by archived.
func (st *State) unarchive(by change.Hash) {
	for i := range st.Configs {
		if st.Configs[i].ArchivedBy == by {
			st.Configs[i].ArchivedBy = change.Hash{}
		}
	}
}

// checkNewConfig reports whether a new Config may take id and name.
func checkNewConfig(st *State, id change.ConfigID, name string) error {
	if id.IsZero() {
		return errors.New("config id must not be zero")
	}
	if st.config(id) != nil {
		return errors.New("config id already in use")
	}
	if _, ok := st.ConfigByName(name); ok {
		return fmt.Errorf("config name %q already in use", name)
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

// sortCausally decodes cs and orders it with dag.Sort. It also rejects a
// Change whose clock is not after every parent's.
func sortCausally(cs []change.Change) ([]node, error) {
	nodes := make([]node, 0, len(cs))
	for _, c := range cs {
		if !c.IsProject() {
			return nil, fmt.Errorf("change %s is not in a Project log", c.Hash())
		}
		n := node{c: c, unreadable: !c.Readable()}
		if !n.unreadable {
			if p, err := decodePayload(c.Body()); err != nil {
				n.malformed = err
			} else {
				n.clock, n.ops = p.clock, p.ops
			}
		}
		nodes = append(nodes, n)
	}
	out, err := dag.Sort(nodes, func(n node) (change.Change, hlc.Clock) { return n.c, n.clock })
	if err != nil {
		return nil, err
	}
	index := make(map[change.Hash]int, len(out))
	for i := range out {
		n := &out[i]
		index[n.c.Hash()] = i
		if n.malformed != nil || n.unreadable {
			continue
		}
		for _, p := range n.c.Header().Parents {
			if pn := out[index[p]]; pn.malformed == nil && !pn.unreadable && n.clock.Compare(pn.clock) <= 0 {
				n.malformed = errors.New("clock is not after its parents'")
			}
		}
	}
	return out, nil
}
