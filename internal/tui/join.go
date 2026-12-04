package tui

import (
	"context"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
)

// joinEvery is how often a join waiting for approval asks again, as `kith
// join` does.
const joinEvery = 2 * time.Second

// joinTimeout bounds one try: an init and a request to the Admin's Agent.
const joinTimeout = 30 * time.Second

// joining is a join from this computer, from the code pasted to the
// approval (PRD 15.6).
type joining struct {
	// code is the Invite, as pasted less a leading `kith join`.
	code string
	// gen counts the joins started from the screen: a try answers for the
	// one it was started for, and esc or another enter leaves it unheard.
	gen int
	// busy is set while a try of gen is under way.
	busy bool
	// err is why the last try ended the join, shown under the field.
	err error
	// st is how the join stood after the last try; asked when it was first
	// asked.
	st    JoinState
	asked time.Time
}

// joinPoll is the tick of a join waiting for approval.
type joinPoll struct{}

// joinTried is the outcome of one try of the join j, for its generation
// gen.
type joinTried struct {
	j   *joining
	gen int
	st  JoinState
	err error
}

// noProjects reports whether this Machine knows no Project yet: the TUI
// is then the screen to join one.
func (m *Model) noProjects() bool { return len(m.world.Projects) == 0 }

// openJoinCode opens the screen asking for an Invite to join with.
func (m *Model) openJoinCode() {
	m.push(screen{kind: screenJoinCode, jn: &joining{}})
	m.input.SetValue("")
	m.input.SetWidth(m.joinFieldWidth())
}

// joinFieldWidth is how many cells of the code the field shows: it
// scrolls sideways past that, a code being one long word.
func (m *Model) joinFieldWidth() int {
	if m.noProjects() {
		return max(8, m.width-8)
	}
	// Inside the box of the panel: its border and padding.
	lw := max(32, m.width*11/20)
	return max(8, m.width-lw-4-4)
}

// joinCode is the Invite in what was pasted: `kith join <code>` pasted
// whole is fine too.
func joinCode(pasted string) string {
	code := strings.TrimSpace(pasted)
	if rest, ok := strings.CutPrefix(code, "kith join"); ok {
		code = strings.TrimSpace(rest)
	}
	return code
}

// startJoin starts the join with the code in the field of screen s.
func (m *Model) startJoin(s *screen) tea.Cmd {
	j := s.jn
	code := joinCode(m.input.Value())
	if code == "" || j.busy {
		return nil
	}
	j.code, j.err, j.asked = code, nil, time.Time{}
	j.gen++
	return m.tryJoin(j)
}

// tryJoin tries the join j once, beside the screen.
func (m *Model) tryJoin(j *joining) tea.Cmd {
	j.busy = true
	b, code, gen := m.b, j.code, j.gen
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), joinTimeout)
		defer cancel()
		st, err := b.Join(ctx, code)
		return joinTried{j: j, gen: gen, st: st, err: err}
	}
}

// joinTick waits to try a join again, on Run's model only: a model from
// New is driven by hand.
func (m *Model) joinTick() tea.Cmd {
	if !m.live {
		return nil
	}
	return tea.Tick(joinEvery, func(time.Time) tea.Msg { return joinPoll{} })
}

// waitingJoin is the join waiting on top of the panel, nil when none is.
func (m *Model) waitingJoin() *joining {
	if s := m.top(); s != nil && s.kind == screenJoinWait {
		return s.jn
	}
	return nil
}

// pollJoin tries the join waiting again.
func (m *Model) pollJoin() tea.Cmd {
	j := m.waitingJoin()
	if j == nil || j.busy {
		return nil
	}
	return m.tryJoin(j)
}

// tried takes in the outcome of a try.
func (m *Model) tried(t joinTried) tea.Cmd {
	j := t.j
	m.notes(t.st.Notes)
	if t.err == nil && t.st.Approved {
		// Whoever stopped listening, the Machine is in.
		j.busy = false
		m.joined(t.st)
		return nil
	}
	if t.gen != j.gen {
		return nil
	}
	j.busy = false
	if t.err != nil {
		j.err = t.err
		if m.waitingJoin() == j {
			m.pop()
			m.fail(t.err)
		}
		if m.codeScreen() == j {
			m.input.Focus()
			m.input.SetValue(j.code)
			m.input.CursorEnd()
		}
		return nil
	}
	j.st = t.st
	if t.st.Retry != nil {
		m.log(markNote, "%v; trying again", t.st.Retry)
	}
	if m.codeScreen() == j {
		j.asked = m.now()
		m.input.Blur()
		m.push(screen{kind: screenJoinWait, jn: j})
		m.log(markJoin, "Asked %s to join its project", t.st.Admin)
	}
	if m.waitingJoin() != j {
		// Left meanwhile: the request stays pending, unheard.
		return nil
	}
	return m.joinTick()
}

