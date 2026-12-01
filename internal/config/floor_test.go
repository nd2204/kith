package config_test

import (
	"errors"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/config"
	"github.com/nd2204/kith/internal/project"
)

// raise has a raise the Project's Format floor to floor.
func (w *world) raise(t *testing.T, floor uint16) {
	t.Helper()
	d := w.proj.NextDraft([]project.Op{project.RaiseFormatFloor{Floor: floor}}, noon.Add(3*time.Minute))
	c, err := project.Build(d, w.a.key)
	if err != nil {
		t.Fatal(err)
	}
	w.log = append(w.log, c)
	if w.proj, err = project.Replay(w.log); err != nil {
		t.Fatal(err)
	}
	w.dev, _ = w.proj.ConfigByName("dev")
}

func TestAConfigFreezesAtTheChangesThisKithCannotRead(t *testing.T) {
	w := newWorld(t, grantA)
	first := w.create(t)
	set := write(t, w.replay(t, w.a, first), w.a, 4*time.Minute, config.Set{Key: "DB_URL", Value: "postgres://old"})
	w.raise(t, change.MaxFormat+1)
	// A newer kith writes at the raised floor; this one cannot read it.
	future, err := change.New(change.Header{
		Format: change.MaxFormat + 1, Project: w.proj.ID, Config: w.dev.ID, Epoch: 1,
		Parents: []change.Hash{set.Hash()},
	}, []byte("sealed by a newer kith"), w.b.key)
	if err != nil {
		t.Fatal(err)
	}

	st := w.replay(t, w.a, first, set, future)
	if v, _ := st.Get("DB_URL"); v != "postgres://old" {
		t.Errorf("DB_URL = %q, want the value from before the unreadable change", v)
	}
	if n := st.Unreadable(); n != 1 {
		t.Errorf("Unreadable() = %d, want 1", n)
	}
	if _, err := st.Write([]config.Op{config.Set{Key: "DB_URL", Value: "x"}}, noon.Add(time.Hour), w.a.key); !errors.Is(err, change.ErrFormatTooNew) {
		t.Errorf("Write above this kith's format: error = %v, want ErrFormatTooNew", err)
	}
	if _, err := st.Wrap(w.proj.Machines, noon.Add(time.Hour), w.a.key); !errors.Is(err, change.ErrFormatTooNew) {
		t.Errorf("Wrap above this kith's format: error = %v, want ErrFormatTooNew", err)
	}
}

func TestRaisingTheFloorKeepsAConfigsHistory(t *testing.T) {
	w := newWorld(t, grantA)
	first := w.create(t)
	set := write(t, w.replay(t, w.a, first), w.a, 4*time.Minute, config.Set{Key: "DB_URL", Value: "postgres://old"})
	w.raise(t, change.MaxFormat+1)

	st := w.replay(t, w.a, first, set)
	if v, ok := st.Get("DB_URL"); !ok || v != "postgres://old" {
		t.Errorf("DB_URL = %q, %v; history written below the new floor must stay valid", v, ok)
	}
	if n := st.Unreadable(); n != 0 {
		t.Errorf("Unreadable() = %d, want 0", n)
	}
}
