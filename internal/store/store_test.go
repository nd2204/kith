package store_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/store"
)

var (
	project = change.ProjectID{0x01}
	config  = change.ConfigID{0x02}
)

func newKey(t testing.TB) ed25519.PrivateKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return priv
}

func newChange(t testing.TB, key ed25519.PrivateKey, body string, parents ...change.Hash) change.Change {
	t.Helper()
	c, err := change.New(change.Header{Format: 1, Project: project, Config: config, Parents: parents}, []byte(body), key)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func openStore(t testing.TB, dataDir string) *store.Store {
	t.Helper()
	s, err := store.Open(dataDir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func heads(t testing.TB, l *store.Log) []change.Hash {
	t.Helper()
	h, err := l.Heads()
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func sorted(hs ...change.Hash) []change.Hash {
	hs = slices.Clone(hs)
	slices.SortFunc(hs, func(a, b change.Hash) int { return slices.Compare(a[:], b[:]) })
	return hs
}

func TestPutThenGetFromAnotherOpen(t *testing.T) {
	dataDir := t.TempDir()
	c := newChange(t, newKey(t), "first")
	if err := openStore(t, dataDir).Log(project, config).Put(c); err != nil {
		t.Fatal(err)
	}

	// A second process opening the same data dir sees it.
	got, err := openStore(t, dataDir).Log(project, config).Get(c.Hash())
	if err != nil {
		t.Fatal(err)
	}
	if got.Hash() != c.Hash() || string(got.Body()) != "first" {
		t.Errorf("got %s %q", got.Hash(), got.Body())
	}
}

func TestGetUnknownHash(t *testing.T) {
	l := openStore(t, t.TempDir()).Log(project, config)
	if _, err := l.Get(change.Hash{0xff}); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("err = %v, want ErrNotFound", err)
	}
}

func TestHeadsFollowTheDAG(t *testing.T) {
	l := openStore(t, t.TempDir()).Log(project, config)
	if h := heads(t, l); len(h) != 0 {
		t.Fatalf("empty log has heads %x", h)
	}
	key := newKey(t)
	root := newChange(t, key, "root")
	a := newChange(t, key, "a", root.Hash())
	b := newChange(t, key, "b", root.Hash())
	merge := newChange(t, key, "merge", a.Hash(), b.Hash())

	steps := []struct {
		put  change.Change
		want []change.Hash
	}{
		{root, []change.Hash{root.Hash()}},
		{a, []change.Hash{a.Hash()}},
		{b, sorted(a.Hash(), b.Hash())}, // concurrent: two heads
		{merge, []change.Hash{merge.Hash()}},
		{a, []change.Hash{merge.Hash()}}, // putting a known Change again changes nothing
	}
	for _, s := range steps {
		if err := l.Put(s.put); err != nil {
			t.Fatalf("Put %q: %v", s.put.Body(), err)
		}
		if got := heads(t, l); !slices.Equal(got, s.want) {
			t.Errorf("after %q heads = %x, want %x", s.put.Body(), got, s.want)
		}
	}
}

// The store stays closed under ancestry: sync fetches backwards, then puts
// parents before children.
func TestPutRejectsMissingParent(t *testing.T) {
	l := openStore(t, t.TempDir()).Log(project, config)
	orphan := newChange(t, newKey(t), "orphan", change.Hash{0xee})
	if err := l.Put(orphan); !errors.Is(err, store.ErrMissingParent) {
		t.Errorf("err = %v, want ErrMissingParent", err)
	}
	if _, err := l.Get(orphan.Hash()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("orphan was stored: %v", err)
	}
}

func TestPutRejectsChangeOfAnotherLog(t *testing.T) {
	s := openStore(t, t.TempDir())
	c := newChange(t, newKey(t), "for config")
	if err := s.Log(project, change.ConfigID{0x99}).Put(c); err == nil {
		t.Error("Change of another Config was stored")
	}
	if err := s.Log(project, change.ConfigID{}).Put(c); err == nil {
		t.Error("Config Change was stored in the Project log")
	}
}

func TestLogsAreSeparate(t *testing.T) {
	s := openStore(t, t.TempDir())
	c := newChange(t, newKey(t), "x")
	if err := s.Log(project, config).Put(c); err != nil {
		t.Fatal(err)
	}
	other := s.Log(project, change.ConfigID{})
	if h := heads(t, other); len(h) != 0 {
		t.Errorf("Project log heads = %x", h)
	}
	if _, err := other.Get(c.Hash()); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Config Change visible in Project log: %v", err)
	}
}

func TestDeletedCacheIsRebuiltFromLog(t *testing.T) {
	dataDir := t.TempDir()
	l := openStore(t, dataDir).Log(project, config)
	key := newKey(t)
	root := newChange(t, key, "root")
	a := newChange(t, key, "a", root.Hash())
	b := newChange(t, key, "b", root.Hash())
	for _, c := range []change.Change{root, a, b} {
		if err := l.Put(c); err != nil {
			t.Fatal(err)
		}
	}
	want := heads(t, l)

	if err := os.RemoveAll(filepath.Join(dataDir, "store", "cache")); err != nil {
		t.Fatal(err)
	}
	l = openStore(t, dataDir).Log(project, config)
	if got := heads(t, l); !slices.Equal(got, want) {
		t.Errorf("rebuilt heads = %x, want %x", got, want)
	}
	// And writing on top of a rebuilt cache keeps working.
	merge := newChange(t, key, "merge", a.Hash(), b.Hash())
	if err := l.Put(merge); err != nil {
		t.Fatal(err)
	}
	if got := heads(t, l); !slices.Equal(got, []change.Hash{merge.Hash()}) {
		t.Errorf("heads = %x", got)
	}
}

// A Change file written but not yet counted in heads (a crash between the two
// writes, or a Change copied in by hand) is picked up on the next read.
func TestStaleCacheIsRebuilt(t *testing.T) {
	dataDir := t.TempDir()
	key := newKey(t)
	root := newChange(t, key, "root")
	a := newChange(t, key, "a", root.Hash())

	// Build the expected on-disk Change file in a scratch store.
	scratch := t.TempDir()
	sl := openStore(t, scratch).Log(project, config)
	for _, c := range []change.Change{root, a} {
		if err := sl.Put(c); err != nil {
			t.Fatal(err)
		}
	}

	l := openStore(t, dataDir).Log(project, config)
	if err := l.Put(root); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(scratch, findFile(t, scratch, a.Hash().String()))
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(scratch, rel))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, rel), data, 0o600); err != nil {
		t.Fatal(err)
	}

	if got := heads(t, l); !slices.Equal(got, []change.Hash{a.Hash()}) {
		t.Errorf("heads = %x, want %x", got, a.Hash())
	}
}

