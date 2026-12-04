package tui

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// ttls are how long an Invite issued from the TUI may last (PRD 15.6); any
// other time is the CLI's, `kith invite --ttl`.
var ttls = []struct {
	label string
	d     time.Duration
}{{"1 hour", time.Hour}, {"24 hours", 24 * time.Hour}, {"7 days", 7 * 24 * time.Hour}}

// defaultTTL is the index in ttls the panel opens on: 24 hours, as `kith
// invite`.
const defaultTTL = 1

// inviting is what the Invite panel has picked and issued.
type inviting struct {
	// ttl is the index in ttls picked.
	ttl int
	// issued is the Invite issued, its Code "" until one is.
	issued Invite
	// copied is set once it was copied.
	copied bool
}

// copyChoices are the rows of the copy popup: the code first, as most of
// the time it is pasted on the join screen of the TUI.
var copyChoices = []string{"invite code", "kith join <code>"}

// isAdmin reports whether this Machine signs as an Admin of the Project in
// view.
func (m *Model) isAdmin() bool {
	me, ok := m.self()
	return ok && me.Admin
}

// openInvite opens the Invite panel for the Project in view, on how long
// the Invite lasts.
func (m *Model) openInvite() {
	if !m.isAdmin() {
		m.log(markNote, "Only an Admin can invite machines")
		return
	}
	m.push(screen{kind: screenInvite, inv: &inviting{ttl: defaultTTL}})
}

// pressInvite handles a key on the Invite panel: before the Invite is
// issued, j/k pick how long it lasts and enter issues it; after, y copies
// it, n goes back to make another, x revokes every live Invite and enter
// opens the newest join request.
func (m *Model) pressInvite(s *screen, key string) {
	inv := s.inv
	if inv.issued.Code == "" {
		switch key {
		case "j", "down":
			inv.ttl = clamp(inv.ttl+1, len(ttls))
		case "k", "up":
			inv.ttl = clamp(inv.ttl-1, len(ttls))
		case "enter", "space":
			m.issue(inv)
		case "x":
			// The Invites made earlier, from a panel since closed.
			if p, _ := m.selectedProject(); p.Invites.Count > 0 {
				m.push(screen{kind: screenRevokeInvites})
			}
		}
		return
	}
	p, _ := m.selectedProject()
	switch key {
	case "y":
		m.push(screen{kind: screenCopy, inv: inv})
	case "n":
		inv.issued, inv.copied = Invite{}, false
	case "x":
		m.push(screen{kind: screenRevokeInvites})
	case "enter":
		if len(p.Joins) > 0 {
			m.openJoin(p.Joins[len(p.Joins)-1])
		}
	}
}

// issue issues the Invite inv picked for the Project in view.
func (m *Model) issue(inv *inviting) {
	p, _ := m.selectedProject()
	i, notes, err := m.b.Invite(p.ID, ttls[inv.ttl].d)
	m.notes(notes)
	if err != nil {
		m.fail(err)
		return
	}
	inv.issued, inv.copied = i, false
	m.log(markWrote, "Invite to %s, valid for %s", p.Slug, ttls[inv.ttl].label)
	// The count of live Invites.
	m.load()
}

// pressCopy handles a key on the copy popup: enter copies the row picked
// to the clipboard of the terminal (OSC 52, which goes over SSH) and of the
// system (which terminals without OSC 52, such as Terminal.app, need).
func (m *Model) pressCopy(s *screen, key string) tea.Cmd {
	switch key {
	case "j", "down":
		s.cursor = clamp(s.cursor+1, len(copyChoices))
	case "k", "up":
		s.cursor = clamp(s.cursor-1, len(copyChoices))
	case "enter", "y":
		text, what := s.inv.issued.Code, "the Invite code"
		if s.cursor == 1 {
			text, what = "kith join "+text, "kith join with the Invite code"
		}
		s.inv.copied = true
		if err := m.b.Copy(text); err != nil {
			m.log(markNote, "Sent %s to the terminal's clipboard; the system clipboard failed: %v", what, err)
		} else {
			m.log(markNote, "Copied %s to the clipboard", what)
		}
		m.pop()
		return tea.SetClipboard(text)
	}
	return nil
}

// revokeInvites revokes every live Invite this Machine made for the
// Project in view: the code shown is no good any more, so the panel
// closes.
func (m *Model) revokeInvites() {
	p, _ := m.selectedProject()
	n, notes, err := m.b.RevokeInvites(p.ID)
	m.notes(notes)
	if err != nil {
		m.fail(err)
	} else {
		m.log(markWrote, "Revoked %d %s for %s", n, plural(n, "invite", "invites"), p.Slug)
	}
	m.close()
	m.load()
}

// liveLine says how many Invites this Machine made for p are live, and
// how long the last of them has left at now: time left reads easier than
// a date.
func liveLine(p Project, now time.Time) string {
	li := p.Invites
	switch li.Count {
	case 0:
		return "no live invites"
	case 1:
		return "1 live invite from you · expires in " + left(li.Until, now)
	}
	return fmt.Sprintf("%d live invites from you · the last expires in %s", li.Count, left(li.Until, now))
}

