package private_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/nd2204/kith/internal/private"
)

func TestDirAndFileAreForTheUserOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "a", "kith")
	if err := private.Dir(dir); err != nil {
		t.Fatal(err)
	}
	if err := private.Check(dir); err != nil {
		t.Errorf("after Dir: %v", err)
	}
	path := filepath.Join(dir, "f")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := private.File(path); err != nil {
		t.Fatal(err)
	}
	if err := private.Check(path); err != nil {
		t.Errorf("after File: %v", err)
	}
}

func TestDirTightensAnExistingDir(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "kith")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := private.Dir(dir); err != nil {
		t.Fatal(err)
	}
	if err := private.Check(dir); err != nil {
		t.Errorf("after Dir on a 0755 dir: %v", err)
	}
}

func TestCheckCatchesAnOpenFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "open")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	// Elsewhere a new file inherits its folder's ACL, which lets in more
	// than the user; on Unix 0644 lets everyone read.
	if err := private.Check(path); err == nil {
		t.Error("Check passed a file others can read")
	}
}

func TestDirRefusesASymlink(t *testing.T) {
	target := t.TempDir()
	link := filepath.Join(t.TempDir(), "kith")
	if err := os.Symlink(target, link); err != nil {
		t.Skip("cannot make symlinks here:", err)
	}
	if err := private.Dir(link); err == nil {
		t.Error("Dir accepted a symlink someone could point anywhere")
	}
}
