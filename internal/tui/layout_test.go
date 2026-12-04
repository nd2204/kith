package tui_test

import (
	"regexp"
	"slices"
	"strings"
	"testing"
)

// rawLine is row i of the screen with its styles.
func (d *driver) rawLine(i int) string {
	return strings.Split(d.m.View().Content, "\n")[i]
}

// corners says, for each box whose top-left corner is on row i, left to
// right, whether its border is lit: drawn in the accent, green.
func (d *driver) corners(i int) []bool {
	var lit []bool
	for _, m := range regexp.MustCompile(`\x1b\[([0-9;]*)m╭`).FindAllStringSubmatch(d.rawLine(i), -1) {
		lit = append(lit, slices.Contains(strings.Split(m[1], ";"), "32"))
	}
	return lit
}

// rowWith is the index of the first row of the screen holding text.
func (d *driver) rowWith(text string) int {
	d.t.Helper()
	for i, l := range strings.Split(d.screen(), "\n") {
		if strings.Contains(l, text) {
			return i
		}
	}
	d.t.Fatalf("no line with %q on screen:\n%s", text, d.screen())
	return -1
}

func TestTheBodyAndThePanelAreBoxesTheFocusedOneLit(t *testing.T) {
	d := start(t, newFake())
	lines := strings.Split(d.screen(), "\n")
	// The tabs ride the top border of the body, right under the header.
	if l := lines[1]; !strings.HasPrefix(l, "╭─ [1] Secrets ── [2] Machines ─") || !strings.HasSuffix(l, "╮") {
		t.Errorf("row under the header is %q, want the box of the body with the tabs on its border", l)
	}
	if l := lines[2]; !strings.HasPrefix(l, "│") || !strings.HasSuffix(l, "│") {
		t.Errorf("row %q is not inside the box", l)
	}
	// Activity is a box of its own, closed above the key bar.
	activity := d.rowWith("╭─ Activity ─")
	if l := lines[len(lines)-2]; !strings.HasPrefix(l, "╰") {
		t.Errorf("row over the key bar is %q, want the bottom of Activity", l)
	}
	if got := d.corners(1); !slices.Equal(got, []bool{true}) {
		t.Errorf("lit corners with no panel = %v, want the body's", got)
	}
	if got := d.corners(activity); !slices.Equal(got, []bool{false}) {
		t.Errorf("Activity lit = %v, want never", got)
	}

	// A panel takes the keys, so its box is lit and the body's is not.
	d.press("enter")
	d.wantLine("╮╭─ API_URL ─", "─ esc back ─╮")
	if got := d.corners(1); !slices.Equal(got, []bool{false, true}) {
		t.Errorf("lit corners with the panel open = %v, want the panel's only", got)
	}
	d.wantLine("│▌", "API_URL", "││ ••••••••")

	d.press("esc")
	if got := d.corners(1); !slices.Equal(got, []bool{true}) {
		t.Errorf("lit corners once the panel closed = %v, want the body's", got)
	}
}

func TestAFloatingSheetTakesTheKeysSoNoBoxUnderItIsLit(t *testing.T) {
	d := start(t, newFake())
	// Named commands float over the body.
	d.press("r")
	d.wantLine("Commands · run with")
	if got := d.corners(1); !slices.Equal(got, []bool{false}) {
		t.Errorf("lit corners under the sheet = %v, want none", got)
	}
	d.press("esc")
	if got := d.corners(1); !slices.Equal(got, []bool{true}) {
		t.Errorf("lit corners once the sheet closed = %v, want the body's", got)
	}

	// So does the popup copying an Invite, over the panel.
	d.press("2", "i", "enter", "y")
	d.wantLine("invite code", "default")
	if got := d.corners(1); !slices.Equal(got, []bool{false, false}) {
		t.Errorf("lit corners under the copy popup = %v, want none", got)
	}
	d.press("esc")
	if got := d.corners(1); !slices.Equal(got, []bool{false, true}) {
		t.Errorf("lit corners once the popup closed = %v, want the panel's", got)
	}
}
