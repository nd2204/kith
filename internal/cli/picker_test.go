package cli

import (
	"regexp"
	"strings"
	"testing"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
)

// pickerView draws a picker over three commands, one of them blocked,
// after keys.
func pickerView(t *testing.T, keys string) string {
	t.Helper()
	var m tea.Model = newPicker([]list.Item{
		commandItem{name: "build"},
		commandItem{name: "deploy", blocked: "runs only in prd"},
		commandItem{name: "serve", description: "Serve the app"},
	}, "dev")
	m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	for _, r := range keys {
		m, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return m.View().Content
}

// The 16 ANSI colours follow the terminal's theme, as the TUI's do; 256
// colours (38;5;n) and true colour (38;2;r;g;b) do not.
func TestPickerDrawsInTheTUIsANSIColours(t *testing.T) {
	fixed := regexp.MustCompile(`\x1b\[[0-9;]*[34]8;[25];[0-9;]*m`)
	for _, keys := range []string{"", "j", "/se"} {
		v := pickerView(t, keys)
		if m := fixed.FindString(v); m != "" {
			t.Errorf("after %q the picker draws with %q, not an ANSI colour", keys, m)
		}
	}
	// The title and the cursor in the TUI's accent, green.
	green := regexp.MustCompile(`\x1b\[([0-9]+;)*32(;[0-9]+)*m`)
	if v := pickerView(t, ""); !green.MatchString(v) {
		t.Errorf("no green, the TUI's accent, in:\n%q", v)
	}
	// Keys of the help in the TUI's key colour, cyan.
	if v := pickerView(t, ""); !strings.Contains(v, "36m") {
		t.Errorf("no cyan key in the help:\n%q", v)
	}
}
