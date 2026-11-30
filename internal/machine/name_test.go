package machine_test

import (
	"testing"

	"github.com/nd2204/kith/internal/machine"
)

func TestSlugify(t *testing.T) {
	for host, want := range map[string]string{
		"Alice's MacBook":          "alices-macbook",
		"Alices-MacBook-Pro.local": "alices-macbook-pro",
		"build01.corp.example.com": "build01",
		"Dương’s Mac":              "duongs-mac",
		"MÁY-CỦA-TÔI":              "may-cua-toi",
		"  --Weird__Host--  ":      "weird-host",
		"":                         "machine",
		"東京":                       "machine",
		"192.168.1.11":             "machine",
		"fe80::1":                  "machine",
	} {
		if got := machine.Slugify(host); got != want {
			t.Errorf("Slugify(%q) = %q, want %q", host, got, want)
		}
		if err := machine.ValidateName(machine.Slugify(host)); err != nil {
			t.Errorf("Slugify(%q) is not a valid name: %v", host, err)
		}
	}
}