func findFile(t *testing.T, root, name string) string {
	t.Helper()
	var found string
	filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err == nil && d.Name() == name {
			found = path
		}
		return nil
	})
	if found == "" {
		t.Fatalf("no file %s under %s", name, root)
	}
	return found
}

func TestStoreRecordsSchema(t *testing.T) {
	dataDir := t.TempDir()
	openStore(t, dataDir)
	b, err := os.ReadFile(filepath.Join(dataDir, "store", "schema"))
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "1\n" {
		t.Errorf("schema file = %q, want %q", b, "1\n")
	}
}

func TestOpenRefusesNewerSchema(t *testing.T) {
	dataDir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dataDir, "store"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dataDir, "store", "schema"), []byte("2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := store.Open(dataDir)
	if !errors.Is(err, store.ErrSchemaTooNew) {
		t.Errorf("err = %v, want ErrSchemaTooNew", err)
	}
}

// A cache written by a kith with a different cache layout is discarded and
// rebuilt rather than misread.
func TestUnknownCacheVersionIsRebuilt(t *testing.T) {
	dataDir := t.TempDir()
	l := openStore(t, dataDir).Log(project, config)
	c := newChange(t, newKey(t), "root")
	if err := l.Put(c); err != nil {
		t.Fatal(err)
	}
	headsFile := findFile(t, filepath.Join(dataDir, "store", "cache"), "heads")
	if err := os.WriteFile(headsFile, []byte("kith-heads 99\nwhatever\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := heads(t, l); !slices.Equal(got, []change.Hash{c.Hash()}) {
		t.Errorf("heads = %x", got)
	}
}

func TestAllReturnsEveryChangeInTheLog(t *testing.T) {
	l := openStore(t, t.TempDir()).Log(project, config)
	key := newKey(t)
	a := newChange(t, key, "a")
	b := newChange(t, key, "b", a.Hash())
	for _, c := range []change.Change{a, b} {
		if err := l.Put(c); err != nil {
			t.Fatal(err)
		}
	}
	all, err := l.All()
	if err != nil {
		t.Fatal(err)
	}
	var got []change.Hash
	for _, c := range all {
		got = append(got, c.Hash())
	}
	if want := sorted(a.Hash(), b.Hash()); !slices.Equal(sorted(got...), want) {
		t.Errorf("All = %v, want %v", got, want)
	}
}

func TestAllOfAnEmptyLog(t *testing.T) {
	all, err := openStore(t, t.TempDir()).Log(project, config).All()
	if err != nil || len(all) != 0 {
		t.Errorf("All = %v, %v; want nothing", all, err)
	}
}

func TestProjectsListsEveryProjectLog(t *testing.T) {
	s := openStore(t, t.TempDir())
	if ids, err := s.Projects(); err != nil || len(ids) != 0 {
		t.Fatalf("Projects on a new store = %v, %v", ids, err)
	}
	key := newKey(t)
	p1, p2 := change.ProjectID{0x0a}, change.ProjectID{0x0b}
	for _, p := range []change.ProjectID{p2, p1} {
		c, err := change.New(change.Header{Format: 1, Project: p}, []byte("genesis"), key)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Log(p, change.ConfigID{}).Put(c); err != nil {
			t.Fatal(err)
		}
	}
	// A Config log alone does not make a Project known.
	orphan := change.ProjectID{0x0c}
	c, err := change.New(change.Header{Format: 1, Project: orphan, Config: config}, []byte("x"), key)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Log(orphan, config).Put(c); err != nil {
		t.Fatal(err)
	}
	ids, err := s.Projects()
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(ids, []change.ProjectID{p1, p2}) {
		t.Errorf("Projects = %v, want [%v %v]", ids, p1, p2)
	}
}

func TestOnPutHearsOnlyChangesNewToTheLog(t *testing.T) {
	s := openStore(t, t.TempDir())
	n := 0
	s.OnPut = func() { n++ }
	l := s.Log(project, config)
	c := newChange(t, newKey(t), "a")
	for range 2 {
		if err := l.Put(c); err != nil {
			t.Fatal(err)
		}
	}
	if err := l.Put(newChange(t, newKey(t), "b", change.Hash{0xff})); err == nil {
		t.Fatal("Put with a missing parent succeeded")
	}
	if n != 1 {
		t.Errorf("OnPut called %d times, want 1: once for the new Change, not for the repeat or the refused one", n)
	}
}

func TestForgetRemovesAProjectsLogsAndKeepsThemGone(t *testing.T) {
	dataDir := t.TempDir()
	s := openStore(t, dataDir)
	key := newKey(t)
	projectLog := s.Log(project, change.ConfigID{})
	genesis, err := change.New(change.Header{Format: 1, Project: project}, []byte("genesis"), key)
	if err != nil {
		t.Fatal(err)
	}
	if err := projectLog.Put(genesis); err != nil {
		t.Fatal(err)
	}
	first := newChange(t, key, "first")
	if err := s.Log(project, config).Put(first); err != nil {
		t.Fatal(err)
	}
	other := change.ProjectID{0x09}
	otherGenesis, err := change.New(change.Header{Format: 1, Project: other}, []byte("other"), key)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Log(other, change.ConfigID{}).Put(otherGenesis); err != nil {
		t.Fatal(err)
	}

	if err := s.Forget(project); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{"logs", "cache"} {
		if _, err := os.Stat(filepath.Join(dataDir, "store", dir, project.String())); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("store/%s/%s still there: %v", dir, project, err)
		}
	}
	if ids, err := s.Projects(); err != nil || !slices.Equal(ids, []change.ProjectID{other}) {
		t.Errorf("Projects() = %v, %v; want only the other Project", ids, err)
	}

	// A sync still under way cannot bring the Project back, even from
	// another process opening the store.
	s2 := openStore(t, dataDir)
	if err := s2.Log(project, change.ConfigID{}).Put(genesis); !errors.Is(err, store.ErrForgotten) {
		t.Errorf("Put of the Project log after Forget: %v, want ErrForgotten", err)
	}
	if err := s2.Log(project, config).Put(first); !errors.Is(err, store.ErrForgotten) {
		t.Errorf("Put of a Config log after Forget: %v, want ErrForgotten", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "store", "logs", project.String())); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused Put left the log directory behind: %v", err)
	}
	if _, err := s2.Log(project, config).Heads(); err != nil {
		t.Errorf("Heads of a forgotten log: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dataDir, "store", "logs", project.String())); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("reading a forgotten log made its directory: %v", err)
	}
	if hs := heads(t, s.Log(other, change.ConfigID{})); !slices.Equal(hs, []change.Hash{otherGenesis.Hash()}) {
		t.Errorf("the other Project's heads = %v", hs)
	}

	// Joining the Project again takes it back.
	if err := s2.Unforget(project); err != nil {
		t.Fatal(err)
	}
	if err := s2.Log(project, change.ConfigID{}).Put(genesis); err != nil {
		t.Errorf("Put after Unforget: %v", err)
	}
}
