package tui_test

import (
	"strings"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/tui"
)

// withPeers gives vet45 bob-mbp online, in sync but on an older kith;
// carol-linux offline for two days and 3 Changes behind; old-laptop,
// revoked, its key rotation pending on dev; dan-thinkpad asking to join;
// and the Members carol and ops, an Admin.
func withPeers(f *fake) *fake {
	now := time.Now()
	p := &f.world.Projects[0]
	bob := &p.Machines[0]
	bob.Online, bob.Seen, bob.Behind, bob.Version, bob.Old, bob.Addr = true, now, 0, "0.2.0", true, "100.64.0.21:5484"
	p.Machines = append(p.Machines,
		tui.Machine{Name: "carol-linux", Member: "carol", Fingerprint: "c4c4c4c4c4c4", Seen: now.Add(-49 * time.Hour), Behind: 3, Grants: []string{"dev_alice"}},
		tui.Machine{Name: "old-laptop", Member: "bob", Fingerprint: "0101010101", Revoked: true, Rotate: []string{"dev"}, Behind: -1},
	)
	p.Members = append(p.Members, tui.Member{Name: "carol"}, tui.Member{Name: "ops", Admin: true})
	p.Joins = []tui.JoinRequest{{
		Name: "dan-thinkpad", Fingerprint: "da7da7da7da7da7da7da7da7", WhoIs: "dan@example.com on dan-thinkpad",
		Addr: "100.64.0.41", Version: "0.3.0", Filed: now.Add(-time.Minute),
	}}
	return f
}

// rowOrder fails unless names show in this order.
func (d *driver) rowOrder(names ...string) {
	d.t.Helper()
	s := d.screen()
	last := -1
	for _, n := range names {
		i := strings.Index(s, n)
		if i < 0 || i < last {
			d.t.Fatalf("machines not in the order %q:\n%s", names, s)
		}
		last = i
	}
}

func TestMachinesListThisOneThenJoinsThenTheOthersWithTheirState(t *testing.T) {
	d := start(t, withPeers(newFake()))
	d.press("2")
	d.wantLine("MACHINE", "STATE", "READS dev")
	d.rowOrder("★ alice-mbp you", "◆ dan-thinkpad", "bob-mbp", "carol-linux", "old-laptop")
	d.wantLine("★ alice-mbp you", "alice · Admin", "✓")
	d.wantLine("◆ dan-thinkpad", "wants to join", "y approve")
	d.wantLine("● bob-mbp", "bob · online · in sync · kith 0.2.0", "✓")
	d.wantLine("○ carol-linux", "carol · offline 2d ago · 3 behind", "↳")
	d.wantLine("✕ old-laptop", "bob · revoked", "⟳")
	d.wantStyled("●", "32")
	d.wantStyled("◆", "33")
	d.wantStyled("✕", "31")
	d.wantStyled("kith 0.2.0", "33")
}

func TestHeaderCountsPeersOnlineAndTheTabCountsJoins(t *testing.T) {
	d := start(t, withPeers(newFake()))
	d.wantHeader("● 1/3 peers")
	d.wantLine("[2] Machines ◆1")
}

func TestSpaceGrantsOrRevokesTheConfigInViewAfterAsking(t *testing.T) {
	f := withPeers(newFake())
	d := start(t, f)
	// alice, dan, + invite, bob, carol: space asks first, and only y
	// grants.
	d.press("2", "j", "j", "j", "j", "space")
	d.wantLine("Grant dev to carol-linux")
	d.wantLine("carol-linux reads and writes dev once it syncs")
	d.press("n")
	d.wantWrites(f)
	d.wantNoLine("Grant dev to carol-linux")
	d.press("space", "y")
	d.wantWrites(f, "grant dev to carol-linux")
	d.wantLine("✓", "Granted dev to carol-linux")
	d.wantLine("carol-linux", "✓")

	d.press("k", "space")
	d.wantLine("Revoke dev from bob-mbp")
	d.wantLine("dev's data key will be rotated")
	d.press("n")
	d.wantWrites(f, "grant dev to carol-linux")
	d.press("space", "y")
	d.wantWrites(f, "grant dev to carol-linux", "revoke dev from bob-mbp")
	d.wantLine("revoked dev from bob-mbp")
}

func TestMachinePanelShowsItAndTogglesGrantsInATree(t *testing.T) {
	f := withPeers(newFake())
	d := start(t, f)
	d.press("2", "j", "j", "j", "enter")
	d.wantLine("● bob-mbp")
	d.wantLine("bob · Member")
	d.wantLine("online · in sync · kith 0.2.0")
	d.wantLine("100.64.0.21:5484")
	d.wantLine("9f8e7d6c5b4a")
	d.wantLine("GRANTS")
	d.wantLine("[x] dev")
	d.wantLine("└─ [ ] dev_alice")
	d.wantLine("[ ] stg")

	// dev_alice.
	d.press("j", "space", "y")
	d.wantWrites(f, "grant dev_alice to bob-mbp")
	d.wantLine("└─ [x] dev_alice")
	d.press("k", "space", "y")
	d.wantWrites(f, "grant dev_alice to bob-mbp", "revoke dev from bob-mbp")
	d.wantLine("[ ] dev")
}

