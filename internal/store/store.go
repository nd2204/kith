// Package store is kith's local object store: every log's Changes, kept
// like git objects under the data dir (PRD 11.6, 14.5).
//
// Layout under <dataDir>/store:
//
//	schema                          store schema number, "1\n"
//	logs/<project>/<log>/<hash>     one immutable file per Change (its envelope)
//	logs/<project>/<log>/.lock      short lock held while a log is read or written
//	cache/<project>/<log>/heads     derived; deleting cache/ loses nothing
//	forgotten/<project>             mark of a Project forgotten on this machine
//
// <project> is the Project id in hex; <log> is "project" for the Project log
// or the Config id in hex.
//
// Forgetting a Project (`kith projects forget`) marks it, then deletes its
// logs and cache. While the mark stands no log of the Project can be
// written, so a sync under way when it was forgotten cannot bring it back.
//
// Several kith processes may use one store at once: Change files are written
// to a temp file and renamed into place, and each log's heads are updated
// under an exclusive file lock (flock / LockFileEx).
package store

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/nd2204/kith/internal/change"
)

// Schema is the store layout this kith reads and writes. It changes only
// when the immutable part (logs/) changes; a cache-only change bumps the
// cache file's own version instead, which older kiths discard and rebuild.
const Schema = 1

var (
	// ErrNotFound means the log holds no Change with that hash.
	ErrNotFound = errors.New("change not found")
	// ErrMissingParent means a Change was put before one of its parents.
	ErrMissingParent = errors.New("change has a parent not in the log")
	// ErrSchemaTooNew means the store was written by a newer kith.
	ErrSchemaTooNew = errors.New("local store was written by a newer kith; run `kith self-update`")
	// ErrForgotten means the Project was forgotten on this machine.
	ErrForgotten = errors.New("project was forgotten on this machine")
)

// Store is the object store under one data dir.
type Store struct {
	dir string
	// OnPut, when set, is called after a Change new to its log is stored,
	// with the lock released.
	OnPut func()
}

// Open opens the store under dataDir, creating it if needed.
func Open(dataDir string) (*Store, error) {
	dir := filepath.Join(dataDir, "store")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "schema")
	b, err := os.ReadFile(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := writeFileAtomic(path, []byte(strconv.Itoa(Schema)+"\n")); err != nil {
			return nil, err
		}
	case err != nil:
		return nil, err
	default:
		n, err := strconv.Atoi(strings.TrimSpace(string(b)))
		if err != nil || n < 1 {
			return nil, fmt.Errorf("read %s: bad schema %q", path, b)
		}
		if n > Schema {
			return nil, fmt.Errorf("%w (store schema %d, this kith knows %d)", ErrSchemaTooNew, n, Schema)
		}
	}
	return &Store{dir: dir}, nil
}

// Projects returns the id of every Project whose log this store holds, in
// ascending order. A Project is known once its log has a Change; Config logs
// alone do not count.
func (s *Store) Projects() ([]change.ProjectID, error) {
	entries, err := os.ReadDir(filepath.Join(s.dir, "logs"))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var out []change.ProjectID
	for _, e := range entries {
		var id change.ProjectID
		b, err := hex.DecodeString(e.Name())
		if err != nil || len(b) != len(id) {
			continue
		}
		copy(id[:], b)
		files, err := s.Log(id, change.ConfigID{}).changeFiles()
		if err != nil {
			return nil, err
		}
		if len(files) > 0 {
			out = append(out, id) // ReadDir sorts by name, so ids ascend
		}
	}
	return out, nil
}

// Log returns the log of a Config, or the Project log when config is zero.
func (s *Store) Log(project change.ProjectID, config change.ConfigID) *Log {
	name := "project"
	if !config.IsZero() {
		name = config.String()
	}
	return &Log{
		project: project,
		config:  config,
		dir:     filepath.Join(s.dir, "logs", project.String(), name),
		cache:   filepath.Join(s.dir, "cache", project.String(), name),
		store:   s,
		onPut:   s.OnPut,
	}
}

// Forget deletes every log of the Project id and their cache, and keeps
// them from being written again until Unforget: a sync under way cannot
// bring the Project back. Other Projects are untouched.
func (s *Store) Forget(id change.ProjectID) error {
	if err := writeFileAtomic(s.forgottenPath(id), nil); err != nil {
		return err
	}
	return s.removeProject(id)
}

