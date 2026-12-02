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
//	str           = len u16 | UTF-8 bytes
package config

import (
	"bytes"
	"cmp"
	"crypto/ed25519"
	"crypto/rand"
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

func (Set) isOp()   {}
func (Unset) isOp() {}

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
// on a Branch config of it) but to which no valid key Change of the log is
// wrapped yet: the Machines a holder of cfg should wrap its data keys to
// (PRD 9.4). A key Change listing no recipients (written before
// ExtRecipients) counts for nobody, so its recipients are wrapped to again.
func (s *State) Missing(proj *project.State, cfg project.Config) []project.Machine {
	var out []project.Machine
	for _, m := range proj.Machines {
		if proj.CanRead(cfg.ID, m.Key) && !s.wrapped[string(m.Key)] {
			out = append(out, m)
		}
	}
	return out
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
	// wrapped holds, by Ed25519 key as a string, the Machines that a valid
	// key Change lists as its recipients.
	wrapped map[string]bool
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
	for _, op := range ops {
		if err := validateOp(op); err != nil {
			return change.Change{}, err
		}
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

// Replay computes cfg's state from cs, the Changes of its log, which must be
// closed under ancestry, as read by the Machine holding identity. proj is
// the Project's current state: it says who created cfg and who has a Grant.
func Replay(proj *project.State, cfg project.Config, cs []change.Change, identity age.Identity) (*State, error) {
	st := &State{project: proj.ID, config: cfg.ID, floor: proj.FormatFloor, keys: map[uint32][]dataKey{}, values: map[string]string{}, registers: map[string][]Contender{}, wrapped: map[string]bool{}}
	for _, c := range cs {
		if h := c.Header(); h.Project != proj.ID || h.Config != cfg.ID {
			return nil, fmt.Errorf("change %s is not in the log of Config %q", c.Hash(), cfg.Name)
		}
	}
	granted := func(c change.Change) bool { return proj.HasGrant(cfg.ID, c.Header().Author) }

	// Unwrap every data key this Machine was sent first: value Changes
	// carry their clock inside the ciphertext, and ordering needs it.
	entries := make([]Entry, 0, len(cs))
	for _, c := range cs {
		e := Entry{Change: c}
		if !c.Readable() {
			e.Status, e.Reason = Unreadable, "written by a newer kith"
		} else if c.Header().Epoch == 0 {
			clock, keys, err := openKeys(c, cfg.ID, identity)
			e.Clock = clock
			switch {
			case err != nil:
				e.Status, e.Reason = Rejected, err.Error()
			case len(c.Header().Parents) == 0 && cfg.Creator.Equal(c.Header().Author),
				len(c.Header().Parents) > 0 && granted(c):
				for _, k := range keys {
					if !slices.Contains(st.keys[k.epoch], k.key) {
						st.keys[k.epoch] = append(st.keys[k.epoch], k.key)
					}
				}
			}
		}
		entries = append(entries, e)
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
		if e.Status == Valid {
			if len(h.Parents) == 0 {
				haveGenesis, rooted[i] = true, true
			}
			if h.Epoch == 0 {
				for _, r := range recipients(h) {
					st.wrapped[string(r)] = true
				}
			}
			st.merge(order, index, i)
		}
	}
	st.Log = order
	st.Heads = dag.Heads(cs)
	return st, nil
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
	if !proj.HasGrant(cfg.ID, h.Author) {
		return Rejected, "author has no Grant on the Config"
	}
	for _, op := range e.Ops {
		if err := validateOp(op); err != nil {
			return Rejected, err.Error()
		}
	}
	return Valid, ""
}

// merge adds the writes of order[i], a valid Change, to the registers of
// the keys it touches: each write replaces the writes of its key that are
// in its causal past, and stands beside the concurrent ones.
func (st *State) merge(order []Entry, index map[change.Hash]int, i int) {
	e := order[i]
	writes := map[string]Contender{}
	floor := i
	for _, op := range e.Ops {
		w := Contender{Change: e.Change.Hash(), Author: e.Change.Header().Author, Clock: e.Clock, at: i}
		switch op := op.(type) {
		case Set:
			w.Key, w.Value = op.Key, op.Value
		case Unset:
			w.Key, w.Unset = op.Key, true
		}
		writes[w.Key] = w
		for _, c := range st.registers[w.Key] {
			floor = min(floor, c.at)
		}
	}
	past := ancestors(order, index, i, floor)
	for key, w := range writes {
		reg := slices.DeleteFunc(st.registers[key], func(c Contender) bool { return past[c.at] })
		reg = append(reg, w)
		slices.SortFunc(reg, func(a, b Contender) int { return -a.compare(b) })
		st.registers[key] = reg
		if reg[0].Unset {
			delete(st.values, key)
		} else {
			st.values[key] = reg[0].Value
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
