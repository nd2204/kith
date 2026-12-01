package cli_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/nd2204/kith/internal/transport"
)

// pair returns alpha, founder of Project app with Environment dev holding
// A=1, running its Agent, and bravo, a Machine of Member bob without any
// Grant; and the Agent's address.
func pair(t *testing.T) (a, b *box, addr string) {
	t.Helper()
	a, b = newBox(t, "alpha"), newBox(t, "bravo")
	a.transport, b.transport = transport.Loopback{}, transport.Loopback{}
	a.mustRun(t, "alice\n", "projects", "create", "app", "--environments", "dev")
	a.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "1")
	admit(t, a, b, "bob", false)
	return a, b, startAgent(t, a)
}

func (b *box) sync(t *testing.T, addr string) {
	t.Helper()
	if code, _, stderr := b.run(t, "sync", "--addr", addr); code != 0 {
		t.Fatalf("%s: sync: exit %d: %s", b.hostname, code, stderr)
	}
}

func TestGrantedMachineReadsAfterSync(t *testing.T) {
	a, b, addr := pair(t)
	code, stdout, stderr := a.run(t, "grants", "add", "bravo", "dev")
	if code != 0 {
		t.Fatalf("grants add: exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "bravo") || !strings.Contains(stdout, "dev") {
		t.Errorf("grants add stdout = %q, want it to name bravo and dev", stdout)
	}
	b.sync(t, addr)
	if got := b.get(t, "dev", "A"); got != "1" {
		t.Errorf("bravo reads A = %q, want 1", got)
	}
}

// trio returns xray, an Admin founding Project app, and hotel and bravo,
// Machines of bob and carol; dev is created by xray but granted to hotel
// only, and holds A=1. xray and hotel run their Agents.
func trio(t *testing.T) (x, h, b *box, xAddr, hAddr string) {
	t.Helper()
	x, h, b = newBox(t, "xray"), newBox(t, "hotel"), newBox(t, "bravo")
	for _, bx := range []*box{x, h, b} {
		bx.transport = transport.Loopback{}
	}
	x.mustRun(t, "alice\n", "projects", "create", "app")
	admit(t, x, h, "bob", false)
	admit(t, x, b, "carol", false)
	x.mustRun(t, "", "environments", "create", "dev", "--grant", "hotel")
	xAddr, hAddr = startAgent(t, x), startAgent(t, h)
	h.sync(t, xAddr)
	h.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "1")
	return x, h, b, xAddr, hAddr
}

func TestAdminWithoutTheConfigGrantsAndAHolderWrapsOnSync(t *testing.T) {
	x, h, b, xAddr, hAddr := trio(t)
	code, _, stderr := x.run(t, "grants", "add", "bravo", "dev")
	if code != 0 {
		t.Fatalf("grants add: exit %d: %s", code, stderr)
	}
	if !strings.Contains(stderr, "grant recorded; key will be wrapped when a machine holding `dev` syncs") {
		t.Errorf("grants add stderr = %q, want the grant-recorded notice", stderr)
	}
	b.sync(t, xAddr)
	if code, _, stderr := b.run(t, "secrets", "get", "-c", "dev", "A"); code == 0 || !strings.Contains(stderr, "not been wrapped") {
		t.Errorf("bravo reads dev before any holder synced: exit %d, stderr %q", code, stderr)
	}

	h.sync(t, xAddr) // hotel sees the Grant and wraps dev's key for bravo
	b.sync(t, hAddr)
	if got := b.get(t, "dev", "A"); got != "1" {
		t.Errorf("bravo reads A = %q, want 1", got)
	}
}

func TestHoldersAgentWrapsWhenTheGrantIsPushedToIt(t *testing.T) {
	x, _, b, _, hAddr := trio(t)
	x.mustRun(t, "", "grants", "add", "bravo", "dev")
	x.sync(t, hAddr) // pushes the Grant to hotel's Agent, which wraps
	b.sync(t, hAddr)
	if got := b.get(t, "dev", "A"); got != "1" {
		t.Errorf("bravo reads A = %q, want 1", got)
	}
}

func TestGrantsAddIsOneChangeAllOrNothing(t *testing.T) {
	a, _, _ := pair(t)
	a.mustRun(t, "", "environments", "create", "staging")
	before := a.mustRun(t, "", "projects", "log")

	code, _, stderr := a.run(t, "grants", "add", "bravo", "dev", "nope", "staging")
	if code == 0 || !strings.Contains(stderr, `unknown config "nope"`) {
		t.Fatalf("grants add with an unknown config: exit %d, stderr %q", code, stderr)
	}
	if after := a.mustRun(t, "", "projects", "log"); after != before {
		t.Errorf("a failed grants add wrote to the Project log:\n%s", after)
	}

	a.mustRun(t, "", "grants", "add", "bravo", "dev", "staging")
	newest := strings.SplitN(a.mustRun(t, "", "projects", "log"), "\n", 2)[0]
	if !strings.HasSuffix(newest, "grant dev to bravo; grant staging to bravo") {
		t.Errorf("newest log line = %q, want both Grants in one Change", newest)
	}
	rows := a.mustRun(t, "", "grants", "list", "--machine", "bravo")
	if !hasRow(rows, "bravo", "bob", "dev") || !hasRow(rows, "bravo", "bob", "staging") {
		t.Errorf("grants list --machine bravo =\n%s", rows)
	}
}

