package clipboard_test

import (
	"reflect"
	"testing"

	"github.com/nd2204/kith/internal/clipboard"
)

func TestCommandsFollowTheSystemAndItsDisplay(t *testing.T) {
	for _, tc := range []struct {
		name, goos string
		env        map[string]string
		want       [][]string
	}{
		{"macOS", "darwin", nil, [][]string{{"pbcopy"}}},
		{"Windows", "windows", nil, [][]string{{"clip.exe"}}},
		{"Wayland", "linux", map[string]string{"WAYLAND_DISPLAY": "wayland-0", "DISPLAY": ":0"},
			[][]string{{"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"xsel", "--clipboard", "--input"}}},
		{"X11", "linux", map[string]string{"DISPLAY": ":0"},
			[][]string{{"xclip", "-selection", "clipboard"}, {"xsel", "--clipboard", "--input"}}},
		// Over SSH there is no display to paste in: the terminal's OSC 52
		// is the only way.
		{"no display", "linux", nil, nil},
	} {
		got := clipboard.Commands(tc.goos, func(k string) string { return tc.env[k] })
		if !reflect.DeepEqual(got, tc.want) {
			t.Errorf("%s: Commands = %q, want %q", tc.name, got, tc.want)
		}
	}
}
