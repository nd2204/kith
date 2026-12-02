// Package config is a Config's log: its keys and values, end-to-end
// encrypted to the Machines with a Grant (PRD 9.4, 9.5, 12.1–12.3).
//
// A Config log holds two kinds of Change, told apart by the header's epoch:
//
//   - A key Change (epoch 0) carries data keys wrapped with age to some
//     Machines. Its body is the HLC in clear followed by an age file, so
//     every Machine of the Config can order it, while only the recipients
//     can open it. The first Change of every Config log is a key Change
//     written by the Config's creator, holding the epoch 1 data key.
//   - A value Change (epoch ≥ 1) sets or unsets keys. Its body is a 24-byte
//     nonce and the XChaCha20-Poly1305 ciphertext of its payload under that
//     epoch's data key, with the exact header bytes as associated data, so
//     the ciphertext cannot be moved under another header.
//
// Encoding (big-endian):
//
//	key body      = wall u64 | logical u32 | age file
//	key plaintext = config [16] | n u16 | (epoch u32 | data key [32]) × n
//	value body    = nonce [24] | ciphertext
//	value payload = wall u64 | logical u32 | n u16 | op × n
//	op            = type u16 | len u32 | value
//	Set           = key str | value (len u32 | UTF-8 bytes)
//	Unset         = key str
//	Flag, Unflag  = key str
//	Rollback      = n u16 | hash [32] × n
//	Reapply       = hash [32]
//	str           = len u16 | UTF-8 bytes
package config

import (
	"bytes"
	"cmp"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"filippo.io/age"
	"golang.org/x/crypto/chacha20poly1305"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/dag"
	"github.com/nd2204/kith/internal/hlc"
	"github.com/nd2204/kith/internal/project"
)

// MaxValueSize is the largest value kith stores, in bytes (PRD 5.2). It may
// be raised, never lowered.
const MaxValueSize = 64 << 10

// KeyPattern is the shape of a key name: an environment variable name.
const KeyPattern = "[A-Za-z_][A-Za-z0-9_]*"

var keyRE = regexp.MustCompile("^" + KeyPattern + "$")

// ValidateKey reports whether name can name a key.
func ValidateKey(name string) error {
	if !keyRE.MatchString(name) || len(name) > 255 {
		return fmt.Errorf("invalid key %q: must match %s, at most 255 bytes", name, KeyPattern)
	}
	return nil
}

// ValidateValue reports whether v can be stored: UTF-8 text without NUL, at
// most MaxValueSize bytes.
func ValidateValue(v string) error {
	if !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
		return errors.New("value must be UTF-8 text without NUL bytes; encode binary data as base64")
	}
	if len(v) > MaxValueSize {
		return fmt.Errorf("value is %d bytes; the limit is %d (64 KiB)", len(v), MaxValueSize)
	}
	return nil
}

// Op is one operation in a value Change.
type Op interface{ isOp() }

// Set gives a key a value.
type Set struct {
	Key   string
	Value string
}

// Unset removes a key.
type Unset struct {
	Key string
}

// Flag marks a key as needing rotation at its source (PRD 13.1), without
// changing its value.
type Flag struct {
	Key string
}

// Unflag clears the flags on a key that are in the Change's causal past,
// without changing its value.
type Unflag struct {
	Key string
}

// Rollback marks a Change as a rollback (PRD 13.3): its writes give keys
// back the values they had as of the Changes To. It changes nothing by
// itself, and a set in its Change does not clear the key's flags.
type Rollback struct {
	To []change.Hash
}

// Reapply marks a Change as writing again the keys of Of, a rejected
// Change (PRD 13.3). Like Rollback, its sets do not clear flags.
type Reapply struct {
	Of change.Hash
}

func (Set) isOp()      {}
func (Unset) isOp()    {}
func (Flag) isOp()     {}
func (Unflag) isOp()   {}
func (Rollback) isOp() {}
func (Reapply) isOp()  {}

// validateOps checks every op, and that a Change carries at most one mark
// (Rollback or Reapply), alongside at least one write.
func validateOps(ops []Op) error {
	marks, writes := 0, 0
	for _, op := range ops {
		if err := validateOp(op); err != nil {
			return err
		}
		switch op.(type) {
		case Rollback, Reapply:
			marks++
		case Set, Unset:
			writes++
		}
	}
	if marks > 1 {
		return errors.New("a change carries at most one rollback or reapply mark")
	}
	if marks == 1 && writes == 0 {
		return errors.New("a rollback or reapply writes at least one key")
	}
	return nil
}

func validateOp(op Op) error {
	switch op := op.(type) {
	case Set:
		if err := ValidateKey(op.Key); err != nil {
			return err
		}
		if err := ValidateValue(op.Value); err != nil {
			return fmt.Errorf("%s: %w", op.Key, err)
		}
	case Unset:
		return ValidateKey(op.Key)
	case Flag:
		return ValidateKey(op.Key)
	case Unflag:
		return ValidateKey(op.Key)
	case Rollback:
		if len(op.To) == 0 || len(op.To) > 0xffff {
			return errors.New("a rollback names between 1 and 65535 changes")
		}
	case Reapply:
	default:
		return fmt.Errorf("unknown op %T", op)
	}
	return nil
}

type dataKey = [chacha20poly1305.KeySize]byte

