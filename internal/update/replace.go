package update

import (
	"os"
	"path/filepath"
	"runtime"
)

// Replace puts bin at exe, the path of a kith binary that may be running:
// written next to it, then renamed over it, so nobody sees half a binary.
// Windows will not replace a running exe but lets it be renamed, so there
// the old one moves to <exe>.old first; the next Replace removes it.
func Replace(exe string, bin []byte) error {
	dir := filepath.Dir(exe)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(exe)+".new*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(bin); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o755); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if runtime.GOOS != "windows" {
		return os.Rename(tmp.Name(), exe)
	}
	old := exe + ".old"
	os.Remove(old) // left by the last update; still running is fine
	if err := os.Rename(exe, old); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), exe); err != nil {
		os.Rename(old, exe)
		return err
	}
	return nil
}