// Unforget lifts Forget's mark, so the Project's logs can be written again:
// joining it anew does this.
func (s *Store) Unforget(id change.ProjectID) error {
	err := os.Remove(s.forgottenPath(id))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (s *Store) forgotten(id change.ProjectID) bool {
	_, err := os.Stat(s.forgottenPath(id))
	return err == nil
}

func (s *Store) forgottenPath(id change.ProjectID) string {
	return filepath.Join(s.dir, "forgotten", id.String())
}

func (s *Store) removeProject(id change.ProjectID) error {
	for _, dir := range []string{"logs", "cache"} {
		if err := os.RemoveAll(filepath.Join(s.dir, dir, id.String())); err != nil {
			return err
		}
	}
	return nil
}

// Log is one append-only log of Changes. It is always closed under ancestry:
// every parent of a stored Change is stored too.
type Log struct {
	project change.ProjectID
	config  change.ConfigID
	dir     string
	cache   string
	store   *Store
	onPut   func()
}

// Put stores c. Putting a Change the log already holds does nothing. Every
// parent of c must already be in the log, or Put returns ErrMissingParent.
func (l *Log) Put(c change.Change) error {
	h := c.Header()
	if h.Project != l.project || h.Config != l.config {
		return fmt.Errorf("change %s belongs to another log", c.Hash())
	}
	stored := false
	err := l.locked(func() error {
		hs, err := l.heads()
		if err != nil {
			return err
		}
		if l.has(c.Hash()) {
			return nil
		}
		for _, p := range h.Parents {
			if !l.has(p) {
				return fmt.Errorf("%w: %s has parent %s", ErrMissingParent, c.Hash(), p)
			}
		}
		if err := writeFileAtomic(l.path(c.Hash()), c.Bytes()); err != nil {
			return err
		}
		stored = true
		return l.writeHeads(hs.add(c))
	})
	if stored && l.onPut != nil {
		l.onPut()
	}
	return err
}

// Get returns the Change with hash h.
func (l *Log) Get(h change.Hash) (change.Change, error) {
	b, err := os.ReadFile(l.path(h))
	if errors.Is(err, os.ErrNotExist) {
		return change.Change{}, fmt.Errorf("%w: %s", ErrNotFound, h)
	}
	if err != nil {
		return change.Change{}, err
	}
	c, err := change.Decode(b)
	if err != nil {
		return change.Change{}, fmt.Errorf("read %s: %w", l.path(h), err)
	}
	if c.Hash() != h {
		return change.Change{}, fmt.Errorf("read %s: content hashes to %s", l.path(h), c.Hash())
	}
	return c, nil
}

// All returns every Change in the log, in no particular order.
func (l *Log) All() ([]change.Change, error) {
	files, err := l.changeFiles()
	if err != nil {
		return nil, err
	}
	out := make([]change.Change, 0, len(files))
	for _, h := range files {
		c, err := l.Get(h)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// Heads returns the Changes no other Change in the log names as a parent, in
// ascending order. An empty log has none.
func (l *Log) Heads() ([]change.Hash, error) {
	var out []change.Hash
	err := l.locked(func() error {
		hs, err := l.heads()
		out = hs.hashes
		return err
	})
	if errors.Is(err, ErrForgotten) {
		return nil, nil
	}
	return out, err
}

// Project returns the id of the Project the log belongs to.
func (l *Log) Project() change.ProjectID { return l.project }

// Config returns the id of the log's Config, zero for the Project log.
func (l *Log) Config() change.ConfigID { return l.config }

// Has reports whether the log holds the Change with hash h.
func (l *Log) Has(h change.Hash) bool { return l.has(h) }

func (l *Log) path(h change.Hash) string { return filepath.Join(l.dir, h.String()) }

func (l *Log) has(h change.Hash) bool {
	_, err := os.Stat(l.path(h))
	return err == nil
}

// locked runs fn holding the log's exclusive lock. A log of a forgotten
// Project is not touched: ErrForgotten. Forget may land between the first
// check and taking the lock; then the directories this made are removed
// again.
func (l *Log) locked(fn func() error) error {
	if l.store.forgotten(l.project) {
		return ErrForgotten
	}
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return err
	}
	unlock, err := lockFile(filepath.Join(l.dir, ".lock"))
	if err != nil {
		return err
	}
	if l.store.forgotten(l.project) {
		// Windows cannot remove a directory holding an open file.
		unlock()
		return errors.Join(ErrForgotten, l.store.removeProject(l.project))
	}
	defer unlock()
	return fn()
}

// changeFiles lists the hashes of the Change files in the log. Temp files
// and the lock are dotfiles and are skipped.
func (l *Log) changeFiles() ([]change.Hash, error) {
	entries, err := os.ReadDir(l.dir)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	var out []change.Hash
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		h, err := change.ParseHash(e.Name())
		if err != nil {
			continue
		}
		out = append(out, h)
	}
	return out, nil
}

// writeFileAtomic writes via a temp file and rename, so readers never see a
// half-written file.
func writeFileAtomic(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
