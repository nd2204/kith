package replicate

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// Book is the address book: where each other Machine was last reached and
// what it said in hello (PRD 11.4, 14.4). It is soft state, kept apart from
// the logs: losing it loses only the addresses, which come back on the
// next sync from the other side.
//
// The file is JSON keyed by the Machine's key in hex. Several kith
// processes may write it; each write replaces the file whole, and the last
// one wins. On Windows, where a file being replaced cannot be opened and a
// file open for reading cannot be replaced, reads and replaces are retried
// for a moment.
type Book struct {
	path string
	mu   sync.Mutex
}

// OpenBook returns the address book kept in the file at path.
func OpenBook(path string) *Book { return &Book{path: path} }

// Address is what the book knows of one Machine.
type Address struct {
	Machine ed25519.PublicKey
	// Addr is the host:port its Agent was reached at; empty if never.
	Addr  string
	Seen  time.Time
	Hello Hello
	// Minor is the highest protocol minor both Machines speak, as agreed on
	// that hello; zero when they share none.
	Minor int
	// Heard is where another Machine said this one is, when that differs
	// from Addr: a candidate not yet reached, tried when Addr is empty or
	// fails. It sets neither Seen nor Addr; reaching the Machine there does.
	Heard string
}

type bookEntry struct {
	Addr  string    `json:"addr,omitempty"`
	Seen  time.Time `json:"seen"`
	Hello Hello     `json:"hello"`
	Minor int       `json:"minor"`
	Heard string    `json:"heard,omitempty"`
}

// Addresses returns every Machine in the book, ordered by key.
func (b *Book) Addresses() ([]Address, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	m, err := b.read()
	if err != nil {
		return nil, err
	}
	out := make([]Address, 0, len(m))
	for k, e := range m {
		key, err := hex.DecodeString(k)
		if err != nil || len(key) != ed25519.PublicKeySize {
			continue
		}
		out = append(out, Address{Machine: key, Addr: e.Addr, Seen: e.Seen, Hello: e.Hello, Minor: e.Minor, Heard: e.Heard})
	}
	slices.SortFunc(out, func(a, b Address) int { return bytes.Compare(a.Machine, b.Machine) })
	return out, nil
}

// Record notes that a Machine was just heard from. An empty Addr keeps the
// one already known. The address heard of stays a candidate unless the
// Machine was just reached there.
func (b *Book) Record(a Address) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	m, err := b.read()
	if err != nil {
		return err
	}
	k := hex.EncodeToString(a.Machine)
	old := m[k]
	if a.Addr == "" {
		a.Addr = old.Addr
	}
	heard := old.Heard
	if heard == a.Addr {
		heard = ""
	}
	m[k] = bookEntry{Addr: a.Addr, Seen: a.Seen.UTC(), Hello: a.Hello, Minor: a.Minor, Heard: heard}
	return b.write(m)
}

// Hear notes that another Machine said the one with key is at addr. It
// reports whether that was news: neither the address the Machine was
// reached at nor the one already heard of.
func (b *Book) Hear(key ed25519.PublicKey, addr string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	m, err := b.read()
	if err != nil {
		return false, err
	}
	k := hex.EncodeToString(key)
	e := m[k]
	if addr == "" || addr == e.Addr || addr == e.Heard {
		return false, nil
	}
	e.Heard = addr
	m[k] = e
	return true, b.write(m)
}

func (b *Book) write(m map[string]bookEntry) error {
	data, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(b.path, append(data, '\n'))
}

func (b *Book) read() (map[string]bookEntry, error) {
	m := map[string]bookEntry{}
	var data []byte
	err := retryBusy(func() (err error) {
		data, err = os.ReadFile(b.path)
		return err
	})
	if errors.Is(err, os.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &m); err != nil {
		// Soft state: a damaged book is started over.
		return map[string]bookEntry{}, nil
	}
	return m, nil
}

func writeAtomic(path string, data []byte) error {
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
	if err := tmp.Close(); err != nil {
		return err
	}
	return retryBusy(func() error { return os.Rename(tmp.Name(), path) })
}

// retryBusy runs f until it succeeds, fails for a reason other than another
// process holding the file for a moment (busy), or a second has passed.
func retryBusy(f func() error) error {
	deadline := time.Now().Add(time.Second)
	for {
		err := f()
		if err == nil || !busy(err) || time.Now().After(deadline) {
			return err
		}
		time.Sleep(10 * time.Millisecond)
	}
}
