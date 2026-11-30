package hlc_test

import (
	"testing"
	"time"

	"github.com/nd2204/kith/internal/hlc"
)

var noon = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

func TestNextWithoutParentsIsTheClock(t *testing.T) {
	got := hlc.Next(noon)
	want := hlc.Clock{Wall: uint64(noon.UnixMilli())}
	if got != want {
		t.Errorf("Next = %+v, want %+v", got, want)
	}
}

func TestNextIsAfterEveryParentWhenTheClockLags(t *testing.T) {
	ahead := hlc.Clock{Wall: uint64(noon.Add(time.Hour).UnixMilli()), Logical: 4}
	behind := hlc.Clock{Wall: uint64(noon.UnixMilli()), Logical: 9}
	got := hlc.Next(noon, behind, ahead)
	want := hlc.Clock{Wall: ahead.Wall, Logical: 5}
	if got != want {
		t.Errorf("Next = %+v, want %+v", got, want)
	}
}

func TestNextResetsLogicalWhenTheClockMovesOn(t *testing.T) {
	parent := hlc.Clock{Wall: uint64(noon.UnixMilli()), Logical: 7}
	got := hlc.Next(noon.Add(time.Second), parent)
	want := hlc.Clock{Wall: uint64(noon.Add(time.Second).UnixMilli())}
	if got != want {
		t.Errorf("Next = %+v, want %+v", got, want)
	}
}

func TestCompareOrdersByWallThenLogical(t *testing.T) {
	a := hlc.Clock{Wall: 10, Logical: 5}
	b := hlc.Clock{Wall: 11, Logical: 0}
	c := hlc.Clock{Wall: 11, Logical: 1}
	if a.Compare(b) >= 0 || b.Compare(c) >= 0 || c.Compare(a) <= 0 || b.Compare(b) != 0 {
		t.Errorf("Compare does not order %v < %v < %v", a, b, c)
	}
}

func TestTimeIsTheWallClock(t *testing.T) {
	if got := (hlc.Clock{Wall: uint64(noon.UnixMilli()), Logical: 3}).Time(); !got.Equal(noon) {
		t.Errorf("Time = %v, want %v", got, noon)
	}
}
