// Package dag orders the Changes of one log (PRD 12.1): parents before
// children, and among Changes that are ready at the same time, the smallest
// (HLC, author key, hash) first. Every log, Project or Config, replays in
// this order.
package dag

import (
	"bytes"
	"fmt"
	"slices"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/hlc"
)

// Sort orders items, each one Change of the same log, causally. key returns
// an item's Change and its HLC (zero when it cannot be read). Duplicates are
// dropped. Sort fails when a Change belongs to another log or names a
// parent that is not among items.
func Sort[T any](items []T, key func(T) (change.Change, hlc.Clock)) ([]T, error) {
	type node struct {
		item  T
		c     change.Change
		clock hlc.Clock
	}
	byHash := make(map[change.Hash]*node, len(items))
	var first change.Header
	for i, it := range items {
		c, clock := key(it)
		h := c.Header()
		if i == 0 {
			first = h
		} else if h.Project != first.Project || h.Config != first.Config {
			return nil, fmt.Errorf("change %s is not in the same log as %s", c.Hash(), first.Project)
		}
		if _, dup := byHash[c.Hash()]; !dup {
			byHash[c.Hash()] = &node{item: it, c: c, clock: clock}
		}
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
	out := make([]T, 0, len(byHash))
	for len(ready) > 0 {
		i := 0
		for j := range ready {
			if less(ready[j], ready[i]) < 0 {
				i = j
			}
		}
		n := ready[i]
		ready = slices.Delete(ready, i, i+1)
		out = append(out, n.item)
		for _, ch := range children[n.c.Hash()] {
			if waiting[ch.c.Hash()]--; waiting[ch.c.Hash()] == 0 {
				ready = append(ready, ch)
			}
		}
	}
	return out, nil
}

// Heads returns the Changes of cs that no other Change in cs names as a
// parent, ascending: the parents of the log's next Change.
func Heads(cs []change.Change) []change.Hash {
	isParent := map[change.Hash]bool{}
	for _, c := range cs {
		for _, p := range c.Header().Parents {
			isParent[p] = true
		}
	}
	var out []change.Hash
	for _, c := range cs {
		if h := c.Hash(); !isParent[h] && !slices.Contains(out, h) {
			out = append(out, h)
		}
	}
	slices.SortFunc(out, func(a, b change.Hash) int { return bytes.Compare(a[:], b[:]) })
	return out
}
