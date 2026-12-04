package cli_test

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/transport"
)

// tailnet returns boxes on one loopback "tailnet", the first running its
// Agent with Project app founded by alice and a dev Config.
func tailnet(t *testing.T, hosts ...string) []*box {
	t.Helper()
	var out []*box
	for _, h := range hosts {
		b := newBox(t, h)
		b.transport = transport.Loopback{}
		out = append(out, b)
	}
	out[0].mustRun(t, "alice\n", "projects", "create", "app", "--environments", "dev")
	startAgent(t, out[0])
	return out
}

func invite(t *testing.T, admin *box, args ...string) string {
	t.Helper()
	code, stdout, stderr := admin.run(t, append([]string{"invite"}, args...)...)
	if code != 0 {
		t.Fatalf("invite: exit %d: %s", code, stderr)
	}
	return strings.TrimSpace(stdout)
}

type joined struct {
	code           int
	stdout, stderr string
}

// joinAsync runs `kith join code` on b until it returns or the test ends.
func joinAsync(t *testing.T, b *box, code string) <-chan joined {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	j := *b
	j.ctx = ctx
	done := make(chan joined, 1)
	go func() {
		c, out, errs := j.run(t, "join", code)
		done <- joined{c, out, errs}
	}()
	return done
}

func waitJoined(t *testing.T, done <-chan joined) joined {
	t.Helper()
	select {
	case j := <-done:
		return j
	case <-time.After(10 * time.Second):
		t.Fatal("join never returned")
	}
	return joined{}
}

type pendingJSON struct {
	Fingerprint string `json:"fingerprint"`
	Name        string `json:"requested_name"`
}