// Create returns the first Change of cfg's log, signed by key, which must be
// cfg's creator: a fresh epoch 1 data key wrapped to every Machine with a
// Grant on cfg. The key is not kept anywhere else, so a creator without a
// Grant cannot read the Config afterwards.
func Create(proj *project.State, cfg project.Config, now time.Time, key ed25519.PrivateKey) (change.Change, error) {
	if !cfg.Creator.Equal(key.Public()) {
		return change.Change{}, errors.New("only the machine that created the Config writes its first change")
	}
	var to []project.Machine
	for _, g := range cfg.Grants {
		m, ok := proj.Machine(g)
		if !ok {
			return change.Change{}, errors.New("grant to a machine not in the Project")
		}
		to = append(to, m)
	}
	if len(to) == 0 {
		return change.Change{}, fmt.Errorf("config %q has no Grant: nobody could read it", cfg.Name)
	}
	if err := change.Writable(proj.FormatFloor); err != nil {
		return change.Change{}, err
	}
	var k dataKey
	rand.Read(k[:])
	h := change.Header{Format: proj.FormatFloor, Project: proj.ID, Config: cfg.ID}
	return sealKeys(h, hlc.Next(now), []epochKey{{1, k}}, to, key)
}

// Missing returns the Machines of proj that may read cfg (a Grant on it, or
// on a Branch config of it) but have not been wrapped the newest epoch's
// data key yet: the Machines a holder of cfg should wrap its data keys to
// (PRD 9.4). A key Change counts for the Machines it lists in
// ExtRecipients when every rotation of the log is in its causal past; one
// listing no recipients (written before ExtRecipients) counts for nobody,
// so its recipients are wrapped to again.
func (s *State) Missing(proj *project.State, cfg project.Config) []project.Machine {
	var out []project.Machine
	for _, m := range proj.Machines {
		if proj.CanRead(cfg.ID, m.Key) && !s.wrapped(m.Key) {
			out = append(out, m)
		}
	}
	return out
}

func (s *State) wrapped(m ed25519.PublicKey) bool {
	return slices.ContainsFunc(s.keyChanges, func(kc keyChange) bool {
		return kc.lists(m) && !slices.ContainsFunc(s.keyChanges, func(r keyChange) bool {
			return r.rotation && r.at != kc.at && !kc.past[r.at]
		})
	})
}

// Exposed returns the Machines that may no longer read cfg (their Grant was
// revoked) but were wrapped a data key that no rotation has replaced yet.
// While it is not empty the Config's revocation is pending key rotation
// (PRD 9.6), and the first holder of cfg to see it rotates. A Machine gone
// from the Project comes with its key only.
func (s *State) Exposed(proj *project.State, cfg project.Config) []project.Machine {
	var out []project.Machine
	seen := map[string]bool{}
	for _, kc := range s.keyChanges {
		if slices.ContainsFunc(s.keyChanges, func(r keyChange) bool { return r.rotation && r.past[kc.at] }) {
			continue
		}
		for _, k := range kc.recipients {
			if seen[string(k)] || proj.CanRead(cfg.ID, k) {
				continue
			}
			seen[string(k)] = true
			m, ok := proj.Machine(k)
			if !ok {
				m = project.Machine{Key: k}
			}
			out = append(out, m)
		}
	}
	return out
}

// Rotate builds a key Change on top of the log's heads starting a new
// epoch (PRD 12.6): a fresh data key, wrapped along with every key this
// Machine holds, of every epoch, to every Machine of proj that may read
// cfg, so that no other Machine reads what is written next. Only a Machine
// with a Grant on the Config writes a valid one.
func (s *State) Rotate(proj *project.State, cfg project.Config, now time.Time, key ed25519.PrivateKey) (change.Change, error) {
	if !s.CanRead() {
		return change.Change{}, ErrNoKey
	}
	if err := change.Writable(s.floor); err != nil {
		return change.Change{}, err
	}
	var to []project.Machine
	for _, m := range proj.Machines {
		if proj.CanRead(cfg.ID, m.Key) {
			to = append(to, m)
		}
	}
	if len(to) == 0 {
		return change.Change{}, fmt.Errorf("config %q has no Grant: nobody could read it", cfg.Name)
	}
	epoch := s.maxEpoch + 1
	var k dataKey
	rand.Read(k[:])
	keys := []epochKey{{epoch, k}}
	for e, ks := range s.keys {
		for _, k := range ks {
			keys = append(keys, epochKey{e, k})
		}
	}
	h := change.Header{Format: s.floor, Project: s.project, Config: s.config, Parents: s.Heads,
		Extensions: []change.Extension{{Type: change.ExtEpoch, Value: binary.BigEndian.AppendUint32(nil, epoch)}}}
	return sealKeys(h, hlc.Next(now, s.headClocks()...), keys, to, key)
}

// rotationEpoch returns the epoch a key Change rotates to, if it is a
// rotation.
func rotationEpoch(h change.Header) (uint32, bool) {
	if h.Epoch != 0 {
		return 0, false
	}
	for _, e := range h.Extensions {
		if e.Type == change.ExtEpoch && len(e.Value) == 4 {
			return binary.BigEndian.Uint32(e.Value), true
		}
	}
	return 0, false
}

