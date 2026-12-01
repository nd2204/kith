package transport

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"tailscale.com/ipn"
	"tailscale.com/ipn/ipnstate"
	"tailscale.com/tailcfg"
	"tailscale.com/types/key"
)

// fakeStatus stands in for tailscaled: it reports ips, which the test
// changes.
type fakeStatus struct {
	mu    sync.Mutex
	ips   []netip.Addr
	calls int
}

func (f *fakeStatus) set(ips ...string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ips = nil
	for _, s := range ips {
		f.ips = append(f.ips, netip.MustParseAddr(s))
	}
}

func (f *fakeStatus) status(context.Context) ([]netip.Addr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls++
	return f.ips, nil
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestTailnetListenBindsOnlyTailnetIPsAtThePort(t *testing.T) {
	f := &fakeStatus{}
	f.set("127.0.0.1")
	tn := &Tailnet{Poll: 10 * time.Millisecond, status: f.status}
	port := freePort(t)
	l, err := tn.Listen(context.Background(), port)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	addrs := l.(*multiListener).Addrs()
	if len(addrs) != 1 || addrs[0].String() != netip.AddrPortFrom(netip.MustParseAddr("127.0.0.1"), uint16(port)).String() {
		t.Fatalf("bound %v, want only 127.0.0.1:%d", addrs, port)
	}
	go func() {
		c, err := net.Dial("tcp", addrs[0].String())
		if err == nil {
			c.Close()
		}
	}()
	c, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
}

func TestTailnetListenWaitsForTailscaled(t *testing.T) {
	f := &fakeStatus{}
	tn := &Tailnet{Poll: 10 * time.Millisecond, status: f.status}
	done := make(chan net.Listener)
	go func() {
		l, err := tn.Listen(context.Background(), freePort(t))
		if err != nil {
			t.Error(err)
		}
		done <- l
	}()
	select {
	case <-done:
		t.Fatal("Listen returned before tailscaled had an IP")
	case <-time.After(50 * time.Millisecond):
	}
	f.set("127.0.0.1")
	select {
	case l := <-done:
		l.Close()
	case <-time.After(2 * time.Second):
		t.Fatal("Listen did not bind once the IP appeared")
	}
}

func TestTailnetListenGivesUpWithItsContext(t *testing.T) {
	tn := &Tailnet{Poll: 10 * time.Millisecond, status: (&fakeStatus{}).status}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := tn.Listen(ctx, freePort(t)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Listen = %v, want the context's error", err)
	}
}

func TestTailnetListenerFailsWhenAddressesChange(t *testing.T) {
	f := &fakeStatus{}
	f.set("127.0.0.1")
	tn := &Tailnet{Poll: 10 * time.Millisecond, status: f.status}
	l, err := tn.Listen(context.Background(), freePort(t))
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	f.set()
	errc := make(chan error)
	go func() {
		_, err := l.Accept()
		errc <- err
	}()
	select {
	case err := <-errc:
		if !errors.Is(err, ErrAddressChanged) {
			t.Fatalf("Accept = %v, want ErrAddressChanged", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("Accept kept waiting after the tailnet address went away")
	}
}

// fakeBus plays a fixed list of IPN bus messages, then fails.
func fakeBus(msgs ...ipn.Notify) func(context.Context) (func() (ipn.Notify, error), error) {
	return func(context.Context) (func() (ipn.Notify, error), error) {
		i := 0
		return func() (ipn.Notify, error) {
			if i == len(msgs) {
				return ipn.Notify{}, errors.New("bus closed")
			}
			i++
			return msgs[i-1], nil
		}, nil
	}
}

func peerNode(id string, online bool) *tailcfg.Node {
	return &tailcfg.Node{StableID: tailcfg.StableNodeID(id), Online: &online}
}

func TestWatchPeersHearsOnlyPeersComingOnline(t *testing.T) {
	initial := &ipnstate.Status{Peer: map[key.NodePublic]*ipnstate.PeerStatus{
		key.NewNode().Public(): {ID: "sleepy", Online: false},
		key.NewNode().Public(): {ID: "awake", Online: true},
	}}
	tn := &Tailnet{bus: fakeBus(
		ipn.Notify{InitialStatus: initial},
		ipn.Notify{PeersChanged: []*tailcfg.Node{peerNode("awake", true)}},    // still online: nothing new
		ipn.Notify{PeersChanged: []*tailcfg.Node{peerNode("sleepy", true)}},   // came online
		ipn.Notify{PeersChanged: []*tailcfg.Node{peerNode("awake", false)}},   // went offline
		ipn.Notify{PeersChanged: []*tailcfg.Node{peerNode("awake", true)}},    // back online
		ipn.Notify{PeersChanged: []*tailcfg.Node{peerNode("newcomer", true)}}, // joined the tailnet online
	)}
	n := 0
	err := tn.WatchPeers(context.Background(), func() { n++ })
	if err == nil {
		t.Fatal("WatchPeers returned nil after the bus failed")
	}
	if n != 3 {
		t.Errorf("online called %d times, want 3: sleepy, awake again, newcomer", n)
	}
}