func TestApproveWithSameGrantsAs(t *testing.T) {
	bx := tailnet(t, "alpha", "bravo", "charlie")
	a, b, c := bx[0], bx[1], bx[2]
	a.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "1")
	a.mustRun(t, "", "environments", "create", "staging")
	admit(t, a, b, "bob", false)
	a.mustRun(t, "", "grants", "add", "bravo", "dev")

	fp, done := joinAndWait(t, a, c, invite(t, a))
	code, stdout, stderr := a.run(t, "machines", "approve", fp[:8], "--member", "bob", "--same-grants-as", "bravo", "--yes")
	if code != 0 {
		t.Fatalf("approve: exit %d: %s", code, stderr)
	}
	if !strings.Contains(stdout, "granted dev to charlie") {
		t.Errorf("approve stdout = %q, want the Grant it signed", stdout)
	}
	if j := waitJoined(t, done); j.code != 0 {
		t.Fatalf("join: exit %d: %s", j.code, j.stderr)
	}
	newest := strings.SplitN(a.mustRun(t, "", "projects", "log"), "\n", 2)[0]
	if !strings.HasSuffix(newest, "add machine charlie to bob; grant dev to charlie") {
		t.Errorf("newest log line = %q, want the machine and its Grant in one Change", newest)
	}
	if code, _, stderr := c.run(t, "sync"); code != 0 {
		t.Fatalf("charlie: sync: exit %d: %s", code, stderr)
	}
	if got := c.get(t, "dev", "A"); got != "1" {
		t.Errorf("charlie reads A = %q, want 1", got)
	}
	if code, _, _ := c.run(t, "secrets", "get", "-c", "staging", "A"); code == 0 {
		t.Errorf("charlie reads staging, which bravo has no Grant on")
	}
}

func TestBranchGrantWrapsTheRootKeyToo(t *testing.T) {
	a, b, addr := pair(t)
	a.mustRun(t, "", "configs", "create", "dev_bob")
	a.mustRun(t, "", "secrets", "set", "-c", "dev_bob", "B", "2")
	a.mustRun(t, "", "grants", "add", "bravo", "dev_bob")
	b.sync(t, addr)
	if got := b.get(t, "dev_bob", "A"); got != "1" {
		t.Errorf("bravo reads A inherited from dev = %q, want 1", got)
	}
	if got := b.get(t, "dev_bob", "B"); got != "2" {
		t.Errorf("bravo reads B = %q, want 2", got)
	}
}

func TestGrantsAddSelectors(t *testing.T) {
	a, b, _ := pair(t)
	c := newBox(t, "charlie")
	admit(t, a, c, "carol", false)
	a.mustRun(t, "", "environments", "create", "staging")
	a.mustRun(t, "", "environments", "create", "old")
	a.mustRun(t, "", "configs", "archive", "old")

	// --all is every Config not archived, now.
	a.mustRun(t, "", "grants", "add", "bravo", "--all")
	if rows := a.mustRun(t, "", "grants", "list", "--member", "bob"); !hasRow(rows, "bravo", "bob", "dev") ||
		!hasRow(rows, "bravo", "bob", "staging") || hasRow(rows, "bravo", "bob", "old") {
		t.Errorf("after --all, grants of bob =\n%s", rows)
	}
	// An archived Config may still be granted.
	a.mustRun(t, "", "grants", "add", "--member", "bob", "old")
	// --same-as adds every Grant the other machine has.
	a.mustRun(t, "", "grants", "add", "charlie", "--same-as", "bravo")
	var got []struct{ Machine, Member, Config string }
	if err := json.Unmarshal([]byte(a.mustRun(t, "", "grants", "list", "-c", "old", "--json")), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0].Machine != "alpha" || got[1].Machine != "bravo" || got[2].Machine != "charlie" || got[2].Member != "carol" {
		t.Errorf("grants on old = %+v, want alpha, bravo and charlie", got)
	}

	code, _, stderr := a.run(t, "grants", "add", "charlie", "dev")
	if code == 0 || !strings.Contains(stderr, "already has a Grant on dev") || !strings.Contains(stderr, "nothing to grant") {
		t.Errorf("granting again: exit %d, stderr %q", code, stderr)
	}
	if code, _, stderr := a.run(t, "grants", "add", "charlie"); code == 0 || !strings.Contains(stderr, "--all") {
		t.Errorf("grants add without configs: exit %d, stderr %q", code, stderr)
	}
	if code, _, stderr := b.run(t, "grants", "add", "bravo", "dev"); code == 0 || !strings.Contains(stderr, "Admin") {
		t.Errorf("non-admin grants: exit %d, stderr %q", code, stderr)
	}
}
