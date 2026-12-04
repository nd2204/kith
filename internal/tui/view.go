package tui

import (
	"fmt"
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

var (
	styleFocused  = lipgloss.NewStyle().Foreground(lipgloss.Color("2"))
	styleBorder   = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	styleSelected = lipgloss.NewStyle().Reverse(true)
	styleFaint    = lipgloss.NewStyle().Faint(true)
	styleBold     = lipgloss.NewStyle().Bold(true)
	styleWarn     = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	styleError    = lipgloss.NewStyle().Foreground(lipgloss.Color("1"))
	styleKey      = lipgloss.NewStyle().Foreground(lipgloss.Color("6"))
	// styleRef is a reference, ${...}: it points elsewhere, holds no secret.
	styleRef = lipgloss.NewStyle().Foreground(lipgloss.Color("5"))
	// styleBrand is the name atop the header, in the accent.
	styleBrand = lipgloss.NewStyle().Foreground(lipgloss.Color("2")).Bold(true)
	// styleTitle is the title of a panel: the accent too, set apart from
	// the bold of the row of the cursor.
	styleTitle = styleBrand
)

// fit cuts or pads s to exactly width cells.
func fit(s string, width int) string {
	if w := ansi.StringWidth(s); w > width {
		return ansi.Truncate(s, width, "…")
	} else {
		return s + strings.Repeat(" ", width-w)
	}
}

// pad pads s with spaces to width cells; it never cuts.
func pad(s string, width int) string {
	if w := ansi.StringWidth(s); w < width {
		return s + strings.Repeat(" ", width-w)
	}
	return s
}

// window returns the part of n rows to show in height rows so that row
// cursor is visible: the first row shown and the end.
func window(n, cursor, height int) (int, int) {
	if height <= 0 || n <= height {
		return 0, n
	}
	top := max(0, min(cursor-height/2, n-height))
	return top, top + height
}

// ago says how long before now t was, coarsely: "12s ago", "3m ago".
func ago(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", max(0, int(d.Seconds())))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	}
	return fmt.Sprintf("%dd ago", int(d.Hours()/24))
}

// left says how long from now until t in one unit, rounded down: days,
// hours under a day, minutes under an hour, seconds under a minute ("6d",
// "23h", "45m", "29s").
func left(t, now time.Time) string {
	d := max(0, t.Sub(now))
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours())/24)
}

// boxed draws lines in a rounded box width wide and height high, its border
// included: title on the top border at its left, hint faint at its right,
// padding columns of space inside either side. The box the keys go to is
// lit, its border in the accent; the others are grey.
func boxed(title, hint string, lines []string, width, height, padding int, lit bool) []string {
	b := borderStyle(lit)
	inner := max(0, width-2)
	top := b.Render("╭─")
	if title != "" {
		top += " " + title + " "
	}
	right := ""
	if hint != "" {
		right = " " + styleFaint.Render(hint) + " " + b.Render("─")
	}
	// Too narrow: the hint goes first, then the title is cut; the corner
	// stays.
	fill := width - 1 - ansi.StringWidth(top) - ansi.StringWidth(right)
	if fill < 0 {
		right, fill = "", width-1-ansi.StringWidth(top)
	}
	if fill < 0 {
		top = ansi.Truncate(top, max(0, width-1), "")
		fill = max(0, width-1-ansi.StringWidth(top))
	}
	out := []string{top + b.Render(strings.Repeat("─", fill)) + right + b.Render("╮")}
	sp := strings.Repeat(" ", padding)
	w := max(0, inner-2*padding)
	for i := range max(0, height-2) {
		out = append(out, b.Render("│")+sp+fit(at(lines, i), w)+sp+b.Render("│"))
	}
	return append(out, b.Render("╰"+strings.Repeat("─", inner)+"╯"))
}

// borderStyle is the border of a box: in the accent when it is lit.
func borderStyle(lit bool) lipgloss.Style {
	if lit {
		return styleFocused
	}
	return styleBorder
}

// ansiStrip is s without its styles.
func ansiStrip(s string) string { return ansi.Strip(s) }

// wrapCells breaks s into lines of width cells, cell by cell: a fingerprint
// read off the screen must be the fingerprint.
func wrapCells(s string, width int) []string {
	return strings.Split(ansi.Hardwrap(s, max(1, width), true), "\n")
}
