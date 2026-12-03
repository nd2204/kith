package replicate

import (
	"context"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/change"
)

// peer returns what m's Node knows of other, failing if nothing.
func (m *tm) peer(t *testing.T, other *tm) Peer {
	t.Helper()
	ps, err := m.node.Peers()
	if err != nil {
		t.Fatalf("%s: Peers: %v", m.name, err)
	}
	for _, p := range ps {
		if p.Machine.Equal(other.pub()) {
			return p
		}
	}
	t.Fatalf("%s knows nothing of %s: %+v", m.name, other.name, ps)
	return Peer{}
}

func (m *tm) behind(t *testing.T, other *tm, id change.ProjectID) int {
	t.Helper()
	n, ok := m.peer(t, other).Behind[id]
	if !ok {
		t.Fatalf("%s does not know how far behind %s is", m.name, other.name)
	}
	return n
}

func TestPeersCountsTheChangesAPeerLacksSinceTheLastSync(t *testing.T) {
	a, b := newTM(t, "alpha"), newTM(t, "bravo")
	id := found(t, a, member{m: b, grant: true})
	b.serve(t)
	a.node.Now = a.now

	a.sync(t, b)
	p := a.peer(t, b)
	if p.Seen.IsZero() || !p.Failed.IsZero() {
		t.Errorf("after a sync: seen %v, failed %v", p.Seen, p.Failed)
	}
	if n := a.behind(t, b, id); n != 0 {
		t.Errorf("behind right after a sync = %d, want 0", n)
	}

	a.setValue(t, id, "dev", "K", "1")
	a.setValue(t, id, "dev", "K", "2")
	if n := a.behind(t, b, id); n != 2 {
		t.Errorf("behind after two writes = %d, want 2", n)
	}
	a.sync(t, b)
	if n := a.behind(t, b, id); n != 0 {
		t.Errorf("behind after syncing them = %d, want 0", n)
	}
}

func TestPeersCountsOnlyTheLogsThePeerMayHold(t *testing.T) {
	a, b := newTM(t, "alpha"), newTM(t, "bravo")
	id := found(t, a, member{m: b})
	b.serve(t)
	a.sync(t, b)
	a.setValue(t, id, "dev", "K", "1")
	if n := a.behind(t, b, id); n != 0 {
		t.Errorf("behind = %d; bravo has no Grant on dev, so lacks nothing", n)
	}
}

func TestChangesAPeerSentAreNotWhatItLacks(t *testing.T) {
	a, b := newTM(t, "alpha"), newTM(t, "bravo")
	id := found(t, a, member{m: b, grant: true})
	a.serve(t)
	b.serve(t)
	a.sync(t, b)

	// bravo writes and pushes to alpha, which never calls back.
	b.setValue(t, id, "dev", "B", "1")
	b.sync(t, a)
	if n := a.behind(t, b, id); n != 0 {
		t.Errorf("behind = %d; bravo wrote the Change alpha holds", n)
	}
	// What bravo fetched from alpha's own writes is no longer lacking.
	a.setValue(t, id, "dev", "A", "1")
	b.sync(t, a)
	if n := a.behind(t, b, id); n != 0 {
		t.Errorf("behind = %d after bravo fetched alpha's write", n)
	}
}

func TestBehindIsUnknownUntilASyncCompletes(t *testing.T) {
	a, b := newTM(t, "alpha"), newTM(t, "bravo")
	id := found(t, a, member{m: b, grant: true})
	a.serve(t)
	// bravo calls alpha: alpha hears from it but has not synced with it.
	b.sync(t, a)
	p := a.peer(t, b)
	if p.Seen.IsZero() {
		t.Error("alpha did not note hearing from bravo")
	}
	if _, ok := p.Behind[id]; ok {
		t.Errorf("behind known before alpha synced with bravo: %v", p.Behind)
	}
}

func TestAFailedSyncIsNoted(t *testing.T) {
	a, b := newTM(t, "alpha"), newTM(t, "bravo")
	found(t, a, member{m: b, grant: true})
	b.serve(t)
	a.sync(t, b)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if _, err := a.node.Sync(ctx, blackhole(t), b.pub()); err == nil {
		t.Fatal("sync with a black hole succeeded")
	}
	p := a.peer(t, b)
	if p.Failed.IsZero() || p.Failed.Before(p.Seen) || p.Err == "" {
		t.Errorf("after a failed sync: seen %v, failed %v, err %q", p.Seen, p.Failed, p.Err)
	}
}
