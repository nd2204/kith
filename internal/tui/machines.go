package tui

import (
	"fmt"
	"slices"
	"strings"

	"github.com/charmbracelet/x/ansi"
)

// row is a row of the Machines tab: a Machine, or a join request.
type row struct {
	m    Machine
	join *JoinRequest
	// invite is the row that opens the Invite panel, an Admin's only.
	invite bool
}

// rows are the rows of the Machines tab (PRD 15.4): this Machine first,
// then the join requests, the row inviting a machine for an Admin, then the
// other Machines.
func (m *Model) rows() []row {
	p, _ := m.selectedProject()
	var out []row
	for _, mc := range p.Machines {
		if mc.Self {
			out = append(out, row{m: mc})
		}
	}
	for i := range p.Joins {
		out = append(out, row{join: &p.Joins[i]})
	}
	if m.isAdmin() {
		out = append(out, row{invite: true})
	}
	for _, mc := range p.Machines {
		if !mc.Self {
			out = append(out, row{m: mc})
		}
	}
	return out
}

// selectedRow is the row of the cursor of the Machines tab.
func (m *Model) selectedRow() (row, bool) {
	rs := m.rows()
	if len(rs) == 0 {
		return row{}, false
	}
	m.machine = clamp(m.machine, len(rs))
	return rs[m.machine], true
}

// machineByFingerprint is the Machine of the Project in view with
// fingerprint fp.
func (m *Model) machineByFingerprint(fp string) (Machine, bool) {
	p, _ := m.selectedProject()
	i := slices.IndexFunc(p.Machines, func(mc Machine) bool { return mc.Fingerprint == fp })
	if i < 0 {
		return Machine{}, false
	}
	return p.Machines[i], true
}

// joinByFingerprint is the join request for the Project in view of the
// computer with fingerprint fp.
func (m *Model) joinByFingerprint(fp string) (JoinRequest, bool) {
	p, _ := m.selectedProject()
	i := slices.IndexFunc(p.Joins, func(j JoinRequest) bool { return j.Fingerprint == fp })
	if i < 0 {
		return JoinRequest{}, false
	}
	return p.Joins[i], true
}

// peers counts the other Machines of the Project in view, and those of
// them online.
func (m *Model) peers() (online, all int) {
	p, _ := m.selectedProject()
	for _, mc := range p.Machines {
		if !mc.Self {
			all++
			if mc.Online {
				online++
			}
		}
	}
	return online, all
}

// pressMachines handles a key of the Machines tab, the panel closed.
func (m *Model) pressMachines(key string) {
	if key == "i" {
		m.openInvite()
		return
	}
	r, ok := m.selectedRow()
	if !ok {
		return
	}
	switch {
	case r.invite && key == "enter":
		m.openInvite()
	case r.invite:
	case r.join != nil && (key == "enter" || key == "y"):
		m.openJoin(*r.join)
	case r.join != nil:
	case key == "enter":
		m.push(screen{kind: screenMachine, fp: r.m.Fingerprint})
	case key == "space":
		ref, c, ok := m.selectedConfig()
		if ok {
			m.toggleGrant(ref, c.Name, r.m)
		}
	}
}

// toggleGrant asks to grant the Config ref, called name, to mc, or to
// revoke it when mc has a Grant on it: either way, only y writes.
func (m *Model) toggleGrant(ref ConfigRef, name string, mc Machine) {
	plan := m.b.Revoke
	if !slices.Contains(mc.Grants, name) {
		plan = m.b.Grant
	}
	c, err := plan(ref, mc.Fingerprint)
	if err != nil {
		m.fail(err)
		return
	}
	m.push(screen{kind: screenAsk, ask: c})
}