// Wrap builds a key Change on top of the log's heads wrapping every data
// key this Machine holds, of every epoch, to the Machines to, signed by
// key. Only a Machine with a Grant on the Config writes a valid one.
func (s *State) Wrap(to []project.Machine, now time.Time, key ed25519.PrivateKey) (change.Change, error) {
	if !s.CanRead() {
		return change.Change{}, ErrNoKey
	}
	if len(to) == 0 {
		return change.Change{}, errors.New("no machine to wrap the data keys to")
	}
	if err := change.Writable(s.floor); err != nil {
		return change.Change{}, err
	}
	var keys []epochKey
	for e, ks := range s.keys {
		for _, k := range ks {
			keys = append(keys, epochKey{e, k})
		}
	}
	h := change.Header{Format: s.floor, Project: s.project, Config: s.config, Parents: s.Heads}
	return sealKeys(h, hlc.Next(now, s.headClocks()...), keys, to, key)
}

// headClocks returns the clocks of the log's heads that could be read.
func (s *State) headClocks() []hlc.Clock {
	var out []hlc.Clock
	for _, e := range s.Log {
		if slices.Contains(s.Heads, e.Change.Hash()) {
			out = append(out, e.Clock)
		}
	}
	return out
}

// Status is what replay made of a Change.
type Status int

const (
	// Valid Changes make up the state.
	Valid Status = iota + 1
	// Rejected Changes are signed but break a rule or cannot be decrypted;
	// they stay in the DAG but contribute nothing (PRD 12.3).
	Rejected
	// Unreadable Changes come from a newer kith; they and their descendants
	// are set aside (PRD 14.3).
	Unreadable
	// Unverified value Changes are under an epoch whose data key this
	// Machine does not hold yet; they are checked when the key arrives.
	Unverified
)

func (s Status) String() string {
	switch s {
	case Valid:
		return "valid"
	case Rejected:
		return "rejected"
	case Unreadable:
		return "unreadable"
	case Unverified:
		return "unverified"
	}
	return fmt.Sprintf("Status(%d)", int(s))
}

// Entry is one Change of the log as replay saw it.
type Entry struct {
	Change change.Change
	Status Status
	Reason string
	// Clock is zero when the Change could not be read.
	Clock hlc.Clock
	// Ops are the decrypted ops of a value Change.
	Ops []Op
}

// State is a Config as its log, read by one Machine, says it is now.
type State struct {
	project change.ProjectID
	config  change.ConfigID
	// floor is the Project's Format floor: the format new Changes take.
	floor uint16
	// keys holds every data key this Machine could unwrap, by epoch. An
	// epoch may have several candidates if Machines disagreed; decryption
	// tries each.
	keys map[uint32][]dataKey
	// values holds the value in use of every key that has one: the winner
	// of its register.
	values map[string]string
	// registers holds, by key, the writes of it no later write has in its
	// causal past: one when the key is settled, several when concurrent
	// Changes wrote it (PRD 12.5).
	registers map[string][]Contender
	// origin holds, for a data key this Machine opened in the rotation
	// that made it, that rotation: of concurrent rotations to one epoch,
	// the later (HLC, then author key) wins for writing (PRD 12.6).
	origin map[dataKey]origin
	// maxEpoch is the highest epoch the log names.
	maxEpoch uint32
	// keyChanges are the valid key Changes, in replay order.
	keyChanges []keyChange
	// flags holds, by key, the flags on it (positions in Log) that no set
	// or unflag of the key has in its causal past (PRD 13.1).
	flags map[string][]int
	// marks holds what merge saw of each write, by position in Log and key.
	marks map[write]mark
	// autoFlags holds, by position in Log, the keys a rotation flagged.
	autoFlags map[int][]string
	// writes holds, by key, every write of it by a valid Change, in replay
	// order.
	writes map[string][]Contender
	// flagged holds, by key, the values of it a flag was ever put on: what
	// a rollback or reapply flags again when it restores one (PRD 13.3).
	flagged map[string]map[string]bool
	// Heads are the log's heads, ascending: the parents of the next Change.
	Heads []change.Hash
	// Log holds every Change in replay order.
	Log []Entry
}

// Unreadable returns how many Changes of the log this kith set aside as
// written by a newer kith, or descending from one. While it is not zero the
// Config is frozen as it was before them (PRD 14.3).
func (s *State) Unreadable() int {
	n := 0
	for _, e := range s.Log {
		if e.Status == Unreadable {
			n++
		}
	}
	return n
}

// CanRead reports whether this Machine holds a data key of the Config.
func (s *State) CanRead() bool { return len(s.keys) > 0 }

// Get returns the value of key.
func (s *State) Get(key string) (string, bool) {
	v, ok := s.values[key]
	return v, ok
}

