package mount_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"

	"github.com/nd2204/kith/internal/kvfile"
	"github.com/nd2204/kith/internal/mount"
)

func TestDefaultDirIsPerUserAndOutsideTheRepo(t *testing.T) {
	env := map[string]string{
		"XDG_RUNTIME_DIR": "/run/user/1000",
		"TMPDIR":          "/var/folders/xy/T",
		"LOCALAPPDATA":    `C:\Users\alice\AppData\Local`,
	}
	getenv := func(k string) string { return env[k] }
	want := map[string]string{
		"linux":   filepath.Join("/run/user/1000", "kith"),
		"darwin":  filepath.Join("/var/folders/xy/T", "kith"),
		"windows": filepath.Join(`C:\Users\alice\AppData\Local`, "Temp", "kith"),
	}[runtime.GOOS]
	if want != "" {
		if got := mount.DefaultDir(getenv); got != want {
			t.Errorf("DefaultDir = %q, want %q", got, want)
		}
	}
	if runtime.GOOS != "windows" {
		bare := mount.DefaultDir(func(string) string { return "" })
		if want := filepath.Join("/tmp", "kith-"+strconv.Itoa(os.Getuid())); bare != want {
			t.Errorf("DefaultDir with nothing set = %q, want %q: a shared /tmp needs a per-user dir", bare, want)
		}
	}
}

func TestCreateRefusesAFormatlessMount(t *testing.T) {
	if _, err := mount.Create(t.TempDir(), ""); err == nil {
		t.Error("Create with no format succeeded; there is no default format")
	}
	if _, err := mount.Create(t.TempDir(), kvfile.Format("yaml")); err == nil {
		t.Error("Create with format yaml succeeded")
	}
}
