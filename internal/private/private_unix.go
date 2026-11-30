//go:build !windows

package private

import (
	"errors"
	"fmt"
	"os"
	"syscall"
)

func dirOnly(dir string) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !fi.IsDir() {
		return fmt.Errorf("%s: not a directory", dir)
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok && int(st.Uid) != os.Getuid() {
		return fmt.Errorf("%s: owned by uid %d, not you", dir, st.Uid)
	}
	return os.Chmod(dir, 0o700)
}

func fileOnly(path string) error { return os.Chmod(path, 0o600) }

func check(path string) error {
	fi, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		return errors.New(path + ": a symlink")
	}
	if p := fi.Mode().Perm(); p&0o077 != 0 {
		return fmt.Errorf("%s: mode %04o lets others in", path, p)
	}
	return nil
}
