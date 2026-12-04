package tui_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/nd2204/kith/internal/tui"
)

// code is the Invite the fake issues: longer than any panel is wide.
var code = "kith_" + strings.Repeat("abcdefghij", 16)

func (f *fake) Invite(id string, ttl time.Duration) (tui.Invite, []string, error) {
	f.issued = append(f.issued, id+" "+ttl.String())
	// Issued a moment before the screen is drawn: a second, as the clock
	// need not move between the two (on Windows it often does not).
	until := time.Now().Add(ttl - time.Second)
	p := f.project(id)
	p.Invites.Count++
	if until.After(p.Invites.Until) {
		p.Invites.Until = until
	}
	return tui.Invite{Code: code, Until: until}, nil, nil
}

func (f *fake) RevokeInvites(id string) (int, []string, error) {
	p := f.project(id)
	n := p.Invites.Count
	f.revoked += n
	p.Invites = tui.LiveInvites{}
	return n, nil, nil
}

func (f *fake) Copy(text string) error {
	f.copied = append(f.copied, text)
	return f.copyErr
}

// try is one outcome of Join; join, when set, runs before it is returned,
// to change the world as the try would.
type try struct {
	st   tui.JoinState
	err  error
	join func(*fake)
}

func (f *fake) Join(_ context.Context, code string) (tui.JoinState, error) {
	f.joined = append(f.joined, code)
	if len(f.tries) == 0 {
		return tui.JoinState{}, errors.New("no try scripted")
	}
	t := f.tries[0]
	if len(f.tries) > 1 {
		f.tries = f.tries[1:]
	}
	if t.join != nil {
		t.join(f)
	}
	return t.st, t.err
}

func (f *fake) InstallAgent() ([]string, error) {
	f.installed = true
	return []string{"The Agent is running, and starts whenever you log in."}, nil
}

// clipboard is what the model sent to the terminal's clipboard (OSC 52),
// "" if nothing.
func (d *driver) clipboard() string {
	for _, m := range d.msgs {
		if fmt.Sprintf("%T", m) == "tea.setClipboardMsg" {
			return fmt.Sprint(m)
		}
	}
	return ""
}

func TestAdminSeesTheInviteRowAfterTheJoinsAndIOnTheKeyBar(t *testing.T) {
	d := start(t, withPeers(newFake()))
	d.press("2")
	d.rowOrder("★ alice-mbp you", "◆ dan-thinkpad", "+ invite a machine", "bob-mbp")
	d.wantLine("+ invite a machine", "no live invites", "enter")
	d.wantLine("i invite")
	d.press("j", "j")
	d.wantLine("enter invite a machine")
}

func TestOnlyAnAdminSeesTheInviteRow(t *testing.T) {
	d := start(t, newFake())
	// shared, where alice is no Admin.
	d.press("p", "j", "enter", "2")
	d.wantNoLine("+ invite a machine")
	d.wantNoLine("i invite")
	d.press("i")
	d.wantLine("·", "Only an Admin can invite machines")
}

func TestInvitePicksHowLongThenShowsTheCodeOnOneLine(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("2", "i")
	d.wantLine("╭─ Invite to vet45 ─")
	d.wantLine("VALID FOR", "enter creates")
	d.wantLine("( ) 1 hour")
	d.wantLine("▌ (•) 24 hours", "default")
	d.wantLine("( ) 7 days")
	d.wantLine("Usable several times until it expires")
	d.wantLine("enter create", "esc back")

	d.press("j", "enter")
	if want := []string{"p1 168h0m0s"}; !equal(f.issued, want) {
		t.Errorf("issued %q, want %q", f.issued, want)
	}
	d.wantLine("CODE", "y copies")
	var codeLines int
	for _, l := range d.panel() {
		if strings.Contains(l, "kith_abc") {
			codeLines++
			if !strings.HasSuffix(l, "…") {
				t.Errorf("code line %q is not cut short with …", l)
			}
		}
		if strings.HasPrefix(l, "hijabcdefg") {
			t.Errorf("the code wraps onto %q", l)
		}
	}
	if codeLines != 1 {
		t.Errorf("the code shows on %d lines, want one:\n%s", codeLines, d.screen())
	}
	d.wantLine("On the new computer, run:")
	d.wantLine("kith join <code>")
	// Time left reads easier than a date: a moment after, a minute is gone.
	d.wantLine("expires in 6d · usable several times")
	d.wantLine("LIVE", "x revokes all")
	d.wantLine("1 live invite from you · expires in 6d")
	d.wantLine("REQUESTS")
	d.wantLine("waiting for the new computer to run kith join…")
	// Activity tells what happened then, which does not run down.
	d.wantLine("✓", "Invite to vet45, valid for 7 days")
	d.wantLine("y copy", "n new code", "x revoke all", "esc back")
	// The row says so too, once the panel is closed.
	d.press("esc")
	d.wantLine("+ invite a machine", "1 live invite from you · expires in 6d")
}

func TestEnterOnTheInviteRowOpensThePanelAndNMakesAnotherCode(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("2", "j", "enter")
	d.wantLine("Invite to vet45")
	d.press("enter")
	d.wantLine("CODE")
	d.press("n")
	d.wantLine("VALID FOR")
	d.press("k", "enter")
	if want := []string{"p1 24h0m0s", "p1 1h0m0s"}; !equal(f.issued, want) {
		t.Errorf("issued %q, want %q", f.issued, want)
	}
	d.wantLine("expires in 59m · usable several times")
	// Wrapped in the panel, not cut.
	if got := strings.Join(d.panel(), " "); !strings.Contains(got, "2 live invites from you · the last expires in 23h") {
		t.Errorf("the panel does not say when the last Invite expires:\n%s", d.screen())
	}
}