// pressMachine handles a key on the panel of a Machine: its Grants as a
// tree of the Configs listed, read only for this Machine. space, enter and
// x (left off the key bar) all tick a box.
func (m *Model) pressMachine(s *screen, key string) {
	cs := m.configs()
	s.cursor = clamp(s.cursor, len(cs))
	switch key {
	case "j", "down":
		s.cursor = clamp(s.cursor+1, len(cs))
	case "k", "up":
		s.cursor = clamp(s.cursor-1, len(cs))
	case "space", "enter", "x":
		mc, ok := m.machineByFingerprint(s.fp)
		if !ok || mc.Self || len(cs) == 0 {
			return
		}
		p, _ := m.selectedProject()
		c := cs[s.cursor]
		m.toggleGrant(ConfigRef{Project: p.ID, Config: c.ID}, c.Name, mc)
	}
}

// joinPick is what the panel of a join request has picked: the Member,
// or a new one named newName, and whose Grants to give.
type joinPick struct {
	member  string
	isNew   bool
	newName string
	sameAs  string
}

// joinOption is a row of the panel of a join request.
type joinOption struct {
	// member names an existing Member; isNew is the new Member. none is
	// "no Grants", sameAs the fingerprint of a Machine whose Grants to give.
	member      string
	isNew, none bool
	sameAs      string
	// disabled is this Machine's own Member: a Machine cannot approve a new
	// machine into it (PRD 10.2).
	disabled bool
}

// joinOptions are the rows of the panel of a join request: the Members to
// approve it as, then the Grants to give it.
func (m *Model) joinOptions() (members, grants []joinOption) {
	p, _ := m.selectedProject()
	me, _ := m.self()
	members = append(members, joinOption{isNew: true})
	for _, mb := range p.Members {
		members = append(members, joinOption{member: mb.Name, disabled: mb.Name == me.Member})
	}
	grants = append(grants, joinOption{none: true})
	for _, r := range m.rows() {
		if r.join == nil && !r.invite && len(r.m.Grants) > 0 {
			grants = append(grants, joinOption{sameAs: r.m.Fingerprint})
		}
	}
	return members, grants
}

// openJoin opens the panel of join request j, on a new Member named as the
// machine asked and no Grants.
func (m *Model) openJoin(j JoinRequest) {
	m.push(screen{kind: screenJoin, fp: j.Fingerprint, join: &joinPick{isNew: true, newName: j.Name}})
}

// pressJoin handles a key on the panel of a join request: j/k move,
// enter or space picks, y approves, n denies.
func (m *Model) pressJoin(s *screen, key string) {
	members, grants := m.joinOptions()
	all := append(slices.Clone(members), grants...)
	s.cursor = clamp(s.cursor, len(all))
	step := func(d int) {
		for i := s.cursor + d; i >= 0 && i < len(all); i += d {
			if !all[i].disabled {
				s.cursor = i
				return
			}
		}
	}
	switch key {
	case "j", "down":
		step(1)
	case "k", "up":
		step(-1)
	case "enter", "space":
		o := all[s.cursor]
		switch {
		case o.isNew && s.join.isNew:
			m.push(screen{kind: screenMemberName})
			m.input.SetValue(s.join.newName)
			m.input.CursorEnd()
		case o.isNew:
			s.join.isNew, s.join.member = true, ""
		case o.member != "":
			s.join.isNew, s.join.member = false, o.member
		case o.none:
			s.join.sameAs = ""
		default:
			s.join.sameAs = o.sameAs
		}
	case "y":
		m.approve(s)
	case "n":
		j, ok := m.joinByFingerprint(s.fp)
		if !ok {
			return
		}
		p, _ := m.selectedProject()
		notes, err := m.b.Deny(p.ID, s.fp)
		m.notes(notes)
		if err != nil {
			m.fail(err)
			return
		}
		m.log(markWrote, "Denied the join request of %s", j.Name)
		m.close()
		m.reread()
	}
}

// pickedMember is the Member the panel of a join request approves into.
func (s *screen) pickedMember() string {
	if s.join.isNew {
		return s.join.newName
	}
	return s.join.member
}