// codeScreen is the join of the screen asking for a code when it is on
// top, nil otherwise.
func (m *Model) codeScreen() *joining {
	if s := m.top(); s != nil && s.kind == screenJoinCode {
		return s.jn
	}
	return nil
}

// stopWaiting leaves the join waiting: its request stays with the Admin's
// Agent until the Invite expires.
func (m *Model) stopWaiting() {
	j := m.waitingJoin()
	j.gen++
	j.busy = false
	m.pop()
	m.input.Focus()
	m.input.SetValue(j.code)
	m.input.CursorEnd()
	m.log(markNote, "Stopped waiting; the request stays pending until the Invite expires: enter the same code to wait again")
}

// joined shows the Project just joined, and offers the Agent unless it is
// installed.
func (m *Model) joined(st JoinState) {
	m.log(markWrote, "Joined %s as %s (member %s)", st.Slug, st.Machine, st.Member)
	m.close()
	m.load()
	m.projectID = st.Project
	m.selectActive()
	m.readSecrets()
	m.key, m.machine = 0, 0
	if !st.Agent {
		m.push(screen{kind: screenJoinDone, jn: &joining{st: st}})
	}
}

// pressJoinDone handles a key on the offer of the Agent: y installs it, n
// or esc leaves it for later.
func (m *Model) pressJoinDone(key string) {
	switch key {
	case "y":
		notes, err := m.b.InstallAgent()
		m.notes(notes)
		if err != nil {
			m.fail(err)
			m.log(markNote, "Run `kith agent install` to sync this machine in the background")
		} else {
			m.log(markWrote, "Installed the Agent: this machine syncs in the background")
		}
	case "n", "esc":
		m.log(markNote, "No Agent yet: run `kith agent install` to sync this machine in the background")
	default:
		return
	}
	m.close()
}

// joinCodeLines are the screen asking for the Invite.
func (m Model) joinCodeLines(s screen, width int) (string, []string) {
	lines := []string{"Paste the Invite an Admin gave you."}
	lines = append(lines, wrapped("They make it with i on their Machines tab, or kith invite.", width, styleFaint.Render)...)
	in := m.input
	in.Placeholder = "kith_…"
	lines = append(lines, "", in.View(), "")
	switch {
	case s.jn.busy:
		lines = append(lines, styleFaint.Render("asking…"), "")
	case s.jn.err != nil:
		lines = append(lines, wrapped("✗ "+s.jn.err.Error(), width, styleError.Render)...)
		lines = append(lines, "")
	}
	if m.noProjects() {
		lines = append(lines, wrapped("No project on this machine yet. To start one instead: kith projects create <slug>", width, styleFaint.Render)...)
	}
	return "Join a project", lines
}

// joinWaitLines are the screen waiting for the Admin: what to read out to
// them.
func (m Model) joinWaitLines(s screen, width int) (string, []string) {
	st := s.jn.st
	lines := []string{
		"Asked " + styleBold.Render(st.Admin) + " to let this machine in.",
		"This machine: " + styleBold.Render(st.Name),
		"",
	}
	lines = append(lines, wrapped("fingerprint · read it to the Admin, who checks it before approving", width, styleFaint.Render)...)
	lines = append(lines, wrapCells(st.Fingerprint, min(width, 32))...)
	lines = append(lines, "",
		styleWarn.Render("◆")+" waiting for the Admin to approve · asked "+ago(s.jn.asked, m.now()))
	lines = append(lines, wrapped("esc stops waiting; the request stays pending until the Invite expires", width, styleFaint.Render)...)
	return "Join a project", lines
}

// joinDoneLines say the join is done and offer the Agent.
func (m Model) joinDoneLines(s screen, width int) (string, []string) {
	st := s.jn.st
	lines := []string{styleFocused.Render("✓") + " Joined " + styleBold.Render(st.Slug) + " as " + st.Machine + styleFaint.Render(" · member "+st.Member), ""}
	lines = append(lines, wrapped("Install the Agent? It syncs this machine in the background and starts at login, so secrets are fresh when you run something.", width, plain)...)
	return "Joined", append(lines, "", styleKey.Render("y")+" install  "+styleKey.Render("n")+" not now")
}