// wrapped is text broken between words into lines of width cells, each
// drawn with render.
func wrapped(text string, width int, render func(...string) string) []string {
	var out []string
	for _, l := range strings.Split(ansi.Wrap(text, max(1, width), ""), "\n") {
		out = append(out, render(l))
	}
	return out
}

// inviteLines are the Invite panel, width wide: how long it lasts, then,
// once issued, the code, the live Invites and the join requests.
func (m Model) inviteLines(s screen, width int) (string, []string) {
	p, _ := m.selectedProject()
	title := "Invite to " + p.Slug
	var lines []string
	if m.world.AgentDown {
		lines = append(lines, wrapped("⚠ The Agent is not running: the new computer cannot reach this machine. Start it with `kith agent install`.", width, styleWarn.Render)...)
		lines = append(lines, "")
	}
	inv := s.inv
	if inv.issued.Code == "" {
		lines = append(lines, titledRule("VALID FOR", "enter creates", width))
		for i, t := range ttls {
			l := "( ) " + t.label
			if i == inv.ttl {
				l = "(•) " + t.label
			}
			if i == defaultTTL {
				l += styleFaint.Render("  default")
			}
			lines = append(lines, cursor(l, i == inv.ttl))
		}
		lines = append(lines, "")
		lines = append(lines, wrapped("Usable several times until it expires. It grants nothing: you approve each computer that asks.", width, styleFaint.Render)...)
		if p.Invites.Count > 0 {
			lines = append(lines, "", titledRule("LIVE", "x revokes all", width))
			lines = append(lines, wrapped(liveLine(p, m.now()), width, plain)...)
		}
		return title, lines
	}
	hint := "y copies"
	if inv.copied {
		hint = "✓ copied"
	}
	// One line, cut short: a code a mouse picks up across lines breaks, so
	// y is the way to copy it.
	lines = append(lines, titledRule("CODE", hint, width), fit(inv.issued.Code, width), "",
		styleFaint.Render("On the new computer, run:"), "  "+styleKey.Render("kith join <code>"))
	lines = append(lines, wrapped("expires in "+left(inv.issued.Until, m.now())+" · usable several times", width, styleFaint.Render)...)
	lines = append(lines, "", titledRule("LIVE", "x revokes all", width))
	lines = append(lines, wrapped(liveLine(p, m.now()), width, plain)...)
	lines = append(lines, "", titledRule("REQUESTS", "", width))
	if len(p.Joins) == 0 {
		lines = append(lines, styleFaint.Render("waiting for the new computer to run kith join…"))
	}
	for i, j := range p.Joins {
		l := styleWarn.Render("◆") + " " + j.Name + styleFaint.Render(" · asked "+ago(j.Filed, m.now()))
		if i == len(p.Joins)-1 {
			l += "  " + styleKey.Render("enter") + styleFaint.Render(" approve")
		}
		lines = append(lines, l)
	}
	return title, lines
}

// plain draws text as it is, for wrapped.
func plain(s ...string) string { return strings.Join(s, "") }

// revokeLines ask before revoking every live Invite.
func (m Model) revokeLines(width int) (string, []string) {
	p, _ := m.selectedProject()
	lines := []string{styleBold.Render("Revoke every live Invite for " + p.Slug + "?"), ""}
	lines = append(lines, wrapped(liveLine(p, m.now())+". Codes already handed out stop working; requests pending stay until you approve or deny them. Nothing is written to the log.", width, styleFaint.Render)...)
	return "Revoke invites", append(lines, "", styleKey.Render("y")+" revoke  "+styleKey.Render("any other key")+" cancel")
}

// copyBox is the copy popup, its border included.
func (m Model) copyBox(s screen, width int) []string {
	lines := []string{styleTitle.Render("Copy"), ""}
	for i, c := range copyChoices {
		l := c
		if i == 0 {
			l += styleFaint.Render("  default")
		}
		lines = append(lines, cursor(l, i == s.cursor))
	}
	lines = append(lines, "", styleKey.Render("enter")+styleFaint.Render(" copy  ")+styleKey.Render("esc")+styleFaint.Render(" cancel"))
	return frame(lines, width, 1)
}

// inviteFooter are the keys of the Invite panel.
func (m Model) inviteFooter(s screen) []hint {
	if s.inv.issued.Code == "" {
		h := []hint{{"j/k", "move"}, {"enter", "create"}}
		if p, _ := m.selectedProject(); p.Invites.Count > 0 {
			h = append(h, hint{"x", "revoke all"})
		}
		return append(h, hint{"esc", "back"})
	}
	h := []hint{{"y", "copy"}, {"n", "new code"}, {"x", "revoke all"}}
	if p, _ := m.selectedProject(); len(p.Joins) > 0 {
		h = append(h, hint{"enter", "approve"})
	}
	return append(h, hint{"esc", "back"})
}
