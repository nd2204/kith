package tui_test

import (
	"errors"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/nd2204/kith/internal/tui"
)

const danFP = "ba30026c15cec0d2020b00deec78e308e9aef44f683d4acd7e2e713eaf1dbcda"

// pending is a try the Admin has not answered yet.
var pending = try{st: tui.JoinState{Admin: "alpha.tail1234.ts.net:5484", Name: "dan-thinkpad", Fingerprint: danFP}}

// approved is the try the Admin let dan-thinkpad into erp at, as a Member
// dan, with no Grant; agent says the Agent is installed already.
func approved(agent bool) try {
	st := pending.st
	st.Approved, st.Project, st.Slug, st.Machine, st.Member, st.Agent = true, "p3", "erp", "dan-thinkpad", "dan", agent
	return try{st: st, join: func(f *fake) {
		f.world.Projects = append(f.world.Projects, tui.Project{
			ID: "p3", Slug: "erp",
			Configs:  []tui.Config{{ID: "erp-dev", Name: "dev", Active: true}},
			Machines: []tui.Machine{{Name: "dan-thinkpad", Member: "dan", Fingerprint: danFP, Self: true, Behind: -1}},
			Members:  []tui.Member{{Name: "dan"}},
		})
	}}
}

// noProject is a computer that knows no Project yet.
func noProject(tries ...try) *fake {
	return &fake{secrets: map[string][]tui.Secret{}, tries: tries}
}

// paste pastes text, as a terminal does.
func (d *driver) paste(text string) {
	d.send(tea.PasteMsg{Content: text})
}

func TestWithNoProjectTheTUIOpensOnJoiningOne(t *testing.T) {
	d := start(t, noProject())
	d.wantLine("kith │ no project on this machine yet")
	d.wantLine("Join a project")
	d.wantLine("Paste the Invite an Admin gave you.")
	d.wantLine("They make it with i on their Machines tab, or kith invite.")
	d.wantLine("kith projects create <slug>")
	d.wantLine("enter ask to join", "ctrl+c quit")
	d.wantNoLine("esc back")
	// Nothing to go back to, and q is a letter of the code.
	d.press("esc", "q")
	d.wantLine("Join a project")
	if d.quit {
		t.Fatal("q quit while typing a code")
	}
}

func TestJoinWaitsForTheAdminThenOffersTheAgent(t *testing.T) {
	f := noProject(pending, pending, approved(false))
	d := start(t, f)
	d.paste("kith join " + code)
	// The field scrolls sideways to the end of what was pasted.
	d.wantLine("›", "abcdefghij")
	d.press("enter")
	if !equal(f.joined, []string{code}) {
		t.Fatalf("joined with %q, want the code alone", f.joined)
	}
	d.wantLine("Asked alpha.tail1234.ts.net:5484 to let this machine in.")
	d.wantLine("This machine: dan-thinkpad")
	d.wantLine("fingerprint · read it to the Admin")
	d.wantLine(danFP[:32])
	d.wantLine(danFP[32:])
	d.wantLine("◆ waiting for the Admin to approve · asked 0s ago")
	d.wantLine("◆", "Asked alpha.tail1234.ts.net:5484 to join its project")
	d.wantLine("esc stop waiting")

	d.send(tui.JoinPoll)
	d.wantLine("◆ waiting for the Admin to approve")
	d.send(tui.JoinPoll)
	if len(f.joined) != 3 {
		t.Fatalf("tried %d times, want 3", len(f.joined))
	}
	d.wantHeader("[p] erp", "dan@dan-thinkpad · Member")
	d.wantLine("╭─ Joined ─")
	d.wantLine("✓ Joined erp as dan-thinkpad · member dan")
	d.wantLine("Install the Agent?")
	d.wantLine("y install", "n not now")
	d.wantLine("✓", "Joined erp as dan-thinkpad (member dan)")

	d.press("y")
	if !f.installed {
		t.Fatal("y did not install the Agent")
	}
	d.wantLine("✓", "Installed the Agent: this machine syncs in the background")
	d.wantNoLine("Install the Agent?")
}

func TestNotNowLeavesTheAgentForLater(t *testing.T) {
	f := noProject(approved(false))
	d := start(t, f)
	d.paste(code)
	d.press("enter", "n")
	if f.installed {
		t.Fatal("n installed the Agent")
	}
	d.wantLine("·", "No Agent yet: run `kith agent install`")
}

func TestAJoinWithTheAgentRunningOffersNothing(t *testing.T) {
	d := start(t, noProject(approved(true)))
	d.paste(code)
	d.press("enter")
	d.wantLine("✓", "Joined erp as dan-thinkpad (member dan)")
	d.wantNoLine("Install the Agent?")
}

func TestABadCodeShowsUnderTheFieldToFixAndTryAgain(t *testing.T) {
	f := noProject(try{err: errors.New("damaged invite: copy it again in full")}, pending)
	d := start(t, f)
	d.paste("kith_nope")
	d.press("enter")
	d.wantLine("✗ damaged invite: copy it again in full")
	d.wantLine("› kith_nope")
	d.press("backspace", "backspace", "backspace", "backspace", "x", "enter")
	if !equal(f.joined, []string{"kith_nope", "kith_x"}) {
		t.Errorf("joined with %q", f.joined)
	}
	d.wantLine("◆ waiting for the Admin to approve")
}

func TestATryThatFailsWhileWaitingTriesAgain(t *testing.T) {
	retry := pending
	retry.st.Retry = errors.New("alpha.tail1234.ts.net:5484 did not answer")
	f := noProject(pending, retry, pending)
	d := start(t, f)
	d.paste(code)
	d.press("enter")
	d.send(tui.JoinPoll)
	d.wantLine("·", "alpha.tail1234.ts.net:5484 did not answer; trying again")
	d.wantLine("◆ waiting for the Admin to approve")
}

func TestARefusalWhileWaitingEndsTheJoin(t *testing.T) {
	f := noProject(pending, try{err: errors.New("the Admin's machine turned down this request")})
	d := start(t, f)
	d.paste(code)
	d.press("enter")
	d.send(tui.JoinPoll)
	d.wantNoLine("waiting for the Admin")
	d.wantLine("✗ the Admin's machine turned down this request")
	d.wantLine("✗", "the Admin's machine turned down this request")
}

func TestEscStopsWaitingAndTheRequestStays(t *testing.T) {
	f := noProject(pending)
	d := start(t, f)
	d.paste(code)
	d.press("enter", "esc")
	d.wantLine("Paste the Invite an Admin gave you.")
	d.wantLine("·", "Stopped waiting; the request stays pending until the Invite expires")
	d.send(tui.JoinPoll)
	if len(f.joined) != 1 {
		t.Errorf("tried %d times after esc, want once", len(f.joined))
	}
	// The same code waits again.
	d.press("enter")
	d.wantLine("◆ waiting for the Admin to approve")
}

func TestTheProjectPickerEndsWithJoiningAnother(t *testing.T) {
	f := newFake()
	f.tries = []try{approved(true)}
	d := start(t, f)
	d.press("p", "j", "j")
	d.wantLine("▌ + join a project with an invite")
	d.press("enter")
	d.wantLine("╭─ Join a project ─")
	d.wantLine("enter ask to join", "esc back")
	d.wantNoLine("kith projects create")
	d.press("esc")
	d.wantLine("╭─ Projects ─")

	d.press("enter")
	d.paste(code)
	d.press("enter")
	d.wantHeader("[p] erp")
	d.wantLine("✓", "Joined erp as dan-thinkpad (member dan)")
}
