// Package hlc is the hybrid logical clock every Change carries in its
// payload (PRD 12.1). Causality comes from the DAG; the clock only orders
// Changes that are concurrent, and it rises along every causal path.
//
// A Clock is wall-clock milliseconds since the Unix epoch plus a logical
// counter. Payloads encode it as wall u64 ‖ logical u32, big-endian.
package hlc

import (
	"cmp"
	"time"
)

// Clock is one hybrid logical clock reading.
type Clock struct {
	// Wall is milliseconds since the Unix epoch.
	Wall uint64
	// Logical breaks ties between readings with the same Wall.
	Logical uint32
}

// Next is the clock of a new Change written at now on top of parents: later
// than every parent, and equal to now when the local clock is ahead of them.
func Next(now time.Time, parents ...Clock) Clock {
	out := Clock{Wall: uint64(max(now.UnixMilli(), 0))}
	for _, p := range parents {
		switch {
		case p.Wall > out.Wall:
			out = Clock{Wall: p.Wall, Logical: p.Logical + 1}
		case p.Wall == out.Wall && p.Logical >= out.Logical:
			out.Logical = p.Logical + 1
		}
	}
	return out
}

// Compare returns -1, 0 or +1 as c is before, equal to or after o.
func (c Clock) Compare(o Clock) int {
	if r := cmp.Compare(c.Wall, o.Wall); r != 0 {
		return r
	}
	return cmp.Compare(c.Logical, o.Logical)
}

// Time is the wall-clock part as a time.Time.
func (c Clock) Time() time.Time { return time.UnixMilli(int64(c.Wall)).UTC() }