func TestThisMachinesGrantsAreReadOnly(t *testing.T) {
	f := withPeers(newFake())
	// alice has no Grant on stg here.
	f.world.Projects[0].Machines[1].Grants = []string{"dev", "dev_alice"}
	d := start(t, f)
	d.press("2", "enter")
	d.wantLine("read only")
	d.press("space", "j", "space")
	d.wantWrites(f)

	// Nothing there looks like it could be toggled: marks instead of
	// boxes, no cursor, what it cannot read faint.
	panel := strings.Join(d.panel(), "\n")
	for _, no := range []string{"[x]", "[ ]", "▌"} {
		if strings.Contains(panel, no) {
			t.Errorf("read-only Grants show %q:\n%s", no, panel)
		}
	}
	d.wantLine("│", "✓ dev")
	d.wantLine("│", "└─ ✓ dev_alice")
	d.wantLine("│", "· stg")
	d.wantStyled("· stg", "2")
	d.wantNotStyled(" dev_alice", "2")
}

func TestJoinPanelApprovesAsTheMemberAndGrantsPicked(t *testing.T) {
	f := withPeers(newFake())
	d := start(t, f)
	d.press("2", "j", "y")
	d.wantLine("◆ dan-thinkpad")
	d.wantLine("dan@example.com on dan-thinkpad")
	d.wantLine("100.64.0.41")
	d.wantLine("da7da7da7da7da7da7da7da7")
	d.wantLine("APPROVE AS")
	d.wantLine("(•) new Member dan-thinkpad")
	// This Machine's own Member cannot take a new machine.
	d.wantLine("alice", "your Member")
	d.wantLine("(•) no Grants")
	d.wantLine("( ) same Grants as bob-mbp")

	// From new past bob and carol to ops, an Admin; alice is skipped.
	d.press("j", "j", "j", "enter")
	d.wantLine("(•) ops", "gives Admin")
	d.wantLine("ops is an Admin Member")
	d.wantLine("Admin rights in vet45")
	// no Grants, alice-mbp, then bob-mbp.
	d.press("j", "j", "j", "space")
	d.wantLine("(•) same Grants as bob-mbp")
	d.press("y")
	d.wantWrites(f, "approve dan-thinkpad as ops same as bob-mbp")
	d.wantLine("Approved dan-thinkpad as a machine of ops")
	d.wantNoLine("wants to join")
}

func TestJoinPanelNamesANewMember(t *testing.T) {
	f := withPeers(newFake())
	d := start(t, f)
	d.press("2", "j", "enter", "enter")
	d.wantLine("Name of the new Member")
	for range len("dan-thinkpad") {
		d.press("backspace")
	}
	d.press("dan", "enter")
	d.wantLine("(•) new Member dan")
	d.press("y")
	d.wantWrites(f, "approve dan-thinkpad as dan")
}

func TestJoinPanelDenies(t *testing.T) {
	f := withPeers(newFake())
	d := start(t, f)
	d.press("2", "j", "enter", "n")
	d.wantWrites(f, "deny dan-thinkpad")
	d.wantLine("Denied the join request of dan-thinkpad")
	d.wantNoLine("wants to join")
}

func TestANewJoinRequestGoesToActivity(t *testing.T) {
	f := newFake()
	d := start(t, f)
	withPeers(f)
	d.press("s")
	d.wantLine("◆", "dan-thinkpad asks to join vet45")
}

func TestMachineStateFollowsTheAgent(t *testing.T) {
	f := withPeers(newFake())
	d := start(t, f)
	d.press("2")
	d.wantLine("● bob-mbp", "online")
	f.world.Projects[0].Machines[0].Online = false
	d.press("s")
	d.wantLine("○ bob-mbp", "offline")
	d.wantHeader("○ 0/3 peers")
}

func TestGrantTreeTicksOnSpaceEnterOrX(t *testing.T) {
	for _, key := range []string{"space", "enter", "x"} {
		t.Run(key, func(t *testing.T) {
			f := withPeers(newFake())
			d := start(t, f)
			// bob-mbp's panel, on dev_alice.
			d.press("2", "j", "j", "j", "enter", "j", key)
			d.wantLine("Grant dev_alice to bob-mbp")
			d.press("y")
			d.wantWrites(f, "grant dev_alice to bob-mbp")
			d.wantLine("└─ [x] dev_alice")
		})
	}
}

func TestKeyBarOfTheGrantTreeLeavesXUnsaid(t *testing.T) {
	d := start(t, withPeers(newFake()))
	d.press("2", "j", "j", "j", "enter")
	bar := d.line("esc back", "s sync")
	if !strings.Contains(bar, "↑↓ move") || !strings.Contains(bar, "⏎/␣") || strings.Contains(bar, "x ") {
		t.Errorf("key bar = %q, want ↑↓ and ⏎/␣ named and x left out", bar)
	}
	d.wantLine("GRANTS", "⏎/␣ toggles")
}

func TestGrantTreeMovesWithTheArrowKeys(t *testing.T) {
	f := withPeers(newFake())
	d := start(t, f)
	// bob-mbp's panel: down to stg, up to dev_alice.
	d.press("2", "down", "down", "down", "enter", "down", "down", "up", "space", "y")
	d.wantWrites(f, "grant dev_alice to bob-mbp")
}
