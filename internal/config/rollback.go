package config

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/nd2204/kith/internal/change"
)

// Snapshot is a Config as of a set of the Changes of its log closed under
// ancestry: what rollback restores (PRD 13.3).
type Snapshot struct {
	values map[string]string
	// Heads are the Changes of the set no other Change of it descends
	// from: what a rollback to it names.
	Heads []change.Hash
}

// Get returns the value key had.
func (s Snapshot) Get(key string) (string, bool) {
	v, ok := s.values[key]
	return v, ok
}

// ErrNotValid means a Change cannot be rolled back to: it was rejected, or
// this kith could not read or check it.
var ErrNotValid = errors.New("change is not a valid change of the log")

// At returns the Config as of the causal past of h, h included. h must be a
// valid Change of the log: a rejected one is reapplied instead.
func (s *State) At(h change.Hash) (Snapshot, error) {
	i := slices.IndexFunc(s.Log, func(e Entry) bool { return e.Change.Hash() == h })
	if i < 0 {
		return Snapshot{}, fmt.Errorf("change %s is not in the log", h)
	}
	if e := s.Log[i]; e.Status != Valid {
		return Snapshot{}, fmt.Errorf("%w: change %s is %s", ErrNotValid, h, e.Status)
	}
	in := ancestors(s.Log, s.index(), i, 0)
	in[i] = true
	return s.snapshot(in), nil
}

// AsOf returns the Config as of the valid Changes with an HLC at or before
// t. A Change's HLC is after its parents', so the set is closed under
// ancestry.
func (s *State) AsOf(t time.Time) Snapshot {
	in := map[int]bool{}
	for i, e := range s.Log {
		if e.Status == Valid && !e.Clock.Time().After(t) {
			in[i] = true
		}
	}
	return s.snapshot(in)
}

func (s *State) index() map[change.Hash]int {
	index := make(map[change.Hash]int, len(s.Log))
	for i, e := range s.Log {
		index[e.Change.Hash()] = i
	}
	return index
}

// snapshot merges the valid Changes of the log at the positions in, which
// are closed under ancestry, as if the log held only them.
func (s *State) snapshot(in map[int]bool) Snapshot {
	sub := newState()
	index := s.index()
	parents := map[change.Hash]bool{}
	for i, e := range s.Log {
		if !in[i] || e.Status != Valid {
			continue
		}
		if _, rot := rotationEpoch(e.Change.Header()); rot {
			sub.flagAll(s.Log, index, i)
		}
		sub.merge(s.Log, index, i)
		for _, p := range e.Change.Header().Parents {
			parents[p] = true
		}
	}
	snap := Snapshot{values: sub.values}
	for i, e := range s.Log {
		if in[i] && e.Status == Valid && !parents[e.Change.Hash()] {
			snap.Heads = append(snap.Heads, e.Change.Hash())
		}
	}
	slices.SortFunc(snap.Heads, func(a, b change.Hash) int { return slices.Compare(a[:], b[:]) })
	return snap
}

// Restore is what a rollback or a reapply does to one key.
type Restore struct {
	Key string
	// From is the value in use now; FromUnset when the key has none.
	From      string
	FromUnset bool
	// To is the value written; ToUnset when the key is unset.
	To      string
	ToUnset bool
	// Conflict is set when the key is in Conflict now: the write settles it.
	Conflict bool
	// Flagged is set when To was flagged for rotation before: the Change
	// flags it again (PRD 13.3).
	Flagged bool
}

// Plan is a rollback or a reapply, ready to be written as one Change.
type Plan struct {
	// Mark is the Rollback or Reapply op the Change carries.
	Mark     Op
	Restores []Restore
}

// Ops returns the ops of the Change: the mark, a write of every key, and a
// flag of every key whose value was flagged before.
func (p Plan) Ops() []Op {
	if len(p.Restores) == 0 {
		return nil
	}
	ops := []Op{p.Mark}
	for _, r := range p.Restores {
		if r.ToUnset {
			ops = append(ops, Unset{Key: r.Key})
		} else {
			ops = append(ops, Set{Key: r.Key, Value: r.To})
		}
	}
	for _, r := range p.Restores {
		if r.Flagged {
			ops = append(ops, Flag{Key: r.Key})
		}
	}
	return ops
}