// joinAndWait initializes b, starts `kith join code` on it, and waits
// until admin's Agent holds its request. It returns b's fingerprint.
func joinAndWait(t *testing.T, admin, b *box, code string) (string, <-chan joined) {
	t.Helper()
	fp := fingerprintOf(t, b)
	done := joinAsync(t, b, code)
	for range 500 {
		out := admin.mustRun(t, "", "machines", "pending", "--json")
		var ps []pendingJSON
		if err := json.Unmarshal([]byte(out), &ps); err != nil {
			t.Fatalf("pending --json: %v\n%s", err, out)
		}
		for _, p := range ps {
			if p.Fingerprint == fp {
				return fp, done
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("no join request from %s reached the Agent", b.hostname)
	return "", nil
}

// fingerprintOf initializes b if needed and returns its fingerprint.
func fingerprintOf(t *testing.T, b *box) string {
	t.Helper()
	m := fingerprintLine.FindStringSubmatch(b.mustRun(t, "", "init"))
	if m == nil {
		t.Fatal("init printed no fingerprint")
	}
	return m[1]
}

func names(t *testing.T, b *box, args ...string) map[string]string {
	t.Helper()
	out := b.mustRun(t, "", args...)
	rows := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n")[1:] {
		f := strings.Fields(line)
		rows[f[0]] = line
	}
	return rows
}

func TestInviteJoinApprove(t *testing.T) {
	bx := tailnet(t, "alpha", "bravo")
	a, b := bx[0], bx[1]
	code, stdout, stderr := a.run(t, "invite")
	if code != 0 || !strings.HasPrefix(stdout, "kith_") {
		t.Fatalf("invite: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if strings.Contains(stderr, "not running") {
		t.Errorf("invite warned the Agent is down while it runs: %q", stderr)
	}
	fp, done := joinAndWait(t, a, b, strings.TrimSpace(stdout))

	pending := a.mustRun(t, "", "machines", "pending")
	if !strings.Contains(pending, "FINGERPRINT") || !strings.Contains(pending, fp[:16]) || !strings.Contains(pending, "bravo") {
		t.Errorf("machines pending = %q, want bravo's request", pending)
	}
	// The request is named by fingerprint only, never by the name it gave.
	if code, _, stderr := a.run(t, "machines", "approve", "bravo", "--member", "bob", "--yes"); code == 0 || !strings.Contains(stderr, "fingerprint") {
		t.Fatalf("approve by requested name: exit %d, stderr %q", code, stderr)
	}
	code, stdout, stderr = a.runIn(t, "y\ny\n", "machines", "approve", fp[:8], "--member", "bob")
	if code != 0 {
		t.Fatalf("approve: exit %d: %s", code, stderr)
	}
	for _, want := range []string{fp, "Create new Member", "Approve"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("approve stderr lacks %q: %q", want, stderr)
		}
	}
	if !strings.Contains(stdout, "bravo") {
		t.Errorf("approve stdout = %q", stdout)
	}

	j := waitJoined(t, done)
	if j.code != 0 || !strings.Contains(j.stdout, "joined project app as machine bravo") {
		t.Fatalf("join: exit %d, stdout %q, stderr %q", j.code, j.stdout, j.stderr)
	}
	if !strings.Contains(j.stderr, fp) {
		t.Errorf("join did not print its fingerprint: %q", j.stderr)
	}
	if ok, _ := b.service.Installed(); !ok {
		t.Errorf("join did not install the Agent, which it offers by default: %q", j.stderr)
	}
	if strings.Contains(j.stderr, "not synced") {
		t.Errorf("join without an Agent said %q; it offers the Agent instead", j.stderr)
	}
	for _, bx := range []*box{a, b} {
		rows := names(t, bx, "machines", "list")
		if !strings.Contains(rows["bravo"], "bob") || !strings.Contains(rows["alpha"], "alice") {
			t.Errorf("%s: machines list = %v, want alpha of alice and bravo of bob", bx.hostname, rows)
		}
	}
	if !strings.Contains(names(t, b, "machines", "list")["alpha"], "online") {
		t.Errorf("bravo does not see alpha online right after syncing with it")
	}
	members := names(t, a, "members", "list")
	if !strings.Contains(members["alice"], "admin") || strings.Contains(members["bob"], "admin") {
		t.Errorf("members list = %v", members)
	}
	if code, _, stderr := b.run(t, "secrets", "get", "FOO", "-c", "dev"); code == 0 || !strings.Contains(stderr, "no Grant") {
		t.Errorf("secrets get on the new machine: exit %d, stderr %q", code, stderr)
	}
	if out := a.mustRun(t, "", "machines", "pending", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("request still pending after approval: %s", out)
	}
}

// An Agent already running on the new computer (say, it is a Machine of
// another Project) synced before it held this Project: join nudges it, so
// it syncs with the Admin's machine at once and tells it where it is.
func TestJoinNudgesAnAgentAlreadyRunning(t *testing.T) {
	bx := tailnet(t, "alpha", "bravo")
	a, b := bx[0], bx[1]
	b.mustRun(t, "", "init")
	startAgent(t, b)
	fp, done := joinAndWait(t, a, b, invite(t, a))
	a.mustRun(t, "", "machines", "approve", fp, "--member", "bob", "--yes")
	j := waitJoined(t, done)
	if j.code != 0 {
		t.Fatalf("join: exit %d, stderr %q", j.code, j.stderr)
	}
	if strings.Contains(j.stderr, "not synced") {
		t.Errorf("join stderr = %q; the Agent is running", j.stderr)
	}

	a.mustRun(t, "", "grants", "add", "bravo", "dev")
	a.mustRun(t, "", "secrets", "set", "-c", "dev", "FRESH", "from-alpha")
	// Both Agents sync every 5 minutes: only the nudge gets FRESH there now.
	deadline := time.Now().Add(5 * time.Second)
	for {
		code, stdout, _ := b.run(t, "secrets", "get", "-c", "dev", "FRESH")
		if code == 0 && stdout == "from-alpha" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("bravo still lacks FRESH 5s after alpha wrote it: exit %d, %q", code, stdout)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestJoinWithExpiredOrRevokedInviteIsRefused(t *testing.T) {
	bx := tailnet(t, "alpha", "bravo")
	a, b := bx[0], bx[1]
	short := invite(t, a, "--ttl", "1ms")
	time.Sleep(20 * time.Millisecond)
	if code, _, stderr := b.run(t, "join", short); code == 0 || !strings.Contains(stderr, "expired or was revoked") {
		t.Fatalf("join with expired invite: exit %d, stderr %q", code, stderr)
	}

	code := invite(t, a)
	if out := a.mustRun(t, "", "invite", "--revoke"); !strings.Contains(out, "revoked 1 invite") {
		t.Fatalf("invite --revoke = %q", out)
	}
	if code, _, stderr := b.run(t, "join", code); code == 0 || !strings.Contains(stderr, "expired or was revoked") {
		t.Fatalf("join with revoked invite: exit %d, stderr %q", code, stderr)
	}
}

func TestDenyDropsTheRequestAndWritesNothing(t *testing.T) {
	bx := tailnet(t, "alpha", "bravo")
	a, b := bx[0], bx[1]
	before := a.mustRun(t, "", "projects", "log", "--json")
	fp, done := joinAndWait(t, a, b, invite(t, a))
	a.mustRun(t, "", "machines", "deny", fp[:12])

	j := waitJoined(t, done)
	if j.code == 0 || !strings.Contains(j.stderr, "denied") {
		t.Fatalf("join after deny: exit %d, stderr %q", j.code, j.stderr)
	}
	if after := a.mustRun(t, "", "projects", "log", "--json"); after != before {
		t.Error("deny wrote to the Project log")
	}
	if out := a.mustRun(t, "", "machines", "pending", "--json"); strings.TrimSpace(out) != "[]" {
		t.Errorf("request still pending after deny: %s", out)
	}
}

func TestApproveGuardsMemberAndName(t *testing.T) {
	bx := tailnet(t, "alpha", "carol", "alpha")
	a, c, twin := bx[0], bx[1], bx[2]
	admit(t, a, c, "carol", true)
	code := invite(t, a)
	fp, done := joinAndWait(t, a, twin, code)

	// alpha may not vouch for a new machine of its own Member.
	code2, _, stderr := a.run(t, "machines", "approve", fp, "--member", "alice", "--yes")
	if code2 == 0 || !strings.Contains(stderr, "own Member") || !strings.Contains(stderr, "kith recover") {
		t.Fatalf("approve into own member: exit %d, stderr %q", code2, stderr)
	}
	// The requested name is taken: --name is required.
	code2, _, stderr = a.run(t, "machines", "approve", fp, "--member", "carol", "--yes")
	if code2 == 0 || !strings.Contains(stderr, "--name") {
		t.Fatalf("approve with a taken name: exit %d, stderr %q", code2, stderr)
	}
	code2, _, stderr = a.run(t, "machines", "approve", fp, "--member", "carol", "--name", "alpha-2", "--yes")
	if code2 != 0 {
		t.Fatalf("approve: exit %d: %s", code2, stderr)
	}
	if !strings.Contains(stderr, "Admin") {
		t.Errorf("approving into an Admin Member gave no warning: %q", stderr)
	}
	if j := waitJoined(t, done); j.code != 0 || !strings.Contains(j.stdout, "as machine alpha-2") {
		t.Fatalf("join: exit %d, stdout %q, stderr %q", j.code, j.stdout, j.stderr)
	}
}

func TestMachinesPendingNeedsTheAgent(t *testing.T) {
	a := newBox(t, "alpha")
	// Not the real tailnet: whether this computer runs tailscaled must not
	// matter, and tailscaled's own "not running?" hint must not pass for
	// kith's warning.
	a.transport = transport.Loopback{}
	a.mustRun(t, "alice\n", "projects", "create", "app")
	if code, _, stderr := a.run(t, "machines", "pending"); code == 0 || !strings.Contains(stderr, "kith agent") {
		t.Fatalf("pending without an Agent: exit %d, stderr %q", code, stderr)
	}
	code, _, stderr := a.run(t, "invite")
	if code != 0 || !strings.Contains(stderr, "the Agent is not running") {
		t.Errorf("invite without an Agent: exit %d, want 0 with a warning; stderr %q", code, stderr)
	}
}
