// Package secretfile writes Secret files (PRD 7.4): the value of a key put
// at the fixed path a tool needs (an Android keystore, google-services.json,
// an App Store Connect .p8) for as long as one `kith run` lasts.
//
// A Secret file never replaces a file: one already there is refused, which
// also keeps two runs from writing the same path. Before writing, kith notes
// in a ledger what it is about to write: its pid, each path with the hash of
// its content, and the directories it makes. The ledger tells the leftovers
// of a run that died (kill -9) from a live run's files, and lets the next
// run, or the Agent, sweep them.
package secretfile

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/nd2204/kith/internal/private"
	"github.com/nd2204/kith/internal/proc"
)

// File is one Secret file to write.
type File struct {
	// Path is absolute.
	Path string
	Data []byte
}

// Set is the Secret files of one run, on disk until Remove.
type Set struct {
	ledger string
	entry  entry
}

// entry is one ledger file: what a run wrote.
type entry struct {
	PID   int    `json:"pid"`
	Files []item `json:"files"`
	// Dirs are the directories the run made, outermost first.
	Dirs []string `json:"dirs,omitempty"`
}

type item struct {
	Path   string `json:"path"`
	SHA256 string `json:"sha256"`
}

// Write writes files for the run of this process, noting them first in the
// ledger directory. Missing parent directories are made 0700 and files
// 0600 (a user-only ACL on Windows). It writes all files or none.
func Write(ledger string, files []File, warn func(string)) (*Set, error) {
	held, err := sweep(ledger, warn)
	if err != nil {
		return nil, err
	}
	if err := refuse(files, held); err != nil {
		return nil, err
	}
	s := &Set{entry: entry{PID: os.Getpid()}}
	for _, f := range files {
		sum := sha256.Sum256(f.Data)
		s.entry.Files = append(s.entry.Files, item{Path: f.Path, SHA256: hex.EncodeToString(sum[:])})
		for _, d := range missingDirs(filepath.Dir(f.Path)) {
			if !slices.Contains(s.entry.Dirs, d) {
				s.entry.Dirs = append(s.entry.Dirs, d)
			}
		}
	}
	if err := s.note(ledger); err != nil {
		return nil, fmt.Errorf("secret file ledger: %w", err)
	}
	// Undo only what this Write made: a file that turned up at a path in
	// the meantime is someone else's, even with the same content.
	made := &Set{ledger: s.ledger, entry: entry{PID: s.entry.PID, Dirs: s.entry.Dirs}}
	for _, d := range s.entry.Dirs {
		if err := private.Dir(d); err != nil {
			made.Remove(func(string) {})
			return nil, err
		}
	}
	for i, f := range files {
		if err := create(f); err != nil {
			made.Remove(func(string) {})
			return nil, err
		}
		made.entry.Files = append(made.entry.Files, s.entry.Files[i])
	}
	return s, nil
}

// refuse stops a Write that would land on a file already there, or where
// git would track it; held maps the paths of live runs to their pids.
func refuse(files []File, held map[string]int) error {
	var taken, lines []string
	root := ""
	for _, f := range files {
		if fi, err := os.Lstat(f.Path); err == nil {
			if pid, ok := holder(fi, held); ok {
				taken = append(taken, fmt.Sprintf("%s (written by the kith run with pid %d, still running)", f.Path, pid))
			} else {
				taken = append(taken, f.Path)
			}
			continue
		}
		if top, line, ok := tracked(f.Path); ok {
			root = top
			lines = append(lines, line)
		}
	}
	var msgs []string
	if len(taken) > 0 {
		msgs = append(msgs, "a file is already there, and kith never replaces one with a secret file; move it away first:\n  "+
			strings.Join(taken, "\n  "))
	}
	if len(lines) > 0 {
		msgs = append(msgs, fmt.Sprintf("git would track these secret files; kith writes them only where git ignores them. Add to %s:\n  %s",
			filepath.Join(root, ".gitignore"), strings.Join(lines, "\n  ")))
	}
	if len(msgs) == 0 {
		return nil
	}
	return errors.New(strings.Join(msgs, "\n"))
}

// holder is the pid of the live run whose file fi is. Paths are compared
// as files: two runs may reach one through different symlinks.
func holder(fi os.FileInfo, held map[string]int) (int, bool) {
	for p, pid := range held {
		if hi, err := os.Lstat(p); err == nil && os.SameFile(fi, hi) {
			return pid, true
		}
	}
	return 0, false
}

