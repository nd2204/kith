package tui

import (
	"charm.land/bubbles/v2/help"
	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/textinput"
	"charm.land/lipgloss/v2"
)

// ListLook is how a Bubbles list looks in kith: the layout of Bubble Tea's
// list example in the TUI's palette, the 16 ANSI colours only, so it
// follows the terminal's theme. `kith run`'s picker is drawn with it.
type ListLook struct {
	List list.Styles
	Item list.DefaultItemStyles
	Help help.Styles
	// Warn is for a status message saying why something cannot be done.
	Warn lipgloss.Style
}

// ListStyle returns the ListLook.
func ListStyle() ListLook {
	match := styleKey.Bold(true).Underline(true)

	var s list.Styles
	s.TitleBar = lipgloss.NewStyle().Padding(0, 0, 1, 2)
	// The accent, as the title of a panel.
	s.Title = styleTitle
	s.Spinner = styleFaint
	s.Filter = textinput.DefaultStyles(true)
	s.Filter.Focused.Prompt, s.Filter.Blurred.Prompt = styleKey, styleKey
	s.Filter.Focused.Text, s.Filter.Blurred.Text = lipgloss.NewStyle(), lipgloss.NewStyle()
	s.Filter.Focused.Placeholder, s.Filter.Blurred.Placeholder = styleFaint, styleFaint
	s.Filter.Cursor.Color = lipgloss.Color("2")
	s.DefaultFilterCharacterMatch = match
	s.StatusBar = styleFaint.Padding(0, 0, 1, 2)
	s.StatusEmpty = styleFaint
	s.StatusBarActiveFilter = lipgloss.NewStyle()
	s.StatusBarFilterCount = styleFaint
	s.NoItems = styleFaint
	s.ArabicPagination = styleFaint
	s.PaginationStyle = lipgloss.NewStyle().PaddingLeft(2)
	s.HelpStyle = lipgloss.NewStyle().Padding(1, 0, 0, 2)
	s.ActivePaginationDot = lipgloss.NewStyle().SetString("•")
	s.InactivePaginationDot = styleFaint.SetString("•")
	s.DividerDot = styleFaint.SetString(" • ")

	// The row of the cursor is marked as in the TUI's lists: a bar in the
	// accent, the name in bold.
	bar := lipgloss.Border{Left: "▌"}
	var it list.DefaultItemStyles
	it.NormalTitle = lipgloss.NewStyle().Padding(0, 0, 0, 2)
	it.NormalDesc = styleFaint.Padding(0, 0, 0, 2)
	it.SelectedTitle = styleBold.Border(bar, false, false, false, true).BorderForeground(lipgloss.Color("2")).Padding(0, 0, 0, 1)
	it.SelectedDesc = styleFaint.Border(bar, false, false, false, true).BorderForeground(lipgloss.Color("2")).Padding(0, 0, 0, 1)
	it.DimmedTitle = styleFaint.Padding(0, 0, 0, 2)
	it.DimmedDesc = styleFaint.Padding(0, 0, 0, 2)
	it.FilterMatch = match

	// Keys in the key colour, what they do faint, as on the key bar.
	h := help.Styles{
		Ellipsis:       styleFaint,
		ShortKey:       styleKey,
		ShortDesc:      styleFaint,
		ShortSeparator: styleFaint,
		FullKey:        styleKey,
		FullDesc:       styleFaint,
		FullSeparator:  styleFaint,
	}
	return ListLook{List: s, Item: it, Help: h, Warn: styleWarn}
}