// approve approves the join request of screen s as picked there.
func (m *Model) approve(s *screen) {
	j, ok := m.joinByFingerprint(s.fp)
	if !ok {
		return
	}
	p, _ := m.selectedProject()
	member := s.pickedMember()
	notes, err := m.b.Approve(p.ID, Approval{Fingerprint: s.fp, Member: member, SameAs: s.join.sameAs})
	m.notes(notes)
	if err != nil {
		m.fail(err)
		return
	}
	m.log(markWrote, "Approved %s as a machine of %s", j.Name, member)
	m.close()
	m.reread()
}

// memberAdmin reports whether the Member called name is an Admin.
func (m *Model) memberAdmin(name string) bool {
	p, _ := m.selectedProject()
	return slices.ContainsFunc(p.Members, func(mb Member) bool { return mb.Name == name && mb.Admin })
}

// tellJoins puts in Activity the join requests that arrived since before.
func (m *Model) tellJoins(before, now World) {
	was := map[string]bool{}
	for _, p := range before.Projects {
		for _, j := range p.Joins {
			was[p.ID+"/"+j.Fingerprint] = true
		}
	}
	for _, p := range now.Projects {
		for _, j := range p.Joins {
			if !was[p.ID+"/"+j.Fingerprint] {
				m.log(markJoin, "%s asks to join %s · fingerprint %s", j.Name, p.Slug, short(j.Fingerprint))
			}
		}
	}
}

// short is the start of a fingerprint, as lists show it.
func short(fp string) string {
	return fp[:min(len(fp), 16)]
}

// state says how a Machine stands, for its row and its panel: online or
// since when offline, how far behind, an older kith.
func (m Model) state(mc Machine) []string {
	var out []string
	switch {
	case mc.Revoked:
		return []string{"revoked"}
	case mc.Self:
	case mc.Online:
		out = append(out, "online")
	case !mc.Seen.IsZero():
		out = append(out, "offline "+ago(mc.Seen, m.now()))
	default:
		out = append(out, "never seen")
	}
	switch {
	case mc.Self:
	case mc.Behind > 0:
		out = append(out, fmt.Sprintf("%d behind", mc.Behind))
	case mc.Behind == 0 && mc.Online:
		out = append(out, "in sync")
	}
	return out
}

// role names the role of mc's Member.
func role(mc Machine) string {
	if mc.Admin {
		return "Admin"
	}
	return "Member"
}

// reads says whether mc reads the Config c of the Project in view: ✓ with
// a Grant on it, ↳ as the root of a Branch config it has a Grant on, ⟳
// when revoked and its key not rotated yet, · otherwise.
func (m Model) reads(mc Machine, c Config) string {
	switch {
	case slices.Contains(mc.Grants, c.Name):
		return styleFocused.Render("✓")
	case slices.Contains(mc.Rotate, c.Name):
		return styleWarn.Render("⟳ rotate")
	}
	p, _ := m.selectedProject()
	for _, b := range p.Configs {
		if b.Root == c.Name && slices.Contains(mc.Grants, b.Name) {
			return styleFaint.Render("↳")
		}
	}
	return styleFaint.Render("·")
}

// machineMark is the mark of a Machine's row: ★ for this one, ● online, ○
// offline, ✕ revoked.
func machineMark(mc Machine) string {
	switch {
	case mc.Self:
		return styleFocused.Render("★")
	case mc.Revoked:
		return styleError.Render("✕")
	case mc.Online:
		return styleFocused.Render("●")
	}
	return styleFaint.Render("○")
}

