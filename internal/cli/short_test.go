package cli

import (
	"testing"

	"github.com/nd2204/kith/internal/change"
)

func TestShortHashGrowsUntilItTellsHashesApart(t *testing.T) {
	hash := func(s string) change.Hash {
		h, err := change.ParseHash(s)
		if err != nil {
			t.Fatal(err)
		}
		return h
	}
	a := hash("a1b2c3d4e5000000000000000000000000000000000000000000000000000000")
	b := hash("a1b2c3d4e6000000000000000000000000000000000000000000000000000000")
	c := hash("ffffffff00000000000000000000000000000000000000000000000000000000")
	if got := newShortener([]change.Hash{a, c}).of(a); got != "a1b2c3d" {
		t.Errorf("short of a beside c = %q, want 7 digits", got)
	}
	if got := newShortener([]change.Hash{a, b, c, a}).of(a); got != "a1b2c3d4e5" {
		t.Errorf("short of a beside b = %q, want the 10 digits that tell them apart", got)
	}
}
