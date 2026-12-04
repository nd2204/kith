package invite

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/nd2204/kith/internal/change"
)

// Ledger is the record of the Invites this Machine issued and that are
// still live: the file invites.json in the state dir. `kith invite` writes
// it; the Agent reads it on every join request, so a revoke takes effect at
// once. Each write replaces the file whole; expired Invites are dropped
// then.
type Ledger struct {
	path string
	mu   sync.Mutex
}

// OpenLedger returns the ledger kept in the file at path.
func OpenLedger(path string) *Ledger { return &Ledger{path: path} }

type entry struct {
	Project string `json:"project"`
	// Hash is the SHA-256 of the secret, in hex.
	Hash    string    `json:"secret_sha256"`
	Expires time.Time `json:"expires"`
}

func hashSecret(s Secret) string {
	sum := sha256.Sum256(s[:])
	return hex.EncodeToString(sum[:])
}

// Issue records a new Invite for project, live for ttl from now, and
// returns its secret.
func (l *Ledger) Issue(project change.ProjectID, ttl time.Duration, now time.Time) (Secret, error) {
	if ttl <= 0 {
		return Secret{}, errors.New("an invite needs a positive time to live")
	}
	s := NewSecret()
	l.mu.Lock()
	defer l.mu.Unlock()
	es, err := l.read()
	if err != nil {
		return s, err
	}
	es = append(live(es, now), entry{Project: project.String(), Hash: hashSecret(s), Expires: now.Add(ttl).UTC()})
	return s, l.write(es)
}

// Check reports whether secret belongs to a live Invite for project, and
// until when it is live.
func (l *Ledger) Check(project change.ProjectID, secret Secret, now time.Time) (time.Time, bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	es, err := l.read()
	if err != nil {
		return time.Time{}, false, err
	}
	h := hashSecret(secret)
	for _, e := range live(es, now) {
		if e.Project == project.String() && subtle.ConstantTimeCompare([]byte(e.Hash), []byte(h)) == 1 {
			return e.Expires, true, nil
		}
	}
	return time.Time{}, false, nil
}

// Live says how many Invites for project are live and until when the last
// of them is; zero and the zero time when none is. The ledger keeps only
// a hash of each secret, so this is all it can tell of them.
func (l *Ledger) Live(project change.ProjectID, now time.Time) (int, time.Time, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	es, err := l.read()
	if err != nil {
		return 0, time.Time{}, err
	}
	n, until := 0, time.Time{}
	for _, e := range live(es, now) {
		if e.Project == project.String() {
			n++
			if e.Expires.After(until) {
				until = e.Expires
			}
		}
	}
	return n, until, nil
}

// Revoke ends every live Invite for project and says how many there were.
func (l *Ledger) Revoke(project change.ProjectID, now time.Time) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	es, err := l.read()
	if err != nil {
		return 0, err
	}
	var keep []entry
	n := 0
	for _, e := range live(es, now) {
		if e.Project == project.String() {
			n++
		} else {
			keep = append(keep, e)
		}
	}
	return n, l.write(keep)
}

func live(es []entry, now time.Time) []entry {
	var out []entry
	for _, e := range es {
		if now.Before(e.Expires) {
			out = append(out, e)
		}
	}
	return out
}

func (l *Ledger) read() ([]entry, error) {
	b, err := os.ReadFile(l.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var es []entry
	if err := json.Unmarshal(b, &es); err != nil {
		return nil, errors.New("invite ledger " + l.path + " is damaged: " + err.Error())
	}
	return es, nil
}

func (l *Ledger) write(es []entry) error {
	if es == nil {
		es = []entry{}
	}
	b, err := json.MarshalIndent(es, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(l.path), ".invites-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), l.path)
}