// machineLines are the body of the Machines tab, width wide and height
// high: this Machine first, set apart from the others.
func (m Model) machineLines(width, height int) []string {
	rs := m.rows()
	if len(rs) == 0 {
		return []string{styleFaint.Render(" no machines")}
	}
	_, c, ok := m.selectedConfig()
	nw := 20
	for _, r := range rs {
		name := r.m.Name
		if r.join != nil {
			name = r.join.Name
		}
		nw = max(nw, len(name)+6)
	}
	readsHead := ""
	if ok {
		readsHead = "READS " + c.Name
	}
	rw := max(10, len(readsHead))
	// Cursor, name, state, reads, then a margin off the edge: the state
	// gives way.
	const margin = 2
	sw := max(8, width-2-nw-2-2-rw-margin)
	lines := []string{
		"  " + styleFaint.Render(pad("MACHINE", nw)+"  "+pad("STATE", sw)+"  "+readsHead),
		"  " + styleBorder.Render(strings.Repeat("─", max(0, min(nw+2+sw+2+rw, width-2)))),
	}
	var body []string
	at := 0
	for i, r := range rs {
		selected := i == m.machine
		if selected {
			at = len(body)
		}
		var name, state, reads string
		switch {
		case r.invite:
			p, _ := m.selectedProject()
			name = styleKey.Render("+") + " invite a machine"
			state = styleFaint.Render(liveLine(p, m.now()))
			reads = styleFaint.Render("enter")
		case r.join != nil:
			name = styleWarn.Render("◆") + " " + r.join.Name
			state = "wants to join"
			reads = styleFaint.Render("y approve")
		default:
			mc := r.m
			n := mc.Name
			if selected {
				n = styleBold.Render(n)
			}
			name = machineMark(mc) + " " + n
			if mc.Self {
				name += " " + styleFocused.Render("you")
			}
			state = m.stateStyled(mc)
			if ok {
				reads = m.reads(mc, c)
			}
		}
		body = append(body, cursor(pad(name, nw)+"  "+pad(fit(state, sw), sw)+"  "+reads, selected))
		if r.join == nil && !r.invite && r.m.Self && len(rs) > 1 {
			// Dashed: a break among the rows, not the header's rule.
			body = append(body, "  "+styleBorder.Render(strings.Repeat("┄", max(0, min(nw+2+sw+2+rw, width-2)))))
		}
	}
	top, end := window(len(body), at, height-len(lines))
	return append(lines, body[top:end]...)
}

// stateStyled is the state of mc as its row shows it: the Member faint, an
// Admin bold, an older kith in the warning colour.
func (m Model) stateStyled(mc Machine) string {
	parts := []string{styleFaint.Render(mc.Member)}
	if mc.Admin {
		parts = append(parts, styleBold.Render("Admin"))
	}
	for _, s := range m.state(mc) {
		parts = append(parts, styleFaint.Render(s))
	}
	if mc.Old && mc.Version != "" {
		parts = append(parts, styleWarn.Render("kith "+mc.Version))
	}
	return strings.Join(parts, styleFaint.Render(" · "))
}

// machinePanelLines are the panel of a Machine: who and how it is, then
// its Grants as a tree of the Configs listed.
func (m Model) machinePanelLines(s screen, width int) (string, []string) {
	mc, ok := m.machineByFingerprint(s.fp)
	if !ok {
		return "Machine", []string{styleFaint.Render("no longer in this project")}
	}
	title := ansiStrip(machineMark(mc)) + " " + mc.Name
	who := mc.Member + " · " + role(mc)
	if mc.Self {
		who += " · this machine"
	}
	lines := []string{who}
	state := m.state(mc)
	if mc.Version != "" {
		v := "kith " + mc.Version
		if mc.Old {
			v = styleWarn.Render(v)
		}
		state = append(state, v)
	}
	if len(state) > 0 {
		lines = append(lines, strings.Join(state, " · "))
	}
	if mc.Addr != "" {
		lines = append(lines, mc.Addr)
	}
	lines = append(lines, styleFaint.Render("fingerprint"))
	lines = append(lines, wrapCells(mc.Fingerprint, width)...)
	lines = append(lines, "")
	hint := "⏎/␣ toggles"
	if mc.Self {
		hint = "read only"
	}
	lines = append(lines, titledRule("GRANTS", hint, width))
	cs := m.configs()
	for i, c := range cs {
		granted := slices.Contains(mc.Grants, c.Name)
		// Read only: marks as in the READS column, not boxes to tick, and
		// what it has no Grant on faint.
		var l string
		switch {
		case !mc.Self && granted:
			l = "[x] " + c.Name
		case !mc.Self:
			l = "[ ] " + c.Name
		case granted:
			l = styleFocused.Render("✓") + " " + c.Name
		default:
			l = styleFaint.Render("· " + c.Name)
		}
		if c.Root != "" {
			branch := "├─ "
			if i+1 == len(cs) || cs[i+1].Root != c.Root {
				branch = "└─ "
			}
			l = " " + branch + l
		}
		if slices.Contains(mc.Rotate, c.Name) {
			l += "  " + styleWarn.Render("⟳ key rotation pending")
		}
		if c.Archived {
			l = styleFaint.Render(ansiStrip(l) + " archived")
		}
		if mc.Self {
			// No cursor: there is nothing to pick.
			lines = append(lines, "  "+l)
			continue
		}
		lines = append(lines, cursor(l, i == clamp(s.cursor, len(cs))))
	}
	return title, lines
}