func TestYCopiesTheCodeOrTheJoinCommandFromAPopup(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("2", "i", "enter", "y")
	d.wantLine("Copy")
	d.wantLine("▌ invite code", "default")
	d.wantLine("kith join <code>")
	d.wantLine("enter copy", "esc cancel")
	d.press("esc")
	d.wantNoLine("invite code")
	if len(f.copied) != 0 {
		t.Errorf("esc copied %q", f.copied)
	}

	d.press("y", "enter")
	if !equal(f.copied, []string{code}) || d.clipboard() != code {
		t.Errorf("copied %q to the system and %q to the terminal, want the code to both", f.copied, d.clipboard())
	}
	d.wantLine("CODE", "✓ copied")
	d.wantLine("·", "Copied the Invite code to the clipboard")

	d.msgs = nil
	d.press("y", "j", "enter")
	if want := "kith join " + code; f.copied[1] != want || d.clipboard() != want {
		t.Errorf("copied %q and %q, want %q", f.copied[1], d.clipboard(), want)
	}
	d.wantLine("Copied kith join with the Invite code to the clipboard")
}

func TestACopyTheSystemClipboardRefusesSaysSo(t *testing.T) {
	f := newFake()
	f.copyErr = errors.New("no system clipboard here")
	d := start(t, f)
	d.press("2", "i", "enter", "y", "enter")
	if d.clipboard() != code {
		t.Errorf("the terminal got %q, want the code still", d.clipboard())
	}
	d.wantLine("Sent the Invite code to the terminal's clipboard; the system clipboard failed: no system clipboard here")
}

func TestXRevokesEveryLiveInviteAfterAsking(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("2", "i", "enter", "x")
	d.wantLine("Revoke invites")
	d.wantLine("Revoke every live Invite for vet45?")
	if got := strings.Join(d.panel(), " "); !strings.Contains(got, "Nothing is written to the log.") {
		t.Errorf("the question does not say nothing is written to the log:\n%s", d.screen())
	}
	d.wantLine("y revoke", "n cancel")
	d.press("n")
	if f.revoked != 0 {
		t.Fatalf("n revoked %d", f.revoked)
	}
	d.wantLine("CODE")
	// Any other key cancels as well, though only n is shown.
	d.press("x", "q")
	if f.revoked != 0 {
		t.Fatalf("q revoked %d", f.revoked)
	}
	d.wantLine("CODE")

	d.press("x", "y")
	if f.revoked != 1 {
		t.Errorf("revoked %d, want 1", f.revoked)
	}
	d.wantLine("✓", "Revoked 1 invite for vet45")
	d.wantLine("+ invite a machine", "no live invites")
}

func TestTheLiveInvitesCanBeRevokedAfterLeavingThePanel(t *testing.T) {
	f := newFake()
	d := start(t, f)
	// No live Invite yet: nothing to revoke.
	d.press("2", "i")
	d.wantNoLine("LIVE")
	d.wantNoLine("x revoke all")
	d.press("x")
	d.wantNoLine("Revoke invites")

	d.press("enter", "esc", "i")
	d.wantLine("VALID FOR")
	d.wantLine("LIVE", "x revokes all")
	d.wantLine("1 live invite from you")
	d.wantLine("enter create", "x revoke all", "esc back")
	d.press("x")
	d.wantLine("Revoke every live Invite for vet45?")
	d.press("y")
	if f.revoked != 1 {
		t.Errorf("revoked %d, want 1", f.revoked)
	}
	d.wantLine("+ invite a machine", "no live invites")
}

func TestTimeLeftIsOneUnitDaysHoursMinutesOrSeconds(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("2")
	for _, tc := range []struct {
		in   time.Duration
		want string
	}{
		// Clear of the edges of a unit, so a clock that has not moved since
		// gives the same.
		{50 * time.Hour, "expires in 2d"},
		{24*time.Hour - 30*time.Minute, "expires in 23h"},
		{90 * time.Second, "expires in 1m"},
		{29*time.Second + 500*time.Millisecond, "expires in 29s"},
	} {
		f.world.Projects[0].Invites = tui.LiveInvites{Count: 1, Until: time.Now().Add(tc.in)}
		d.send(tui.Refresh)
		d.wantLine("+ invite a machine", "1 live invite from you · "+tc.want)
	}
}

func TestRequestsLeadFromTheInviteToApprovingTheJoin(t *testing.T) {
	f := newFake()
	d := start(t, f)
	d.press("2", "i", "enter")
	d.wantLine("waiting for the new computer to run kith join…")

	// dan-thinkpad asks meanwhile: the refresh brings it in.
	f.world.Projects[0].Joins = withPeers(newFake()).world.Projects[0].Joins
	d.send(tui.Refresh)
	d.wantLine("◆ dan-thinkpad · asked 1m ago", "enter approve")
	d.wantLine("enter approve", "esc back")
	d.press("enter")
	d.wantLine("APPROVE AS")
	d.press("esc")
	d.wantLine("Invite to vet45")
	d.wantLine("CODE")
}

func TestTheInvitePanelWarnsWhenTheAgentIsDown(t *testing.T) {
	f := newFake()
	f.world.AgentDown = true
	d := start(t, f)
	d.press("2", "i")
	d.wantLine("⚠ The Agent is not running")
	d.press("enter")
	if len(f.issued) != 1 {
		t.Errorf("issued %q, want a code all the same", f.issued)
	}
	d.wantLine("CODE")
}

func equal(a, b []string) bool {
	return strings.Join(a, "\x00") == strings.Join(b, "\x00")
}

var _ tea.Msg = tui.Refresh