// Keys returns the names of the Config's keys, sorted.
func (s *State) Keys() []string {
	out := make([]string, 0, len(s.values))
	for k := range s.values {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// ErrNoKey means this Machine holds no data key of the Config: it has no
// Grant, or its key has not been wrapped yet.
var ErrNoKey = errors.New("this machine holds no data key for the Config")

// Write builds a value Change applying ops on top of the log's heads,
// encrypted under the newest epoch this Machine holds and signed by key.
func (s *State) Write(ops []Op, now time.Time, key ed25519.PrivateKey) (change.Change, error) {
	if len(ops) == 0 || len(ops) > 0xffff {
		return change.Change{}, errors.New("a change needs between 1 and 65535 ops")
	}
	if err := validateOps(ops); err != nil {
		return change.Change{}, err
	}
	if !s.CanRead() {
		return change.Change{}, ErrNoKey
	}
	if err := change.Writable(s.floor); err != nil {
		return change.Change{}, err
	}
	var epoch uint32
	for e := range s.keys {
		epoch = max(epoch, e)
	}
	payload, err := encodePayload(hlc.Next(now, s.headClocks()...), ops)
	if err != nil {
		return change.Change{}, err
	}
	k := s.keys[epoch][0]
	for _, c := range s.keys[epoch][1:] {
		if s.origin[c].compare(s.origin[k]) > 0 {
			k = c
		}
	}
	h := change.Header{Format: s.floor, Project: s.project, Config: s.config, Epoch: epoch, Parents: s.Heads}
	return change.NewSealed(h, key, func(header []byte) ([]byte, error) {
		aead, err := chacha20poly1305.NewX(k[:])
		if err != nil {
			return nil, err
		}
		nonce := make([]byte, chacha20poly1305.NonceSizeX, chacha20poly1305.NonceSizeX+len(payload)+aead.Overhead())
		rand.Read(nonce)
		return aead.Seal(nonce, nonce, payload, header), nil
	})
}

func newState() *State {
	return &State{keys: map[uint32][]dataKey{}, values: map[string]string{}, registers: map[string][]Contender{},
		origin: map[dataKey]origin{}, flags: map[string][]int{}, marks: map[write]mark{}, autoFlags: map[int][]string{},
		writes: map[string][]Contender{}, flagged: map[string]map[string]bool{}}
}

// Replay computes cfg's state from cs, the Changes of its log, which must be
// closed under ancestry, as read by the Machine holding identity. proj is
// the Project's current state: it says who created cfg, who has a Grant and
// whose Grant was revoked.
func Replay(proj *project.State, cfg project.Config, cs []change.Change, identity age.Identity) (*State, error) {
	st := newState()
	st.project, st.config, st.floor = proj.ID, cfg.ID, proj.FormatFloor
	for _, c := range cs {
		if h := c.Header(); h.Project != proj.ID || h.Config != cfg.ID {
			return nil, fmt.Errorf("change %s is not in the log of Config %q", c.Hash(), cfg.Name)
		}
	}
	mayWrite := func(c change.Change) bool {
		a := c.Header().Author
		return proj.HasGrant(cfg.ID, a) || cfg.WasRevoked(a)
	}

	// Unwrap every data key this Machine was sent first: value Changes
	// carry their clock inside the ciphertext, and ordering needs it. Only
	// the keys a valid key Change carries are kept, once replay has judged
	// them.
	carried := map[change.Hash][]epochKey{}
	entries := make([]Entry, 0, len(cs))
	for _, c := range cs {
		e := Entry{Change: c}
		h := c.Header()
		if !c.Readable() {
			e.Status, e.Reason = Unreadable, "written by a newer kith"
		} else if h.Epoch == 0 {
			clock, keys, err := openKeys(c, cfg.ID, identity)
			e.Clock = clock
			if err != nil {
				e.Status, e.Reason = Rejected, err.Error()
			} else if (len(h.Parents) == 0 && cfg.Creator.Equal(h.Author)) || (len(h.Parents) > 0 && mayWrite(c)) {
				carried[c.Hash()] = keys
				rot, isRot := rotationEpoch(h)
				for _, k := range keys {
					if !slices.Contains(st.keys[k.epoch], k.key) {
						st.keys[k.epoch] = append(st.keys[k.epoch], k.key)
					}
					if isRot && k.epoch == rot {
						st.origin[k.key] = origin{clock: clock, author: h.Author}
					}
				}
			}
		}
		if rot, ok := rotationEpoch(h); ok {
			st.maxEpoch = max(st.maxEpoch, rot)
		}
		st.maxEpoch = max(st.maxEpoch, h.Epoch)
		entries = append(entries, e)
	}
	for e := range st.keys {
		st.maxEpoch = max(st.maxEpoch, e)
	}
	for i := range entries {
		e := &entries[i]
		if e.Status != 0 || e.Change.Header().Epoch == 0 {
			continue
		}
		candidates := st.keys[e.Change.Header().Epoch]
		if len(candidates) == 0 {
			e.Status, e.Reason = Unverified, "data key for this epoch not held yet"
			continue
		}
		payload, err := openValues(e.Change, candidates)
		if err != nil {
			e.Status, e.Reason = Rejected, err.Error()
			continue
		}
		if e.Clock, e.Ops, err = decodePayload(payload); err != nil {
			e.Status, e.Reason = Rejected, err.Error()
		}
	}

	order, err := dag.Sort(entries, func(e Entry) (change.Change, hlc.Clock) { return e.Change, e.Clock })
	if err != nil {
		return nil, err
	}
	index := make(map[change.Hash]int, len(order))
	rooted := make([]bool, len(order))
	// seen is the highest format among a Change's ancestors.
	seen := make([]uint16, len(order))
	haveGenesis := false
	for i := range order {
		e := &order[i]
		h := e.Change.Header()
		index[e.Change.Hash()] = i
		for _, p := range h.Parents {
			j := index[p]
			rooted[i] = rooted[i] || rooted[j]
			seen[i] = max(seen[i], seen[j], order[j].Change.Header().Format)
		}
		if e.Status == 0 {
			e.Status, e.Reason = check(proj, cfg, order, index, *e, haveGenesis, rooted[i], seen[i])
		}
		if e.Status == Valid && len(h.Parents) == 0 {
			haveGenesis, rooted[i] = true, true
		}
	}
	cutRevoked(proj, cfg, order, index)

	held := map[uint32][]dataKey{}
	for i, e := range order {
		h := e.Change.Header()
		if e.Status != Valid || h.Epoch != 0 {
			continue
		}
		for _, k := range carried[e.Change.Hash()] {
			if !slices.Contains(held[k.epoch], k.key) {
				held[k.epoch] = append(held[k.epoch], k.key)
			}
		}
		_, rot := rotationEpoch(h)
		st.keyChanges = append(st.keyChanges, keyChange{
			at: i, recipients: recipients(h), rotation: rot || len(h.Parents) == 0,
			past: ancestors(order, index, i, 0),
		})
	}
	st.keys = held
	for i, e := range order {
		if e.Status != Valid {
			continue
		}
		if _, rot := rotationEpoch(e.Change.Header()); rot {
			st.flagAll(order, index, i)
		}
		st.merge(order, index, i)
	}
	st.Log = order
	st.Heads = dag.Heads(cs)
	return st, nil
}

// reasonRevoked is why a Change of a revoked Machine is rejected.
const reasonRevoked = "written by a machine after its Grant was revoked"

// cutRevoked rejects the Changes of Machines whose Grant on cfg was revoked
// that the revocation does not have in its causal past (PRD 12.4). The
// revocation is in the Project log, which a Config log cannot see; in the
// Config log, it shows as the rotation a holder writes on seeing it
// (PRD 9.6). So a revoked Machine's Change is rejected when a rotation that
// left it out, written by a Machine with a Grant, has not the Change in its
// causal past: it was written concurrently, or on top of the rotation
// without a Grant again.
func cutRevoked(proj *project.State, cfg project.Config, order []Entry, index map[change.Hash]int) {
	type rotation struct {
		at   int
		past map[int]bool
		to   []ed25519.PublicKey
	}
	var cuts []rotation
	for i, e := range order {
		h := e.Change.Header()
		if _, ok := rotationEpoch(h); ok && e.Status == Valid && proj.HasGrant(cfg.ID, h.Author) {
			cuts = append(cuts, rotation{at: i, past: ancestors(order, index, i, 0), to: recipients(h)})
		}
	}
	if len(cuts) == 0 {
		return
	}
	for i := range order {
		e := &order[i]
		h := e.Change.Header()
		if e.Status != Valid || len(h.Parents) == 0 || !cfg.WasRevoked(h.Author) {
			continue
		}
		granted := proj.HasGrant(cfg.ID, h.Author)
		var past map[int]bool
		for _, k := range cuts {
			if k.past[i] || slices.ContainsFunc(k.to, func(r ed25519.PublicKey) bool { return r.Equal(h.Author) }) {
				continue
			}
			if past == nil {
				past = ancestors(order, index, i, 0)
			}
			if !past[k.at] || !granted {
				e.Status, e.Reason = Rejected, reasonRevoked
				break
			}
		}
	}
}

// RejectedFromRevoked returns the Changes rejected because a Machine wrote
// them after its Grant was revoked: they stay in the log, shown as "N
// Changes rejected from revoked machine" for someone with a Grant to
// reapply by hand (PRD 12.4).
func (s *State) RejectedFromRevoked() []Entry {
	var out []Entry
	for _, e := range s.Log {
		if e.Status == Rejected && e.Reason == reasonRevoked {
			out = append(out, e)
		}
	}
	return out
}

// Flagged returns the keys flagged as needing rotation at their source,
// sorted: by a rotation that had them in its causal past, or by hand. A
// flag lasts until a set or an unflag of the key has it in its causal past
// (PRD 13.1).
func (s *State) Flagged() []string {
	var out []string
	for k, fs := range s.flags {
		if _, ok := s.values[k]; ok && len(fs) > 0 {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// keyChange is a valid key Change of the log.
type keyChange struct {
	at         int
	recipients []ed25519.PublicKey
	// rotation is true for a key Change starting an epoch: the first of
	// the log, or one carrying ExtEpoch.
	rotation bool
	// past holds the positions of its ancestors.
	past map[int]bool
}

func (kc keyChange) lists(m ed25519.PublicKey) bool {
	return slices.ContainsFunc(kc.recipients, func(r ed25519.PublicKey) bool { return r.Equal(m) })
}

// origin is the rotation that made a data key.
type origin struct {
	clock  hlc.Clock
	author ed25519.PublicKey
}

// compare orders origins like concurrent rotations are chosen between: the
// larger HLC, then the larger author key. An unknown origin is smallest.
func (o origin) compare(p origin) int {
	if r := o.clock.Compare(p.clock); r != 0 {
		return r
	}
	return bytes.Compare(o.author, p.author)
}

// check judges a readable Change that decoded cleanly. seen is the highest
// format among its ancestors.
func check(proj *project.State, cfg project.Config, order []Entry, index map[change.Hash]int, e Entry, haveGenesis, rooted bool, seen uint16) (Status, string) {
	h := e.Change.Header()
	for _, p := range h.Parents {
		pe := order[index[p]]
		if pe.Status == Unreadable {
			return Unreadable, "descends from an unreadable change"
		}
		if pe.Clock != (hlc.Clock{}) && e.Clock.Compare(pe.Clock) <= 0 {
			return Rejected, "clock is not after its parents'"
		}
	}
	// A Config log cannot see the Project log's causality, so the raise of
	// the floor is not in any Config Change's past. A Change below the floor
	// counts as written after the raise when it descends from a Change of a
	// higher format: its author had seen the new format in this very log
	// (PRD 14.2). History written before the raise stays valid.
	if h.Format < proj.FormatFloor && seen > h.Format {
		return Rejected, fmt.Sprintf("format %d is below the Project's format floor %d", h.Format, proj.FormatFloor)
	}
	if len(h.Parents) == 0 {
		switch {
		case h.Epoch != 0:
			return Rejected, "the first change of a Config must hold its data key"
		case !cfg.Creator.Equal(h.Author):
			return Rejected, "only the machine that created the Config writes its first change"
		case haveGenesis:
			return Rejected, "the Config already has a first change"
		}
		return Valid, ""
	}
	if !rooted {
		return Rejected, "does not descend from the Config's first change"
	}
	// A revoked Machine's Changes are judged by cutRevoked: those its
	// revocation has in its causal past stay valid.
	if !proj.HasGrant(cfg.ID, h.Author) && !cfg.WasRevoked(h.Author) {
		return Rejected, "author has no Grant on the Config"
	}
	if err := validateOps(e.Ops); err != nil {
		return Rejected, err.Error()
	}
	return Valid, ""
}

// merge adds the ops of order[i], a valid Change, to the registers and
// flags of the keys it touches: each write replaces the writes of its key
// that are in its causal past, and stands beside the concurrent ones; a
// set or an unflag clears the flags of its key in its causal past.
func (st *State) merge(order []Entry, index map[change.Hash]int, i int) {
	e := order[i]
	writes := map[string]Contender{}
	var clears, flags []string
	floor := i
	action, _ := markOf(e.Ops)
	marked := action != ""
	for _, op := range e.Ops {
		w := Contender{Change: e.Change.Hash(), Author: e.Change.Header().Author, Clock: e.Clock, at: i}
		switch op := op.(type) {
		case Set:
			w.Key, w.Value = op.Key, op.Value
			// A rollback or reapply restores a value; it does not say the
			// key was rotated at its source (PRD 13.3).
			if !marked {
				clears = append(clears, op.Key)
			}
		case Unset:
			w.Key, w.Unset = op.Key, true
		case Flag:
			flags = append(flags, op.Key)
			continue
		case Unflag:
			clears = append(clears, op.Key)
			continue
		default:
			continue
		}
		writes[w.Key] = w
		for _, c := range st.registers[w.Key] {
			floor = min(floor, c.at)
		}
	}
	for _, k := range clears {
		for _, f := range st.flags[k] {
			floor = min(floor, f)
		}
	}
	past := ancestors(order, index, i, floor)
	for key, w := range writes {
		var replaced []Contender
		reg := slices.DeleteFunc(st.registers[key], func(c Contender) bool {
			if past[c.at] {
				replaced = append(replaced, c)
			}
			return past[c.at]
		})
		if len(reg) == 0 && disputed(replaced) {
			st.marks[write{i, key}] = mark{resolves: true}
		}
		reg = append(reg, w)
		slices.SortFunc(reg, func(a, b Contender) int { return -a.compare(b) })
		st.registers[key] = reg
		if disputed(reg) {
			for _, c := range reg {
				m := st.marks[write{c.at, key}]
				m.conflict = true
				st.marks[write{c.at, key}] = m
			}
		}
		if reg[0].Unset {
			delete(st.values, key)
		} else {
			st.values[key] = reg[0].Value
		}
		st.writes[key] = append(st.writes[key], w)
	}
	for _, k := range clears {
		st.flags[k] = slices.DeleteFunc(st.flags[k], func(f int) bool { return past[f] })
	}
	if len(flags) > 0 {
		past = ancestors(order, index, i, 0)
		past[i] = true
	}
	for _, k := range flags {
		if !slices.Contains(st.flags[k], i) {
			st.flags[k] = append(st.flags[k], i)
		}
		st.flagLive(order, index, k, past)
	}
}

// flagLive records as flagged the values of key in use as of past, a set
// of positions closed under ancestry: the writes of key in it that no other
// write of key in it has in its causal past.
func (st *State) flagLive(order []Entry, index map[change.Hash]int, key string, past map[int]bool) {
	var in []Contender
	for _, w := range st.writes[key] {
		if past[w.at] {
			in = append(in, w)
		}
	}
	for _, w := range in {
		live := !slices.ContainsFunc(in, func(o Contender) bool {
			return o.at > w.at && ancestors(order, index, o.at, w.at)[w.at]
		})
		if live && !w.Unset {
			st.flag(key, w.Value)
		}
	}
}

func (st *State) flag(key, value string) {
	if st.flagged[key] == nil {
		st.flagged[key] = map[string]bool{}
	}
	st.flagged[key][value] = true
}

// flagAll flags, for order[i], a valid rotation, every key a write in its
// causal past gave a value: a revoked Machine may have read it (PRD 9.6).
func (st *State) flagAll(order []Entry, index map[change.Hash]int, i int) {
	past := ancestors(order, index, i, 0)
	for k, reg := range st.registers {
		if slices.ContainsFunc(reg, func(c Contender) bool { return past[c.at] && !c.Unset }) {
			st.flags[k] = append(st.flags[k], i)
			st.autoFlags[i] = append(st.autoFlags[i], k)
		}
	}
	// The revoked Machine could read every value written before, not only
	// those in use.
	for k, ws := range st.writes {
		for _, w := range ws {
			if past[w.at] && !w.Unset {
				st.flag(k, w.Value)
			}
		}
	}
}

// ancestors returns the positions in order of the ancestors of order[i]
// placed at or after floor; replay order puts every ancestor before its
// descendants, so none before floor can lead to one after it.
func ancestors(order []Entry, index map[change.Hash]int, i, floor int) map[int]bool {
	out := map[int]bool{}
	stack := []int{i}
	for len(stack) > 0 {
		n := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, p := range order[n].Change.Header().Parents {
			if j := index[p]; j >= floor && !out[j] {
				out[j] = true
				stack = append(stack, j)
			}
		}
	}
	return out
}

// Contender is one write of a key, by a valid Change, that no later valid
// write of the key has in its causal past.
type Contender struct {
	Key    string
	Change change.Hash
	Author ed25519.PublicKey
	Clock  hlc.Clock
	// Unset is true when the Change removed the key; Value is then empty.
	Unset bool
	Value string
	// at is the Change's position in replay order.
	at int
}

// compare orders contenders by the tentative winner rule (PRD 12.5): the
// larger HLC, then the larger author key, then the larger hash wins.
func (c Contender) compare(o Contender) int {
	if r := c.Clock.Compare(o.Clock); r != 0 {
		return r
	}
	if r := bytes.Compare(c.Author, o.Author); r != 0 {
		return r
	}
	return bytes.Compare(c.Change[:], o.Change[:])
}

func (c Contender) same(o Contender) bool { return c.Unset == o.Unset && c.Value == o.Value }

// disputed reports whether writes hold more than one value.
func disputed(writes []Contender) bool {
	return slices.ContainsFunc(writes, func(c Contender) bool { return !c.same(writes[0]) })
}

// write names one write of a key: the position of its Change in Log, and
// the key.
type write struct {
	at  int
	key string
}

// mark is what merge saw of a write.
type mark struct {
	// resolves is set on a write that had several values of its key in its
	// causal past, and nothing concurrent: it settled a Conflict.
	resolves bool
	// conflict is set on a write that stood beside a concurrent write of a
	// different value.
	conflict bool
}

// Action is what a Change did to a key, as history shows it (PRD 13.2).
type Action string

const (
	ActionSet      Action = "set"
	ActionUnset    Action = "unset"
	ActionResolve  Action = "resolve"
	ActionFlag     Action = "flag"
	ActionUnflag   Action = "unflag"
	ActionRollback Action = "rollback"
	ActionReapply  Action = "reapply"
)

// markOf returns the action a Change's mark gives its writes, and the
// Changes it names: rollback or reapply, if the Change carries one.
func markOf(ops []Op) (Action, []change.Hash) {
	for _, op := range ops {
		switch op := op.(type) {
		case Rollback:
			return ActionRollback, op.To
		case Reapply:
			return ActionReapply, []change.Hash{op.Of}
		}
	}
	return "", nil
}

// Event is one thing a Change of the log did to a key.
type Event struct {
	Key    string
	Action Action
	// Value is the value set; empty for every other action, and for a
	// resolve that unset the key (Unset is then true).
	Value string
	Unset bool
	// Conflict is set on a write that stood beside a concurrent write of
	// the key with a different value: one branch of a Conflict, settled
	// since or not.
	Conflict bool
	// Rotation is set on a flag a key rotation put on the key (PRD 13.1).
	Rotation bool
	// Source names, for a rollback, the Changes whose values it restores;
	// for a reapply, the rejected Change it writes again (PRD 13.3).
	Source []change.Hash
	// Resolves is set on a write that settled a Conflict: a resolve, or a
	// rollback or reapply that did so too.
	Resolves bool
	// Entry is the Change, valid or rejected.
	Entry Entry
}

// Events returns what the Changes of the log did to their keys, in replay
// order: the ops of valid Changes and of rejected ones that could be
// decrypted, and the flags rotations put on keys. A Change that could not
// be read says nothing of its keys.
func (s *State) Events() []Event {
	var out []Event
	for i, e := range s.Log {
		marked, source := markOf(e.Ops)
		for _, op := range e.Ops {
			ev := Event{Entry: e}
			switch op := op.(type) {
			case Set:
				ev.Key, ev.Action, ev.Value = op.Key, ActionSet, op.Value
			case Unset:
				ev.Key, ev.Action, ev.Unset = op.Key, ActionUnset, true
			case Flag:
				ev.Key, ev.Action = op.Key, ActionFlag
			case Unflag:
				ev.Key, ev.Action = op.Key, ActionUnflag
			default:
				continue
			}
			m := s.marks[write{i, ev.Key}]
			if ev.Action == ActionSet || ev.Action == ActionUnset {
				ev.Resolves = m.resolves
				switch {
				case marked != "":
					ev.Action, ev.Source = marked, source
				case m.resolves:
					ev.Action = ActionResolve
				}
			}
			ev.Conflict = m.conflict && ev.Action != ActionFlag && ev.Action != ActionUnflag
			out = append(out, ev)
		}
		for _, k := range s.autoFlags[i] {
			out = append(out, Event{Key: k, Action: ActionFlag, Rotation: true, Entry: e})
		}
	}
	return out
}

// History returns the Events of key, in replay order.
func (s *State) History(key string) []Event {
	return slices.DeleteFunc(s.Events(), func(e Event) bool { return e.Key != key })
}

// Rotation returns the epoch a key Change starts, if it is a rotation
// (PRD 12.6).
func (e Entry) Rotation() (uint32, bool) { return rotationEpoch(e.Change.Header()) }

// Recipients returns the Machines a key Change says it wraps its data keys
// to.
func (e Entry) Recipients() []ed25519.PublicKey { return recipients(e.Change.Header()) }

// Conflict is a key that concurrent Changes left with different values. It
// lasts until a Change with every contender in its causal past writes the
// key.
type Conflict struct {
	Key string
	// Values are the contenders, the one in use first.
	Values []Contender
}

// Conflicts returns the Config's Conflicts, by key.
func (s *State) Conflicts() []Conflict {
	var out []Conflict
	for key, reg := range s.registers {
		if slices.ContainsFunc(reg[1:], func(c Contender) bool { return !c.same(reg[0]) }) {
			out = append(out, Conflict{Key: key, Values: slices.Clone(reg)})
		}
	}
	slices.SortFunc(out, func(a, b Conflict) int { return strings.Compare(a.Key, b.Key) })
	return out
}

// epochKey is one data key with its epoch.
type epochKey struct {
	epoch uint32
	key   dataKey
}

// sealKeys builds a key Change under h: keys wrapped with age to the
// Machines to, which the ExtRecipients extension lists.
func sealKeys(h change.Header, clock hlc.Clock, keys []epochKey, to []project.Machine, key ed25519.PrivateKey) (change.Change, error) {
	if len(keys) > 0xffff {
		return change.Change{}, errors.New("too many data keys in one change")
	}
	slices.SortFunc(keys, func(a, b epochKey) int {
		if a.epoch != b.epoch {
			return cmp.Compare(a.epoch, b.epoch)
		}
		return bytes.Compare(a.key[:], b.key[:])
	})
	var w writer
	w.raw(h.Config[:])
	w.u16(uint16(len(keys)))
	for _, k := range keys {
		w.u32(k.epoch)
		w.raw(k.key[:])
	}
	var recipients []age.Recipient
	var listed [][]byte
	for _, m := range to {
		r, err := age.ParseX25519Recipient(m.Recipient)
		if err != nil {
			return change.Change{}, fmt.Errorf("machine %q: %w", m.Name, err)
		}
		recipients = append(recipients, r)
		listed = append(listed, m.Key)
	}
	slices.SortFunc(listed, bytes.Compare)
	listed = slices.CompactFunc(listed, bytes.Equal)
	h.Extensions = append(h.Extensions, change.Extension{Type: change.ExtRecipients, Value: bytes.Join(listed, nil)})
	var out bytes.Buffer
	out.Write(encodeClock(clock))
	aw, err := age.Encrypt(&out, recipients...)
	if err != nil {
		return change.Change{}, err
	}
	if _, err := aw.Write(w.b); err != nil {
		return change.Change{}, err
	}
	if err := aw.Close(); err != nil {
		return change.Change{}, err
	}
	return change.New(h, out.Bytes(), key)
}

// recipients returns the Machines a key Change says it is wrapped to; none
// when it carries no well-formed ExtRecipients extension.
func recipients(h change.Header) []ed25519.PublicKey {
	for _, e := range h.Extensions {
		if e.Type != change.ExtRecipients {
			continue
		}
		if len(e.Value)%ed25519.PublicKeySize != 0 {
			return nil
		}
		var out []ed25519.PublicKey
		for v := e.Value; len(v) > 0; v = v[ed25519.PublicKeySize:] {
			out = append(out, ed25519.PublicKey(v[:ed25519.PublicKeySize]))
		}
		return out
	}
	return nil
}

// openKeys reads a key Change: its clock always, its data keys when
// identity is one of its recipients.
func openKeys(c change.Change, cfg change.ConfigID, identity age.Identity) (hlc.Clock, []epochKey, error) {
	r := reader{b: c.Body()}
	clock := decodeClock(&r)
	if r.err != nil {
		return hlc.Clock{}, nil, errors.New("malformed key change")
	}
	ar, err := age.Decrypt(bytes.NewReader(r.b), identity)
	if errors.As(err, new(*age.NoIdentityMatchError)) {
		return clock, nil, nil
	}
	if err != nil {
		return clock, nil, fmt.Errorf("cannot open key change: %v", err)
	}
	plain, err := io.ReadAll(io.LimitReader(ar, 1<<20))
	if err != nil {
		return clock, nil, fmt.Errorf("cannot open key change: %v", err)
	}
	p := reader{b: plain}
	var id change.ConfigID
	copy(id[:], p.bytes(len(id)))
	var keys []epochKey
	n := int(p.u16())
	for i := 0; i < n && p.err == nil; i++ {
		var k epochKey
		k.epoch = p.u32()
		copy(k.key[:], p.bytes(len(k.key)))
		keys = append(keys, k)
	}
	if p.err != nil || len(p.b) != 0 {
		return clock, nil, errors.New("malformed key change")
	}
	if id != cfg {
		return clock, nil, errors.New("key change is for another Config")
	}
	return clock, keys, nil
}

// openValues decrypts a value Change's payload with the first candidate key
// that authenticates it against the Change's header.
func openValues(c change.Change, candidates []dataKey) ([]byte, error) {
	body := c.Body()
	if len(body) < chacha20poly1305.NonceSizeX {
		return nil, errors.New("cannot decrypt: body too short")
	}
	nonce, ct := body[:chacha20poly1305.NonceSizeX], body[chacha20poly1305.NonceSizeX:]
	for _, k := range candidates {
		aead, err := chacha20poly1305.NewX(k[:])
		if err != nil {
			return nil, err
		}
		if plain, err := aead.Open(nil, nonce, ct, c.HeaderBytes()); err == nil {
			return plain, nil
		}
	}
	return nil, errors.New("cannot decrypt with the Config's data key")
}
