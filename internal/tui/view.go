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
)

// box draws a bordered panel of the given outer size with title in its top
// border. Lines too long are cut, missing ones left blank.
func box(title string, lines []string, width, height int, focused bool) string {
	if width < 4 || height < 2 {
		return ""
	}
	border := styleBorder
	if focused {
		border = styleFocused
	}
	inner := width - 2
	top := "─ " + title + " "
	if ansi.StringWidth(top) > inner {
		top = ansi.Truncate(top, inner, "…")
	}
	top += strings.Repeat("─", inner-ansi.StringWidth(top))
	var b strings.Builder
	b.WriteString(border.Render("╭"+top+"╮") + "\n")
	for i := range height - 2 {
		l := ""
		if i < len(lines) {
			l = lines[i]
		}
		b.WriteString(border.Render("│") + fit(l, inner) + border.Render("│") + "\n")
	}
	b.WriteString(border.Render("╰" + strings.Repeat("─", inner) + "╯"))
	return b.String()
}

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
