package tui

import (
	"fmt"
	"regexp"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// render draws the whole screen, top to bottom: header, tabs, the body
// with the panel on its right when open, Activity and the key bar, each
// set apart by a rule.
func (m Model) render() string {
	if m.width == 0 || m.height == 0 {
		return ""
	}
	if m.err != nil {
		return "kith: " + m.err.Error() + "\n\nq to quit"
	}
	activity := m.activityPane()
	if m.noProjects() {
		return m.renderJoinOnly(activity)
	}
	// The header and the key bar take a row each; the body, a box with the
	// tabs on its border, takes the rest, Activity's box under it.
	body := max(3, m.height-len(activity)-2)

	lines := []string{fit(m.header(), m.width)}
	// The panel, a box of its own, takes the right of the body; the list
	// stays on its left. A popup floats over the screen under it, which the
	// panel shows.
	top := m.top()
	if top != nil && top.kind == screenCopy {
		top = &m.panel[len(m.panel)-2]
	}
	lw := m.width
	if s := top; s != nil {
		lw = max(32, m.width*11/20)
		if s.kind == screenHistory || s.kind == screenChange || s.kind == screenConfirm {
			// Rows of a history or a log are long; the list keeps its keys.
			lw = max(32, m.width*2/5)
		}
	}
	// The keys go to the panel when there is one, else to the list: that
	// box is lit. A sheet or a popup floating over them takes the keys, so
	// then none is.
	floating := m.sheet.open || (m.top() != nil && m.top().kind == screenCopy)
	var list []string
	switch m.tab {
	case tabSecrets:
		list = m.secretsLines(lw-2, body-2)
	case tabMachines:
		list = m.machineLines(lw-2, body-2)
	}
	listLit := top == nil && !floating
	left := boxed(m.tabs(listLit), "", list, lw, body, 0, listLit)
	if s := top; s != nil {
		right := m.panelPane(*s, m.width-lw, body, true, !floating)
		for i := range body {
			lines = append(lines, left[i]+right[i])
		}
	} else {
		lines = append(lines, left...)
	}
	lines = append(lines, activity...)
	lines = append(lines, fit(m.footer(), m.width))
	if m.sheet.open {
		lines = m.sheetLines(lines)
	}
	if s := m.top(); s != nil && s.kind == screenCopy {
		// Under the code, inside the panel.
		bw := min(34, max(20, m.width-lw-6))
		lines = overlay(lines, m.copyBox(*s, bw), 4, lw+4, bw)
	}
	return strings.Join(lines, "\n")
}

// renderJoinOnly draws the TUI of a Machine with no Project yet: the
// screen to join one takes the whole body, under a header saying so.
func (m Model) renderJoinOnly(activity []string) string {
	lines := []string{fit(" "+styleBrand.Render("kith")+styleBorder.Render(" │ ")+styleFaint.Render("no project on this machine yet"), m.width)}
	body := max(3, m.height-len(activity)-2)
	if s := m.top(); s != nil {
		// With nothing under it, there is nothing to go back to.
		lines = append(lines, m.panelPane(*s, m.width, body, len(m.panel) > 1, true)...)
	}
	lines = append(lines, activity...)
	lines = append(lines, fit(m.footer(), m.width))
	return strings.Join(lines, "\n")
}

// at is lines[i], or "" past the end.
func at(lines []string, i int) string {
	if i < len(lines) {
		return lines[i]
	}
	return ""
}

func rule(width int) string { return styleBorder.Render(strings.Repeat("─", width)) }

// header names the Project and the Config in view on the left, each after
// the key that changes it, then the key that runs Named commands and the
// Config they run with; on the right who this Machine is in the Project,
// how many peers are online and when the Config last synced.
func (m Model) header() string {
	p, _ := m.selectedProject()
	_, c, ok := m.selectedConfig()
	// Each name follows the key that changes it, as the tabs do.
	l := " " + styleBrand.Render("kith") + styleBorder.Render(" │ ") +
		styleFaint.Render("[p]") + " " + p.Slug + " › " + styleFaint.Render("[c]") + " "
	run := []string{""}
	if ok {
		l += styleBold.Render(c.Name)
		if c.Root != "" {
			l += styleFaint.Render(" ↳ " + c.Root)
		}
		if c.Active {
			l += " " + styleFocused.Render("● active")
		}
		if b := badges(c); b != "" {
			l += "  " + styleWarn.Render(b)
		}
		if v := m.runVariants(p, c); v != nil {
			run = v
		}
	}
	var right []string
	if me, ok := m.self(); ok {
		role := "Member"
		if me.Admin {
			role = "Admin"
		}
		right = append(right, me.Member+"@"+me.Name+" · "+role)
	}
	if online, all := m.peers(); all > 0 {
		dot := styleFaint.Render("○")
		if online > 0 {
			dot = styleFocused.Render("●")
		}
		right = append(right, dot+fmt.Sprintf(" %d/%d peers", online, all))
	}
	if ok {
		synced := "never synced"
		if !c.LastSync.IsZero() {
			synced = "synced " + ago(c.LastSync, m.now())
		}
		right = append(right, styleFaint.Render(synced))
	}
	// A narrow terminal drops, one at a time: how many Named commands there
	// are, the sync, the peers, who this Machine is, then the Config the
	// commands run with. The Project, the Config and [r] run always show.
	full, short, bare := run[0], run[min(1, len(run)-1)], run[len(run)-1]
	n := len(right)
	stages := []struct {
		run   string
		right int
	}{{full, n}, {short, n}, {short, n - 1}, {short, n - 2}, {short, n - 3}, {bare, 0}}
	for _, st := range stages {
		left, r, gap := l+st.run, "", 0
		if k := max(0, st.right); k > 0 {
			r, gap = strings.Join(right[:k], "    ")+" ", 2
		}
		if ansi.StringWidth(left)+gap+ansi.StringWidth(r) <= m.width || st == stages[len(stages)-1] {
			if r == "" {
				return left
			}
			return pad(left, m.width-ansi.StringWidth(r)) + r
		}
	}
	return l
}

// badges says what needs someone in the log of c (PRD 15.3).
func badges(c Config) string {
	var tags []string
	if c.Conflicts > 0 {
		tags = append(tags, fmt.Sprintf("⚠%d", c.Conflicts))
	}
	if c.RotationPending {
		tags = append(tags, "⟳")
	}
	if c.Rejected > 0 {
		tags = append(tags, fmt.Sprintf("✖%d", c.Rejected))
	}
	if !c.Readable {
		tags = append(tags, "no Grant")
	}
	if c.Archived {
		tags = append(tags, "archived")
	}
	return strings.Join(tags, " ")
}

// tabs are the title of the box of the body, lit or not: each tab named
// by the key that opens it, the one open in the accent. Badges join them
// only for what needs someone.
func (m Model) tabs(lit bool) string {
	name := func(t tab, label string) string {
		l := fmt.Sprintf("[%d] %s", t+1, label)
		if t == m.tab {
			return styleTitle.Render(l)
		}
		return styleFaint.Render(l)
	}
	l := name(tabSecrets, "Secrets") + " " + borderStyle(lit).Render("──") + " " + name(tabMachines, "Machines")
	if p, _ := m.selectedProject(); len(p.Joins) > 0 {
		l += " " + styleWarn.Render(fmt.Sprintf("◆%d", len(p.Joins)))
	}
	return l
}

// cursor marks the row of the cursor in a list.
func cursor(line string, selected bool) string {
	if selected {
		return styleFocused.Render("▌") + " " + line
	}
	return "  " + line
}

const masked = "••••••••"

// secretsLines are the body of the Secrets tab, width wide and height
// high: what needs someone, then the keys, scrolled to the cursor.
func (m Model) secretsLines(width, height int) []string {
	_, c, ok := m.selectedConfig()
	if !ok {
		return []string{styleFaint.Render(" no configs")}
	}
	lines := m.banners(width)
	if len(lines) > 0 {
		lines = append(lines, "")
	}
	if m.secretsErr != nil {
		return append(lines, " "+styleWarn.Render(m.secretsErr.Error()))
	}
	if len(m.secrets.Keys) == 0 {
		return append(lines, styleFaint.Render(" no keys yet · a to add one"))
	}
	kw := 12
	for _, s := range m.secrets.Keys {
		kw = max(kw, len(s.Key))
	}
	// Only a Branch config has keys from elsewhere.
	branch := c.Root != ""
	from := 0
	if branch {
		from = 12
	}
	// Cursor, flag, key, value, from: the value gives way first.
	vw := max(8, min(40, width-5-kw-2-from))
	head := pad(fmt.Sprintf("KEY · %d", len(m.secrets.Keys)), kw) + "  " + pad("VALUE", vw)
	if branch {
		head += "  FROM"
	}
	// The header is faint, bold being the row of the cursor, and ruled
	// off from the rows as wide as the table.
	tw := kw + 2 + vw + from
	lines = append(lines,
		"     "+styleFaint.Render(head),
		"     "+styleBorder.Render(strings.Repeat("─", max(0, min(tw, width-6)))))
	top, end := window(len(m.secrets.Keys), m.key, height-len(lines))
	for i := top; i < end; i++ {
		s := m.secrets.Keys[i]
		selected, inherited := i == m.key, s.Inherited != ""
		// The row of the cursor is bold; a row a Branch config inherits is
		// faint, all of it.
		key := pad(s.Key, kw)
		switch {
		case selected:
			key = styleBold.Render(key)
		case inherited:
			key = styleFaint.Render(key)
		}
		value := shownStyled(s.Value, m.all || m.revealed[s.Key], vw, inherited)
		l := flag(s) + "  " + key + "  " + value
		if branch {
			from := source(s)
			if inherited {
				from = styleFaint.Render(from)
			}
			l = pad(l, 3+kw+2+vw) + "  " + from
		}
		lines = append(lines, cursor(l, selected))
	}
	return lines
}

// flag is the one-cell mark of a key that needs someone: in Conflict, or
// to rotate; a space when neither.
func flag(s Secret) string {
	switch {
	case s.Conflict:
		return styleWarn.Render("⚠")
	case s.Rotate:
		return styleWarn.Render("⟳")
	}
	return " "
}

// source says where a key's value comes from in a Branch config.
func source(s Secret) string {
	switch {
	case s.Inherited != "":
		return "↳ " + s.Inherited
	case s.Override:
		return "override"
	}
	return ""
}

// banners are the lines atop the Secrets tab, width wide, saying what
// needs someone in the Config in view, then, faint, in its Project (PRD
// 15.3). Each says what is wrong, and on its right the key to act.
func (m Model) banners(width int) []string {
	_, c, _ := m.selectedConfig()
	var out []string
	banner := func(mark, hint, format string, args ...any) {
		l := " " + styleWarn.Render(mark) + " " + fmt.Sprintf(format, args...)
		h := ""
		if hint != "" {
			h = "  " + styleFaint.Render(hint) + " "
		}
		// What is wrong matters more than the key: a narrow list drops it.
		if ansi.StringWidth(l)+ansi.StringWidth(h) > width {
			h = ""
		}
		hw := ansi.StringWidth(h)
		out = append(out, pad(fit(l, max(0, width-hw)), width-hw)+h)
	}
	var conflicts []string
	for _, s := range m.secrets.Keys {
		if s.Conflict {
			conflicts = append(conflicts, s.Key)
		}
	}
	if n := len(conflicts); n > 0 {
		if n > 3 {
			conflicts = append(conflicts[:3], "…")
		}
		banner("⚠", "enter on the key", "%d %s on %s · run uses the later write", n, plural(n, "Conflict", "Conflicts"), strings.Join(conflicts, ", "))
	}
	for _, r := range m.secrets.Rejected {
		banner("✖", "R review", "%d %s rejected from revoked machine %s", r.Count, plural(r.Count, "Change", "Changes"), r.Machine)
	}
	rotate := 0
	for _, s := range m.secrets.Keys {
		if s.Rotate {
			rotate++
		}
	}
	switch {
	case c.RotationPending:
		banner("⟳", "", "key rotation pending after a revocation · %d %s to rotate", rotate, plural(rotate, "key", "keys"))
	case rotate > 0:
		banner("⟳", "set, then kith secrets unflag", "%d %s to rotate at the source", rotate, plural(rotate, "key", "keys"))
	}
	if len(m.secrets.Missing) > 0 {
		banner("!", "", "requires (kith.yaml) missing: %s", strings.Join(m.secrets.Missing, ", "))
	}
	if n := m.secrets.Frozen; n > 0 {
		banner("❄", "kith self-update", "%d %s written by a newer kith; frozen before them", n, plural(n, "Change", "Changes"))
	}
	p, _ := m.selectedProject()
	for _, w := range p.Warnings {
		out = append(out, styleFaint.Render(" · "+w))
	}
	return out
}

func plural(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

// panelPane draws screen s of the panel in a box width wide and height
// high, its title on the border, and esc back if back; lit when the keys
// go to it.
func (m Model) panelPane(s screen, width, height int, back, lit bool) []string {
	title, body := m.screenLines(s, width-4, height-2)
	hint := ""
	if back {
		hint = "esc back"
	}
	// The title in the accent: bold alone is the row of the cursor.
	return boxed(styleTitle.Render(title), hint, body, width, height, 1, lit)
}

// screenLines are the title and the lines of screen s, width wide and in
// height rows.
func (m Model) screenLines(s screen, width, height int) (string, []string) {
	where := m.whereSpaced()
	ask := func(title, question, help string) (string, []string) {
		return title, []string{question, "", m.input.View(), "", styleFaint.Render(help)}
	}
	switch s.kind {
	case screenKey:
		return m.keyLines(s, width)
	case screenEdit:
		return ask("Edit "+s.key, "Edit "+s.key+" in "+where, "enter save as a new Change · esc cancel")
	case screenAddKey:
		return ask("Add key", "New key in "+where, "enter next · esc cancel")
	case screenAddValue:
		return ask("Add key", "Value for "+s.key+" in "+where+" (a value or ${project.config.KEY})", "enter save as a new Change · esc cancel")
	case screenResolveValue:
		p, _ := m.selectedProject()
		return ask("Resolve "+s.key, "New value for "+s.key+" in "+p.Slug+" / "+s.conflict.InName+", settling its Conflict", "enter save as a new Change · esc back")
	case screenUnset:
		return "Unset " + s.key, []string{
			"Unset " + s.key + " in " + where + "?", "",
			styleFaint.Render("Other machines see it once they sync; history keeps the old value."), "",
			styleKey.Render("y") + " unset  " + styleKey.Render("n") + " cancel",
		}
	case screenHistory:
		return m.historyLines(s, width, height)
	case screenChange:
		return m.changeLines(s, width)
	case screenConfirm:
		return m.confirmLines(s)
	case screenConfigs:
		return m.configLines(s)
	case screenProjects:
		return m.projectLines(s)
	case screenMachine:
		return m.machinePanelLines(s, width)
	case screenJoin:
		return m.joinPanelLines(s, width)
	case screenMemberName:
		return ask("New Member", "Name of the new Member", "enter save · esc back")
	case screenInvite:
		return m.inviteLines(s, width)
	case screenRevokeInvites:
		return m.revokeLines(width)
	case screenJoinCode:
		return m.joinCodeLines(s, width)
	case screenJoinWait:
		return m.joinWaitLines(s, width)
	case screenJoinDone:
		return m.joinDoneLines(s, width)
	case screenAsk:
		lines := append([]string{styleBold.Render(s.ask.Title), ""}, s.ask.Lines...)
		return "Confirm", append(lines, "", styleKey.Render("y")+" write as a new Change  "+styleKey.Render("n")+" cancel")
	}
	return "", nil
}

// keyLines are the screen of a key: where its value comes from, the value,
// its Conflict to settle, then its history.
func (m Model) keyLines(s screen, width int) (string, []string) {
	_, cfg, _ := m.selectedConfig()
	sec, ok := m.secret(s.key)
	if !ok {
		return s.key, []string{styleFaint.Render("no longer in " + cfg.Name)}
	}
	from := "in " + cfg.Name
	switch {
	case sec.Inherited != "":
		from = "↳ inherited from " + sec.Inherited
	case sec.Override:
		from = "in " + cfg.Name + ", over its root"
	}
	var flags []string
	if sec.Conflict {
		flags = append(flags, "⚠ conflict")
	}
	if sec.Rotate {
		flags = append(flags, "⟳ rotate")
	}
	lines := []string{from}
	if len(flags) > 0 {
		lines[0] += "  " + styleWarn.Render(strings.Join(flags, "  "))
	}
	// The value wraps to the panel, every cell of it, spaces too: a
	// secret read off the screen must be the secret.
	reveal := s.reveal || m.all || m.revealed[s.key]
	lines = append(lines, "")
	for _, l := range strings.Split(ansi.Hardwrap(shown(sec.Value, false, reveal), max(1, width), true), "\n") {
		lines = append(lines, valueStyle(sec.Value, reveal, false).Render(l))
	}
	lines = append(lines, "")
	if c := s.conflict; c != nil {
		where := c.InName
		if c.InName != cfg.Name {
			where += ", which " + cfg.Name + " inherits it from"
		}
		lines = append(lines,
			titledRule("KEEP ONE", "Conflict on "+where, width),
			styleFaint.Render("Concurrent Changes wrote different values; run uses the first meanwhile."),
		)
		for i, v := range c.Values {
			l := fit(shown(v.Value, v.Unset, s.reveal), 16) + "  " + v.Machine + " · " + ago(v.Time, m.now())
			if i == 0 {
				l += "  (in use)"
			}
			lines = append(lines, cursor(l, i == s.cursor))
		}
		lines = append(lines, cursor("+ enter a new value…", s.cursor == len(c.Values)), "")
	}
	lines = append(lines, titledRule("History", "", width))
	switch {
	case s.historyErr != nil:
		lines = append(lines, styleFaint.Render(s.historyErr.Error()))
	case len(s.history) == 0:
		lines = append(lines, styleFaint.Render("no changes"))
	}
	for _, h := range s.history {
		lines = append(lines, m.changeBlock(h, false, s.reveal, false, width)...)
	}
	return s.key, lines
}

// shown is a value as a screen shows it: masked unless revealed or made
// only of references, which name a secret but hold none.
func shown(v string, unset, reveal bool) string {
	switch {
	case unset:
		return "(unset)"
	case reveal, onlyReferences(v):
		return oneLine(v)
	}
	return masked
}

// shownStyled is value v as shown in width cells, coloured by what shows:
// masked faint, references magenta, a revealed value in the plain colour
// so it stands out of the masked ones, unless faint is set.
func shownStyled(v string, reveal bool, width int, faint bool) string {
	return valueStyle(v, reveal, faint).Render(fit(shown(v, false, reveal), width))
}

// valueStyle is the style of value v as shown: see shownStyled.
func valueStyle(v string, reveal, faint bool) lipgloss.Style {
	switch {
	case onlyReferences(v):
		return styleRef
	case !reveal, faint:
		return styleFaint
	}
	return lipgloss.NewStyle()
}

// reference is a reference to a key, as written in a value.
var reference = regexp.MustCompile(`\$\{[^}]*\}`)

// onlyReferences reports whether v is one or more references and nothing
// else: "${shared.prd.DSN}" shows, "postgres://u:${shared.prd.PW}@db" not.
func onlyReferences(v string) bool {
	return v != "" && strings.TrimSpace(reference.ReplaceAllString(v, "")) == ""
}

func (m Model) historyLines(s screen, width, height int) (string, []string) {
	h := s.hist
	if len(h.rows) == 0 {
		return h.title, []string{styleFaint.Render("no changes")}
	}
	blocks := make([][]string, len(h.rows))
	for i, r := range h.rows {
		blocks[i] = m.changeBlock(r, h.key == "", s.reveal, i == h.cursor, width)
	}
	// Scroll by Change: the one of the cursor whole, near the middle.
	c := clamp(h.cursor, len(blocks))
	first, last, used := c, c, len(blocks[c])
	for first > 0 && used+len(blocks[first-1]) <= max(height/2, len(blocks[c])) {
		first--
		used += len(blocks[first])
	}
	for last+1 < len(blocks) && used+len(blocks[last+1]) <= height {
		last++
		used += len(blocks[last])
	}
	for first > 0 && used+len(blocks[first-1]) <= height {
		first--
		used += len(blocks[first])
	}
	var lines []string
	for _, b := range blocks[first : last+1] {
		lines = append(lines, b...)
	}
	return h.title, lines
}

// changeBlock draws Change r of a key's history, or of a log when log is
// set, width wide: what it did after its hash, then, faint below, when,
// who and what else is known of it. Nothing is cut: a long line wraps
// under the first, a value cell by cell so it reads as written.
func (m Model) changeBlock(r Change, log, reveal, selected bool, width int) []string {
	var what string
	switch {
	case log:
		what = r.Text
	case r.Writes:
		what = r.Op + " " + shown(r.Value, r.Unset, reveal)
	default:
		what = r.Op
	}
	when := "unknown time"
	if !r.Time.IsZero() {
		when = ago(r.Time, m.now())
	}
	meta := []string{when, r.Machine}
	if r.Source != "" {
		meta = append(meta, r.Source)
	}
	meta = append(meta, r.Notes...)
	if r.Status != "" && r.Status != "valid" {
		meta = append(meta, r.Status)
	}
	faint := r.Project || r.Status == "rejected"

	// Cursor, hash, two spaces: what follows hangs under the hash.
	indent := strings.Repeat(" ", 2+ansi.StringWidth(r.Short)+2)
	room := max(1, width-len(indent))
	hash := r.Short
	if selected {
		hash = styleBold.Render(hash)
	}
	var out []string
	for i, l := range strings.Split(ansi.Hardwrap(what, room, true), "\n") {
		if faint {
			l = styleFaint.Render(l)
		}
		if i == 0 {
			out = append(out, cursor(hash+"  "+l, selected))
		} else {
			out = append(out, indent+l)
		}
	}
	for _, l := range pack(meta, " · ", room) {
		out = append(out, indent+metaStyled(l, r.Status))
	}
	return out
}

// pack joins parts with sep into lines of at most width cells, breaking
// only between parts; a part wider than a line wraps on its own.
func pack(parts []string, sep string, width int) []string {
	var out []string
	line := ""
	for _, p := range parts {
		switch {
		case line == "":
			line = p
		case ansi.StringWidth(line+sep+p) <= width:
			line += sep + p
		default:
			out, line = append(out, line), p
		}
		if ansi.StringWidth(line) > width {
			wrapped := strings.Split(ansi.Wrap(line, width, ""), "\n")
			out, line = append(out, wrapped[:len(wrapped)-1]...), wrapped[len(wrapped)-1]
		}
	}
	return append(out, line)
}

// metaStyled is a line of what is known of a Change, faint, its status
// other than valid in the warning colour.
func metaStyled(l, status string) string {
	if status == "" || status == "valid" || !strings.Contains(l, status) {
		return styleFaint.Render(l)
	}
	before, after, _ := strings.Cut(l, status)
	return styleFaint.Render(before) + styleWarn.Render(status) + styleFaint.Render(after)
}

func (m Model) changeLines(s screen, width int) (string, []string) {
	h := s.hist
	r := h.rows[clamp(h.cursor, len(h.rows))]
	lines := append(m.changeBlock(r, true, false, false, width), "")
	if len(r.Keys) == 0 {
		lines = append(lines, styleFaint.Render("touches no key"))
	}
	for _, k := range r.Keys {
		lines = append(lines, "  "+pad(k.Op, 9)+" "+k.Key)
	}
	return "Change " + r.Short, lines
}

func (m Model) confirmLines(s screen) (string, []string) {
	p := s.plan
	lines := []string{styleBold.Render(p.Title), ""}
	width := 0
	for _, r := range p.Restores {
		width = max(width, len(r.Key))
	}
	for _, r := range p.Restores {
		l := "  " + pad(r.Key, width) + "  " + shown(r.From, r.FromUnset, s.reveal) + "  →  " + shown(r.To, r.ToUnset, s.reveal)
		if r.ToUnset && r.Inherit != "" {
			l += styleFaint.Render("  inherits " + r.Inherit + "'s value")
		}
		if r.Conflict {
			l += styleFaint.Render("  resolves its Conflict")
		}
		lines = append(lines, l)
	}
	var warned bool
	for _, r := range p.Restores {
		if r.Flagged {
			if !warned {
				lines, warned = append(lines, ""), true
			}
			lines = append(lines, styleWarn.Render("⟳ "+r.Key+": restores a value flagged for rotation; it is flagged again"))
		}
	}
	lines = append(lines, "", styleKey.Render("y")+" write as a new Change  "+styleKey.Render("v")+" reveal  "+styleKey.Render("n")+" cancel")
	return "Confirm", lines
}

// configLines are the Config picker: the Configs as a tree, each root then
// its Branch configs, the Active one marked ●.
func (m Model) configLines(s screen) (string, []string) {
	cs := m.configs()
	if len(cs) == 0 {
		return "Configs", []string{styleFaint.Render("no configs")}
	}
	var lines []string
	for i, c := range cs {
		name := c.Name
		if c.Root != "" {
			branch := "├─ "
			if i+1 == len(cs) || cs[i+1].Root != c.Root {
				branch = "└─ "
			}
			name = " " + branch + c.Name
		}
		active := "  "
		if c.Active {
			active = "● "
		}
		l := active + pad(name, 18)
		if b := badges(c); b != "" {
			l += " " + styleWarn.Render(b)
		}
		if c.Archived {
			l = styleFaint.Render(ansi.Strip(l))
		}
		lines = append(lines, cursor(l, i == clamp(s.cursor, len(cs))))
	}
	return "Configs", lines
}

func (m Model) projectLines(s screen) (string, []string) {
	ps := m.projects()
	var lines []string
	for i, p := range ps {
		l := pad(p.Slug, 16)
		if p.Setup != "" {
			l += " " + styleFaint.Render(p.Setup)
		}
		if p.Archived {
			l = styleFaint.Render(p.Slug + " archived")
		}
		lines = append(lines, cursor(l, i == clamp(s.cursor, len(ps)+1)))
	}
	lines = append(lines, "", cursor(styleKey.Render("+")+" join a project with an invite", s.cursor >= len(ps)))
	return "Projects", lines
}

// oneLine keeps a multi-line value on one row.
func oneLine(v string) string {
	return strings.NewReplacer("\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(v)
}

// activityPane is the box of Activity, the width of the screen: the two
// latest events, newest first; with L more of them. It is never lit: no
// key goes to it.
func (m Model) activityPane() []string {
	n, hint := 2, ""
	switch {
	case m.wide:
		n, hint = max(2, min(8, m.height/4)), "L fold"
	case len(m.activity) > n:
		hint = "L more"
	}
	width := m.width - 2
	var out []string
	events := m.activity[max(0, len(m.activity)-n):]
	for i := len(events) - 1; i >= 0; i-- {
		e := events[i]
		text := e.text
		if e.mark == markError {
			text = styleError.Render(text)
		}
		// The time is the minute, at the end: the event reads first.
		at := " " + styleFaint.Render(e.at.Format("15:04")) + " "
		l := " " + markStyle(e.mark).Render(string(e.mark)) + " " + text
		out = append(out, pad(fit(l, width-ansi.StringWidth(at)), width-ansi.StringWidth(at))+at)
	}
	if len(m.activity) == 0 {
		out = append(out, styleFaint.Render(" nothing yet this session"))
	}
	// The box keeps its height, so the body does not jump.
	return boxed(styleBold.Render("Activity"), hint, out, m.width, n+2, 0, false)
}

// markStyle colours the mark of an event: writes in the accent, what needs
// someone as the badges, errors in red, notes faint.
func markStyle(k mark) lipgloss.Style {
	switch k {
	case markWrote:
		return styleFocused
	case markSync:
		return styleKey
	case markConflict, markRejected, markRotate, markJoin:
		return styleWarn
	case markError:
		return styleError
	}
	return styleFaint
}

// titledRule is a rule width wide with title on its left and hint, if
// any, on its right: "─ Activity ──── L more ─".
func titledRule(title, hint string, width int) string {
	left := styleBorder.Render("─ ") + styleBold.Render(title) + " "
	right := ""
	if hint != "" {
		right = " " + styleFaint.Render(hint) + styleBorder.Render(" ─")
	}
	fill := max(0, width-ansi.StringWidth(left)-ansi.StringWidth(right))
	return left + styleBorder.Render(strings.Repeat("─", fill)) + right
}

// footer is the key bar: on the left the keys of what is in front, on
// the right the keys that work everywhere and a newer kith if there is one.
// Each key is in the key colour, what it does faint; a narrow bar drops the
// common keys first.
// hint is a key of the key bar and what it does.
type hint struct{ key, does string }

func (m Model) footer() string {
	common := true
	var own []hint
	switch s := m.top(); {
	// The sheet takes every key; in a session, all but its own go to the
	// command.
	case m.sheet.open && m.sheet.view != nil:
		close := "stop & close"
		if _, ended := m.sheet.view.s.Exit(); ended {
			close = "close"
		}
		own, common = []hint{{"[ ]", "session"}, {"x", close}, {"esc", "list"}}, false
	case m.sheet.open && m.sheet.filtering:
		own, common = []hint{{"type", "filter"}, {"↑↓", "move"}, {"enter", "run"}, {"esc", "clear"}}, false
	case m.sheet.open && m.sheet.pane == paneSessions:
		own, common = []hint{{"j/k", "move"}, {"enter", "open"}, {"x", "stop & close"}, {"tab", "commands"}, {"esc/r", "hide"}, {"q", "quit"}}, false
	case m.sheet.open:
		own = []hint{{"j/k", "move"}, {"enter", "run"}, {"/", "filter"}}
		if len(m.sessions) > 0 {
			own = append(own, hint{"tab", "sessions"})
		}
		if m.sheet.filter != "" {
			own = append(own, hint{"esc", "clear"}, hint{"r", "hide"})
		} else {
			own = append(own, hint{"esc/r", "hide"})
		}
		own, common = append(own, hint{"q", "quit"}), false
	case s == nil && m.tab == tabSecrets:
		own = []hint{{"enter", "open"}, {"e", "edit"}, {"a", "add"}, {"d", "unset"}, {"v/V", "reveal"}, {"h/H", "history/log"}, {"c", "config"}, {"p", "project"}}
	case s == nil:
		own = []hint{{"j/k", "move"}, {"enter", "open"}}
		if m.isAdmin() {
			own = append(own, hint{"i", "invite"})
		}
		r, ok := m.selectedRow()
		switch _, c, picked := m.selectedConfig(); {
		case ok && r.invite:
			own = []hint{{"j/k", "move"}, {"enter", "invite a machine"}}
		case ok && r.join != nil:
			own = append(own, hint{"y", "approve"})
		case picked:
			own = append(own, hint{"space", "grant/revoke " + c.Name})
		}
		own = append(own, hint{"c", "config"}, hint{"p", "project"}, hint{"1-2", "tab"})
	case s.kind == screenMachine:
		// j/k move and x ticks too, unsaid.
		own = []hint{{"↑↓", "move"}, {"⏎/␣", "grant/revoke"}, {"esc", "back"}}
		if mc, ok := m.machineByFingerprint(s.fp); ok && mc.Self {
			own = []hint{{"esc", "back"}}
		}
	case s.kind == screenJoin:
		own = []hint{{"j/k", "move"}, {"enter", "pick"}, {"y", "approve"}, {"n", "deny"}, {"esc", "back"}}
	case s.kind == screenInvite:
		own = m.inviteFooter(*s)
	case s.kind == screenCopy:
		own, common = []hint{{"j/k", "move"}, {"enter", "copy"}, {"esc", "cancel"}}, false
	case s.kind == screenRevokeInvites:
		own, common = []hint{{"y", "revoke"}, {"n", "cancel"}}, false
	case s.kind == screenJoinCode:
		own, common = []hint{{"paste", "code"}, {"enter", "ask to join"}}, false
		if !m.noProjects() || len(m.panel) > 1 {
			own = append(own, hint{"esc", "back"})
		}
		own = append(own, hint{"ctrl+c", "quit"})
	case s.kind == screenJoinWait:
		own = []hint{{"esc", "stop waiting"}}
	case s.kind == screenJoinDone:
		own, common = []hint{{"y", "install the Agent"}, {"n", "not now"}}, false
	case s.kind == screenAsk:
		own, common = []hint{{"y", "write as a new Change"}, {"n", "cancel"}}, false
	case s.kind == screenKey && s.conflict != nil:
		own = []hint{{"j/k", "pick"}, {"enter", "keep"}, {"e", "edit"}, {"v", "reveal"}, {"h", "history"}, {"esc", "close"}}
	case s.kind == screenKey:
		own = []hint{{"e", "edit"}, {"d", "unset"}, {"v", "reveal"}, {"h", "history"}, {"esc", "close"}}
	case s.kind == screenHistory:
		own = []hint{{"j/k", "move"}, {"v", "reveal"}, {"enter", "keys"}, {"r", "rollback to it"}, {"R", "reapply"}, {"esc", "back"}}
	case s.kind == screenChange:
		own = []hint{{"esc", "back"}}
	case s.kind == screenConfigs:
		own = []hint{{"j/k", "move"}, {"enter", "view"}, {"space", "make Active"}, {"A", "archived"}, {"esc", "close"}}
	case s.kind == screenProjects:
		own = []hint{{"j/k", "move"}, {"enter", "view"}, {"A", "archived"}, {"esc", "close"}}
	// Screens asking something take every key: only theirs work.
	case s.kind == screenConfirm:
		own, common = []hint{{"y", "write as a new Change"}, {"v", "reveal"}, {"n", "cancel"}}, false
	case s.kind == screenUnset:
		own, common = []hint{{"y", "unset"}, {"n", "cancel"}}, false
	default:
		own, common = []hint{{"enter", "confirm"}, {"esc", "cancel"}}, false
	}
	render := func(hs []hint) string {
		var parts []string
		for _, h := range hs {
			parts = append(parts, styleKey.Render(h.key)+" "+styleFaint.Render(h.does))
		}
		return strings.Join(parts, "  ")
	}
	prefix := " "
	if m.syncing {
		prefix = " " + styleFaint.Render("syncing…") + "  "
	}
	left := prefix + render(own)
	notice := ""
	if u := m.world.Update; u != "" {
		notice = styleWarn.Render("kith "+u+" available") + " "
	}
	right := notice
	if common {
		right = render([]hint{{"s", "sync"}, {"L", "activity"}, {"q", "quit"}}) + " "
		if notice != "" {
			right += " " + notice
		}
		if ansi.StringWidth(left)+2+ansi.StringWidth(right) > m.width {
			right = notice
		}
	}
	rw := ansi.StringWidth(right)
	// Too narrow still: drop whole keys from the end, never half of one.
	for len(own) > 1 && ansi.StringWidth(left)+2+rw > m.width {
		own = own[:len(own)-1]
		left = prefix + render(own)
	}
	return pad(fit(left, max(0, m.width-rw-2)), m.width-rw) + right
}
