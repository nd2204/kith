package cli_test

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/cli"
	invitecode "github.com/nd2204/kith/internal/invite"
	"github.com/nd2204/kith/internal/tui"
)

// freshBackend is the TUI's Backend on b, which may know no Project yet.
func freshBackend(b *box) tui.Backend {
	return cli.NewTUIBackend(b.cliEnv(strings.NewReader(""), io.Discard, io.Discard))
}

// addrOf is the Agent an Invite code names.
func addrOf(t *testing.T, code string) string {
	t.Helper()
	c, err := invitecode.Parse(code)
	if err != nil {
		t.Fatal(err)
	}
	return c.Addr()
}

// world loads what the TUI of b shows.
func world(t *testing.T, be tui.Backend) tui.World {
	t.Helper()
	w, err := be.Load()
	if err != nil {
		t.Fatal(err)
	}
	return w
}

// joinFromTUI tries be's join with code until the Admin's answer, or fails
// the test after a while; approve runs once the request is filed.
func joinFromTUI(t *testing.T, be tui.Backend, code string, approve func(fp string)) tui.JoinState {
	t.Helper()
	ctx := context.Background()
	st, err := be.Join(ctx, code)
	if err != nil {
		t.Fatalf("join from the TUI: %v", err)
	}
	if st.Approved {
		t.Fatal("approved before the Admin was asked")
	}
	approve(st.Fingerprint)
	for range 100 {
		st, err = be.Join(ctx, code)
		if err != nil {
			t.Fatalf("join from the TUI, waiting: %v", err)
		}
		if st.Approved {
			return st
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("never approved")
	return st
}

func TestTUIInvitesAndRevokesAsInviteDoes(t *testing.T) {
	bx := tailnet(t, "alpha", "bravo")
	a, b := bx[0], bx[1]
	admin, _ := a.tuiBackend(t)
	w := world(t, admin)
	app := w.Projects[0]
	if w.AgentDown || app.Invites.Count != 0 {
		t.Fatalf("AgentDown = %v, live invites %d; want the Agent up and none", w.AgentDown, app.Invites.Count)
	}

	inv, notes, err := admin.Invite(app.ID, time.Hour)
	if err != nil {
		t.Fatalf("Invite: %v (%q)", err, notes)
	}
	if got, want := addrOf(t, inv.Code), addrOf(t, invite(t, a)); got != want {
		t.Errorf("the code names %s, want alpha's Agent at %s as `kith invite` does", got, want)
	}
	if d := time.Until(inv.Until); d < 59*time.Minute || d > time.Hour {
		t.Errorf("valid until %v, want an hour from now", inv.Until)
	}
	// The TUI's for an hour, and `kith invite`'s for a day.
	if li := world(t, admin).Projects[0].Invites; li.Count != 2 || li.Until.Before(inv.Until.Add(22*time.Hour)) {
		t.Errorf("live invites %+v, want 2, the last a day from now", li)
	}

	// bravo joins with it; a Member, it may not invite.
	newcomer := freshBackend(b)
	st := joinFromTUI(t, newcomer, inv.Code, func(fp string) {
		a.mustRun(t, "", "machines", "approve", fp[:16], "--member", "bob", "--yes")
	})
	if st.Slug != "app" {
		t.Fatalf("joined %q", st.Slug)
	}
	if _, _, err := newcomer.Invite(app.ID, time.Hour); err == nil || !strings.Contains(err.Error(), "Admin") {
		t.Errorf("Invite by a Member = %v, want refused for not being an Admin", err)
	}

	n, _, err := admin.RevokeInvites(app.ID)
	if err != nil || n != 2 {
		t.Fatalf("RevokeInvites = %d, %v; want both live Invites", n, err)
	}
	if li := world(t, admin).Projects[0].Invites; li.Count != 0 {
		t.Errorf("live invites after revoking: %+v", li)
	}
}

func TestTUIJoinsAsJoinDoesAndInstallsTheAgent(t *testing.T) {
	bx := tailnet(t, "alpha", "bravo")
	a, b := bx[0], bx[1]
	code := invite(t, a)
	be := freshBackend(b)
	if w := world(t, be); len(w.Projects) != 0 {
		t.Fatalf("bravo knows %d Projects before joining", len(w.Projects))
	}

	st := joinFromTUI(t, be, code, func(fp string) {
		a.mustRun(t, "", "machines", "approve", fp[:16], "--member", "bob", "--yes")
	})
	if st.Admin != addrOf(t, code) || st.Name != "bravo" || len(st.Fingerprint) != 64 {
		t.Errorf("join state %+v: want alpha's Agent, this machine bravo, its fingerprint", st)
	}
	if st.Slug != "app" || st.Machine != "bravo" || st.Member != "bob" || st.Agent {
		t.Errorf("approved as %+v; want app, bravo, bob, no Agent yet", st)
	}
	w := world(t, be)
	if len(w.Projects) != 1 || w.Projects[0].ID != st.Project {
		t.Fatalf("after joining the TUI loads %+v, want Project %s", w.Projects, st.Project)
	}
	if !strings.Contains(a.mustRun(t, "", "machines", "list"), "bravo") {
		t.Error("alpha does not list bravo")
	}

	if _, err := be.InstallAgent(); err != nil {
		t.Fatal(err)
	}
	if ok, _ := b.service.Installed(); !ok {
		t.Error("InstallAgent installed no Agent")
	}
}

func TestTUIJoinRefusesADamagedOrRevokedCode(t *testing.T) {
	bx := tailnet(t, "alpha", "bravo")
	a, b := bx[0], bx[1]
	code := invite(t, a)
	be := freshBackend(b)
	if _, err := be.Join(context.Background(), code[:len(code)-4]); err == nil {
		t.Error("joined with a damaged code")
	}
	a.mustRun(t, "", "invite", "--revoke")
	if _, err := be.Join(context.Background(), code); err == nil || !strings.Contains(err.Error(), "refused") {
		t.Errorf("join with a revoked code = %v, want refused", err)
	}
}

func TestKithWithNoProjectOpensOnJoiningOne(t *testing.T) {
	b := newBox(t, "alice")
	code, stdout, stderr := b.runWith(t, &typist{keys: "q\x03"})
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	for _, want := range []string{"no project on this machine yet", "Join a project", "kith projects create <slug>"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("the TUI never showed %q", want)
		}
	}
}
