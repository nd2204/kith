package project_test

import (
	"strings"
	"testing"

	"github.com/nd2204/kith/internal/project"
)

func TestRaisingTheFloorRejectsOldFormatChangesThatSawIt(t *testing.T) {
	a, b := newBox(t), newBox(t)
	genesis := a.create(t, "vet45", "a")
	id := genesis.Header().Project
	raise := a.write(t, id, []project.Op{project.RaiseFormatFloor{Floor: 2}}, genesis)
	bob := project.MemberID{0xb0}
	// Written at format 1 after seeing the raise: only a broken kith does this.
	after := a.write(t, id, []project.Op{project.AddMember{ID: bob, Name: "bob"}}, raise)
	// Written at format 1 without having seen it: still valid.
	carol := project.MemberID{0xca}
	concurrent := a.write(t, id, []project.Op{
		project.AddMember{ID: carol, Name: "carol"},
		project.AddMachine{Key: b.public(), Recipient: b.recipient, Name: "b", Member: carol},
	}, genesis)

	st := replay(t, genesis, raise, after, concurrent)
	if s := statusOf(t, st, raise); s != project.Valid {
		t.Fatalf("raise: status %v", s)
	}
	if st.FormatFloor != 2 {
		t.Errorf("FormatFloor = %d, want 2", st.FormatFloor)
	}
	for _, e := range st.Log {
		if e.Change.Hash() == after.Hash() && (e.Status != project.Rejected || !strings.Contains(e.Reason, "format floor")) {
			t.Errorf("change below the floor after the raise: %v (%s), want rejected", e.Status, e.Reason)
		}
	}
	if s := statusOf(t, st, concurrent); s != project.Valid {
		t.Errorf("change concurrent with the raise: status %v, want valid", s)
	}
	if names := memberNames(st); len(names) != 2 || !names["alice"] {
		t.Errorf("members = %v, want alice and carol", names)
	}
}

func TestConcurrentRaisesTakeTheHigherFloor(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "a")
	id := genesis.Header().Project
	// The higher raise has the earlier clock, so it replays first.
	toThree := a.write(t, id, []project.Op{project.RaiseFormatFloor{Floor: 3}}, genesis)
	toTwo := a.write(t, id, []project.Op{project.RaiseFormatFloor{Floor: 2}}, genesis)

	st := replay(t, genesis, toTwo, toThree)
	if statusOf(t, st, toThree) != project.Valid || statusOf(t, st, toTwo) != project.Valid {
		t.Errorf("statuses = %v, %v; want both valid", statusOf(t, st, toThree), statusOf(t, st, toTwo))
	}
	if st.FormatFloor != 3 {
		t.Errorf("FormatFloor = %d, want 3", st.FormatFloor)
	}
}

func TestTheFloorOnlyRises(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "a")
	same := a.write(t, genesis.Header().Project, []project.Op{project.RaiseFormatFloor{Floor: 1}}, genesis)

	st := replay(t, genesis, same)
	if s := statusOf(t, st, same); s != project.Rejected {
		t.Errorf("raise to the current floor: status %v, want rejected", s)
	}
}