// joinPanelLines are the panel of a join request: what to check it against,
// then the Member to approve it as and the Grants to give it.
func (m Model) joinPanelLines(s screen, width int) (string, []string) {
	j, ok := m.joinByFingerprint(s.fp)
	if !ok {
		return "Join request", []string{styleFaint.Render("no longer pending")}
	}
	p, _ := m.selectedProject()
	whois := j.WhoIs
	if whois == "" {
		whois = "unknown to the tailnet"
	}
	lines := []string{"whois " + whois}
	from := []string{}
	if j.Addr != "" {
		from = append(from, "from "+j.Addr)
	}
	if j.Version != "" {
		from = append(from, "kith "+j.Version)
	}
	if !j.Filed.IsZero() {
		from = append(from, "asked "+ago(j.Filed, m.now()))
	}
	if len(from) > 0 {
		lines = append(lines, strings.Join(from, " · "))
	}
	lines = append(lines, styleFaint.Render("fingerprint · check it with whoever asked"))
	lines = append(lines, wrapCells(j.Fingerprint, width)...)
	lines = append(lines, "")

	members, grants := m.joinOptions()
	pick := func(on bool) string {
		if on {
			return "(•) "
		}
		return "( ) "
	}
	lines = append(lines, titledRule("APPROVE AS", "enter picks", width))
	for i, o := range members {
		var l string
		switch {
		case o.isNew:
			l = pick(s.join.isNew) + "new Member " + s.join.newName
		case o.disabled:
			l = styleFaint.Render(pick(false) + o.member + "  your Member")
		default:
			l = pick(!s.join.isNew && s.join.member == o.member) + o.member
			if m.memberAdmin(o.member) {
				l += "  " + styleWarn.Render("gives Admin")
			}
		}
		lines = append(lines, cursor(l, i == s.cursor))
	}
	lines = append(lines, "", titledRule("GRANTS", "", width))
	for i, o := range grants {
		l := pick(s.join.sameAs == "") + "no Grants"
		if !o.none {
			mc, _ := m.machineByFingerprint(o.sameAs)
			l = pick(s.join.sameAs == o.sameAs) + "same Grants as " + mc.Name
		}
		lines = append(lines, cursor(l, len(members)+i == s.cursor))
	}
	lines = append(lines, "")
	if member := s.pickedMember(); !s.join.isNew && m.memberAdmin(member) {
		warn := member + " is an Admin Member: approving gives this machine Admin rights in " + p.Slug
		for _, l := range strings.Split(ansi.Wrap(warn, max(1, width), ""), "\n") {
			lines = append(lines, styleWarn.Render(l))
		}
		lines = append(lines, "")
	}
	lines = append(lines, styleKey.Render("y")+" approve  "+styleKey.Render("n")+" deny")
	return styleWarn.Render("◆") + " " + j.Name, lines
}