// tracked reports whether path lies in a git work tree and git would track
// it, with the root of that tree and the .gitignore line that would stop
// it. The path and its parents need not exist. Outside a work tree, or
// without git, it reports false.
func tracked(path string) (root, line string, ok bool) {
	dir := filepath.Dir(path)
	for {
		if fi, err := os.Stat(dir); err == nil && fi.IsDir() {
			break
		}
		up := filepath.Dir(dir)
		if up == dir {
			return "", "", false
		}
		dir = up
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return "", "", false
	}
	check := exec.Command("git", "check-ignore", "-q", "--", filepath.ToSlash(rel))
	check.Dir = dir
	var exit *exec.ExitError
	if err := check.Run(); !errors.As(err, &exit) || exit.ExitCode() != 1 {
		return "", "", false
	}
	top := exec.Command("git", "rev-parse", "--show-toplevel")
	top.Dir = dir
	out, err := top.Output()
	if err != nil {
		return "", "", false
	}
	root = filepath.FromSlash(strings.TrimSpace(string(out)))
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		real = dir
	}
	if r, err := filepath.EvalSymlinks(root); err == nil {
		root = r
	}
	in, err := filepath.Rel(root, filepath.Join(real, rel))
	if err != nil {
		in = rel
	}
	return root, "/" + filepath.ToSlash(in), true
}

// missingDirs lists the directories from the outermost missing one down to
// dir.
func missingDirs(dir string) []string {
	var out []string
	for d := dir; ; d = filepath.Dir(d) {
		if _, err := os.Lstat(d); err == nil || filepath.Dir(d) == d {
			break
		}
		out = append(out, d)
	}
	slices.Reverse(out)
	return out
}

// create makes the file at f.Path, which must not exist, holding f.Data.
func create(f File) error {
	file, err := os.OpenFile(f.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	err = private.File(f.Path)
	if err == nil {
		_, err = file.Write(f.Data)
	}
	if cerr := file.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(f.Path)
		return fmt.Errorf("writing %s: %w", f.Path, err)
	}
	return nil
}

// note writes the Set's ledger entry, whole or not at all.
func (s *Set) note(ledger string) error {
	if err := private.Dir(ledger); err != nil {
		return err
	}
	data, err := json.Marshal(s.entry)
	if err != nil {
		return err
	}
	var r [8]byte
	if _, err := rand.Read(r[:]); err != nil {
		return err
	}
	path := filepath.Join(ledger, fmt.Sprintf("%d-%s.json", s.entry.PID, hex.EncodeToString(r[:])))
	tmp, err := os.CreateTemp(ledger, ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err == nil {
		s.ledger = path
	}
	return err
}

// Remove deletes the Set's files and the directories kith made for them,
// once empty. A file changed since kith wrote it is kept, with a warning.
func (s *Set) Remove(warn func(string)) {
	clean(s.entry, warn)
	if s.ledger != "" {
		if err := os.Remove(s.ledger); err != nil && !errors.Is(err, fs.ErrNotExist) {
			warn(fmt.Sprintf("could not remove the secret file ledger %s: %v", s.ledger, err))
		}
	}
}

// clean removes what e wrote that is still as it was written.
func clean(e entry, warn func(string)) {
	for _, it := range e.Files {
		data, err := os.ReadFile(it.Path)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			warn(fmt.Sprintf("could not check secret file %s: %v; left in place", it.Path, err))
			continue
		}
		if sum := sha256.Sum256(data); hex.EncodeToString(sum[:]) != it.SHA256 {
			warn(fmt.Sprintf("secret file %s changed since kith wrote it; left in place, remove it yourself", it.Path))
			continue
		}
		if err := os.Remove(it.Path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			warn(fmt.Sprintf("could not remove secret file %s: %v", it.Path, err))
		}
	}
	for _, d := range slices.Backward(e.Dirs) {
		_ = os.Remove(d) // only once empty: a directory holding anything stays
	}
}

// Sweep removes from the ledger directory the runs that died, along with
// the files they left that are still as written and the directories they
// made, once empty. A leftover changed since is kept, with a warning.
func Sweep(ledger string, warn func(string)) error {
	_, err := sweep(ledger, warn)
	return err
}

// sweep is Sweep, returning the paths live runs hold, mapped to their pids.
func sweep(ledger string, warn func(string)) (map[string]int, error) {
	names, err := os.ReadDir(ledger)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	held := map[string]int{}
	dead := map[string]entry{}
	for _, n := range names {
		if n.IsDir() || strings.HasPrefix(n.Name(), ".") || filepath.Ext(n.Name()) != ".json" {
			continue
		}
		path := filepath.Join(ledger, n.Name())
		data, err := os.ReadFile(path)
		if errors.Is(err, fs.ErrNotExist) {
			continue // its run just ended
		}
		var e entry
		if err == nil {
			err = json.Unmarshal(data, &e)
		}
		if err != nil {
			warn(fmt.Sprintf("unreadable secret file ledger %s: %v", path, err))
			continue
		}
		if e.PID == os.Getpid() || proc.Alive(e.PID) {
			for _, it := range e.Files {
				held[it.Path] = e.PID
			}
			continue
		}
		dead[path] = e
	}
	for path, e := range dead {
		// A path a live run holds is its file now, whatever the dead run
		// wrote there.
		e.Files = slices.DeleteFunc(e.Files, func(it item) bool { _, ok := held[it.Path]; return ok })
		clean(e, warn)
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
	}
	return held, nil
}
