package ipc_test

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/ipc"
)

// serve runs a over a socket in a short temporary state dir and returns a
// client for it.
func serve(t *testing.T, a *ipc.Agent) *ipc.Client {
	t.Helper()
	dir, err := os.MkdirTemp("", "k")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ln, err := ipc.Listen(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() { done <- a.Serve(ctx, ln) }()
	t.Cleanup(func() {
		cancel()
		<-done
	})
	c, err := ipc.Dial(dir)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestPeersCarriesWhatTheAgentKnows(t *testing.T) {
	seen := time.Date(2026, 12, 3, 9, 0, 0, 0, time.UTC)
	want := ipc.Peer{Machine: "ab12", Seen: seen, Behind: map[string]int{"p1": 3}}
	c := serve(t, &ipc.Agent{Peers: func() ([]ipc.Peer, error) { return []ipc.Peer{want}, nil }})
	got, err := c.Peers(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Machine != "ab12" || !got[0].Seen.Equal(seen) || got[0].Behind["p1"] != 3 || !got[0].Failed.IsZero() {
		t.Fatalf("peers = %+v, want %+v", got, want)
	}
}

func TestPeersOfAnAgentThatTracksNoneIsEmpty(t *testing.T) {
	c := serve(t, &ipc.Agent{})
	got, err := c.Peers(context.Background())
	if err != nil || len(got) != 0 {
		t.Fatalf("peers = %+v, %v; want none", got, err)
	}
}
