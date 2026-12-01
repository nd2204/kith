package update_test

import (
	"testing"

	"github.com/nd2204/kith/internal/update"
)

func TestNewer(t *testing.T) {
	cases := []struct {
		a, b string
		want bool
	}{
		{"v0.2.0", "v0.1.0", true},
		{"v0.1.0", "v0.2.0", false},
		{"v0.1.0", "v0.1.0", false},
		{"v1.0.0", "v0.99.99", true},
		{"v0.10.0", "v0.9.0", true},
		{"v0.1.0", "v0.1.0-rc.9", true},
		{"v0.1.0-rc.2", "v0.1.0-rc.1", true},
		{"v0.1.0-rc.10", "v0.1.0-rc.9", true},
		{"v0.1.0-rc.1", "v0.1.0", false},
		{"v0.1.1-rc.1", "v0.1.0", true},
		{"v0.2.0", "dev", false},
		{"dev", "v0.1.0", false},
		{"", "v0.1.0", false},
		{"v0.2.0-beta.1", "v0.1.0", false},
		{"v0.02.0", "v0.1.0", false},
	}
	for _, c := range cases {
		if got := update.Newer(c.a, c.b); got != c.want {
			t.Errorf("Newer(%q, %q) = %v, want %v", c.a, c.b, got, c.want)
		}
	}
}
