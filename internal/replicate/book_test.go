package replicate

import (
	"crypto/ed25519"
	"crypto/rand"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// Two kith processes on one computer, an Agent and `kith sync`, read and
// replace the address book at once; each has its own Book, so nothing but
// the file system orders them. On Windows a file being replaced cannot be
// opened, and a file open for reading cannot be replaced, for a moment:
// neither may fail the sync.
func TestBookSharedByTwoProcesses(t *testing.T) {
	path := filepath.Join(t.TempDir(), "addresses.json")
	books := []*Book{OpenBook(path), OpenBook(path)}
	var wg sync.WaitGroup
	errs := make(chan error, 2*len(books))
	for _, b := range books {
		key, _, err := ed25519.GenerateKey(rand.Reader)
		if err != nil {
			t.Fatal(err)
		}
		wg.Add(2)
		go func() {
			defer wg.Done()
			for range 200 {
				if err := b.Record(Address{Machine: key, Addr: "127.0.0.1:5484", Seen: time.Now()}); err != nil {
					errs <- err
					return
				}
			}
		}()
		go func() {
			defer wg.Done()
			for range 200 {
				if _, err := b.Addresses(); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Error(err)
	}
}
