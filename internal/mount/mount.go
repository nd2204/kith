// Package mount writes Mounts (PRD 7.3): the temporary file `kith run`
// hands its child at $KITH_MOUNT, holding the resolved Config and the
// KITH_* variables, for tools that read settings from a file, such as
// Flutter's --dart-define-from-file.
//
// A Mount is a regular file, never a FIFO, so it can be read many times. It
// lives outside any repo, in a directory only the user can enter (0700, or a
// user-only ACL on Windows), and is readable only by the user. Its name
// carries the pid of the `kith run` that wrote it: a Mount whose writer has
// died (kill -9) is a leftover, and Sweep removes it.
package mount

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/nd2204/kith/internal/kvfile"
	"github.com/nd2204/kith/internal/private"
	"github.com/nd2204/kith/internal/proc"
)

// prefix starts the name of every Mount: kith-<pid>-<random>.<format>.
const prefix = "kith-"

// DefaultDir is where Mounts go on this OS, never inside a repo:
//
//   - Linux and other Unix: $XDG_RUNTIME_DIR/kith (a tmpfs), else
//     $TMPDIR/kith-<uid>, else /tmp/kith-<uid>
//   - macOS: $TMPDIR/kith (per user), else /tmp/kith-<uid>
//   - Windows: %LOCALAPPDATA%\Temp\kith
func DefaultDir(getenv func(string) string) string {
	switch runtime.GOOS {
	case "windows":
		if d := getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "Temp", "kith")
		}
		return filepath.Join(os.TempDir(), "kith")
	case "darwin":
		if d := getenv("TMPDIR"); filepath.IsAbs(d) {
			return filepath.Join(d, "kith")
		}
	default:
		if d := getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(d) {
			return filepath.Join(d, "kith")
		}
	}
	tmp := getenv("TMPDIR")
	if !filepath.IsAbs(tmp) {
		tmp = "/tmp"
	}
	return filepath.Join(tmp, prefix+strconv.Itoa(os.Getuid()))
}

// Mount is one Mount file, written for the life of one child process.
type Mount struct {
	// Path is the file's absolute path, the value of KITH_MOUNT.
	Path   string
	format kvfile.Format
	file   *os.File
}

// Create sweeps the leftovers of dead runs from dir, then makes a new, empty
// Mount there for format f. Write fills it; Remove deletes it.
func Create(dir string, f kvfile.Format) (*Mount, error) {
	if _, err := kvfile.ParseFormat(string(f)); err != nil {
		return nil, err
	}
	if err := private.Dir(dir); err != nil {
		return nil, fmt.Errorf("mount directory: %w", err)
	}
	if err := Sweep(dir); err != nil {
		return nil, err
	}
	var r [8]byte
	if _, err := rand.Read(r[:]); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, fmt.Sprintf("%s%d-%s.%s", prefix, os.Getpid(), hex.EncodeToString(r[:]), f))
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, err
	}
	if err := private.File(path); err != nil {
		file.Close()
		os.Remove(path)
		return nil, err
	}
	abs, err := filepath.Abs(path)
	if err != nil {
		abs = path
	}
	return &Mount{Path: abs, format: f, file: file}, nil
}

// Write fills the Mount with values in its format. It is called once.
func (m *Mount) Write(values map[string]string) error {
	if m.file == nil {
		return errors.New("mount already written")
	}
	err := kvfile.Write(m.file, m.format, values)
	if cerr := m.file.Close(); err == nil {
		err = cerr
	}
	m.file = nil
	return err
}

// Remove deletes the Mount.
func (m *Mount) Remove() error {
	if m.file != nil {
		m.file.Close()
		m.file = nil
	}
	if err := os.Remove(m.Path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// Sweep removes from dir the Mounts whose `kith run` is no longer alive.
// A dir that does not exist holds nothing to sweep.
func Sweep(dir string) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		pid, ok := writer(e.Name())
		if !ok || e.IsDir() || pid == os.Getpid() || proc.Alive(pid) {
			continue
		}
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// writer is the pid in a Mount's name.
func writer(name string) (int, bool) {
	rest, ok := strings.CutPrefix(name, prefix)
	if !ok {
		return 0, false
	}
	n, _, ok := strings.Cut(rest, "-")
	if !ok {
		return 0, false
	}
	pid, err := strconv.Atoi(n)
	return pid, err == nil && pid > 0
}