// RollbackTo plans a rollback of keys, or of every key when none is given,
// to the values they have in snap; a key snap does not have is unset. A key
// is left out when it already has its value in snap, unless it is in
// Conflict: a rollback writes every key in Conflict it covers, settling it
// (PRD 13.3).
func (s *State) RollbackTo(snap Snapshot, keys ...string) Plan {
	conflicts := map[string]bool{}
	for _, c := range s.Conflicts() {
		conflicts[c.Key] = true
	}
	if len(keys) == 0 {
		all := map[string]bool{}
		for _, m := range []map[string]string{s.values, snap.values} {
			for k := range m {
				all[k] = true
			}
		}
		maps.Copy(all, conflicts)
		keys = slices.Sorted(maps.Keys(all))
	}
	p := Plan{Mark: Rollback{To: snap.Heads}}
	for _, k := range keys {
		to, ok := snap.values[k]
		if r, ok := s.restore(k, to, !ok, conflicts[k]); ok {
			p.Restores = append(p.Restores, r)
		}
	}
	return p
}

// restore plans writing to (or unsetting key, with unset) and reports
// whether it changes anything: a new value, or a Conflict settled.
func (s *State) restore(key, to string, unset, conflict bool) (Restore, bool) {
	from, has := s.values[key]
	r := Restore{Key: key, From: from, FromUnset: !has, To: to, ToUnset: unset, Conflict: conflict}
	if unset {
		r.To = ""
	}
	if !conflict && r.FromUnset == r.ToUnset && r.From == r.To {
		return Restore{}, false
	}
	r.Flagged = !unset && s.flagged[key][to]
	return r, true
}

// Before returns the value key had before its latest write, as history
// shows it (PRD 13.3): the latest valid write of key, in replay order,
// that gave it another value than the one in use, or unset before its
// first write. The Snapshot holds key only, and names that write's Change,
// or the parents of the first write's.
func (s *State) Before(key string) (Snapshot, error) {
	cur, has := s.values[key]
	ws := s.writes[key]
	for i := len(ws) - 1; i >= 0; i-- {
		w := ws[i]
		if w.Unset == !has && (w.Unset || w.Value == cur) {
			continue
		}
		snap := Snapshot{values: map[string]string{}, Heads: []change.Hash{w.Change}}
		if !w.Unset {
			snap.values[key] = w.Value
		}
		return snap, nil
	}
	// Before its first write, the key was not set.
	if has && len(ws) > 0 {
		first := s.Log[ws[0].at].Change.Header().Parents
		return Snapshot{values: map[string]string{}, Heads: slices.Clone(first)}, nil
	}
	return Snapshot{}, fmt.Errorf("key %s has no earlier value to roll back to", key)
}

// Reapply plans writing again the keys a rejected Change wrote, with the
// values it gave them (PRD 13.3). A key that has that value already, and
// no Conflict, is left out.
func (s *State) Reapply(h change.Hash) (Plan, error) {
	i := slices.IndexFunc(s.Log, func(e Entry) bool { return e.Change.Hash() == h })
	if i < 0 {
		return Plan{}, fmt.Errorf("change %s is not in the log", h)
	}
	e := s.Log[i]
	if e.Status != Rejected {
		return Plan{}, fmt.Errorf("change %s is %s; only a rejected change is reapplied", h, e.Status)
	}
	type value struct {
		v     string
		unset bool
	}
	wrote := map[string]value{}
	for _, op := range e.Ops {
		switch op := op.(type) {
		case Set:
			wrote[op.Key] = value{v: op.Value}
		case Unset:
			wrote[op.Key] = value{unset: true}
		}
	}
	if len(wrote) == 0 {
		return Plan{}, fmt.Errorf("change %s wrote no key this machine can read", h)
	}
	conflicts := map[string]bool{}
	for _, c := range s.Conflicts() {
		conflicts[c.Key] = true
	}
	p := Plan{Mark: Reapply{Of: h}}
	for _, k := range slices.Sorted(maps.Keys(wrote)) {
		if r, ok := s.restore(k, wrote[k].v, wrote[k].unset, conflicts[k]); ok {
			p.Restores = append(p.Restores, r)
		}
	}
	return p, nil
}
