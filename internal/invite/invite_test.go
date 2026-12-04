package invite_test

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/invite"
)

var noon = time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

func sample() invite.Code {
	c := invite.Code{Project: change.ProjectID{1, 2, 3}, Host: "alpha.tail1234.ts.net", Port: 5484}
	c.Admin[0], c.Admin[31] = 0xaa, 0xbb
	c.Secret[0] = 0x5e
	return c
}

func TestCodeRoundTrips(t *testing.T) {
	c := sample()
	s := c.String()
	if !strings.HasPrefix(s, "kith_") || strings.ToLower(s) != s {
		t.Errorf("code %q: want lowercase with prefix kith_", s)
	}
	got, err := invite.Parse("  " + s + "\n")
	if err != nil {
		t.Fatal(err)
	}
	if got != c {
		t.Errorf("Parse = %+v, want %+v", got, c)
	}
	if got.Addr() != "alpha.tail1234.ts.net:5484" {
		t.Errorf("Addr = %q", got.Addr())
	}
}

func TestParseRejectsDamagedCodes(t *testing.T) {
	s := sample().String()
	flipped := []byte(s)
	if flipped[20] == 'a' {
		flipped[20] = 'b'
	} else {
		flipped[20] = 'a'
	}
	for name, bad := range map[string]string{
		"empty":      "",
		"no prefix":  strings.TrimPrefix(s, "kith_"),
		"truncated":  s[:len(s)-3],
		"typo":       string(flipped),
		"not base32": "kith_!!!!",
	} {
		if _, err := invite.Parse(bad); err == nil {
			t.Errorf("%s: Parse(%q) succeeded", name, bad)
		}
	}
}

func TestParseRejectsANewerVersion(t *testing.T) {
	s := invite.Encode(2, sample())
	if _, err := invite.Parse(s); !errors.Is(err, invite.ErrNewerVersion) {
		t.Fatalf("Parse(version 2) = %v, want ErrNewerVersion", err)
	}
}

func TestLedgerHonorsTTLAndRevoke(t *testing.T) {
	l := invite.OpenLedger(filepath.Join(t.TempDir(), "invites.json"))
	p, q := change.ProjectID{1}, change.ProjectID{2}
	s1, err := l.Issue(p, time.Hour, noon)
	if err != nil {
		t.Fatal(err)
	}
	s2, _ := l.Issue(p, 2*time.Hour, noon)
	s3, _ := l.Issue(q, 3*time.Hour, noon)

	check := func(p change.ProjectID, s invite.Secret, at time.Time, want bool) {
		t.Helper()
		if _, ok, err := l.Check(p, s, at); err != nil || ok != want {
			t.Errorf("Check(%v, %x, %v) = %v, %v; want %v", p, s[:2], at, ok, err, want)
		}
	}
	check(p, s1, noon.Add(59*time.Minute), true)
	check(p, s1, noon.Add(61*time.Minute), false)
	check(q, s1, noon, false) // a secret is good for its own Project only
	check(p, invite.Secret{}, noon, false)

	n, err := l.Revoke(p, noon.Add(90*time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("Revoke = %d, %v; want the one live Invite", n, err)
	}
	check(p, s2, noon.Add(91*time.Minute), false)
	check(q, s3, noon.Add(91*time.Minute), true)
}

func TestLedgerLiveCountsTheProjectsLiveInvitesAndTheLatestExpiry(t *testing.T) {
	l := invite.OpenLedger(filepath.Join(t.TempDir(), "invites.json"))
	app, other := change.ProjectID{1}, change.ProjectID{2}
	if n, until, err := l.Live(app, noon); err != nil || n != 0 || !until.IsZero() {
		t.Fatalf("empty ledger: Live = %d, %v, %v; want 0 and no time", n, until, err)
	}
	for _, ttl := range []time.Duration{time.Hour, 24 * time.Hour, 30 * time.Minute} {
		if _, err := l.Issue(app, ttl, noon); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := l.Issue(other, 7*24*time.Hour, noon); err != nil {
		t.Fatal(err)
	}
	n, until, err := l.Live(app, noon.Add(45*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	// The 30-minute one has expired; the other Project's is not counted.
	if want := noon.Add(24 * time.Hour); n != 2 || !until.Equal(want) {
		t.Errorf("Live 45m later = %d until %v; want 2 until %v", n, until, want)
	}
}
