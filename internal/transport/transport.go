// Package transport is how kith reaches other Machines (PRD 11.4). It only
// moves bytes: who is on the other end is proven above it, by mTLS from the
// Machines' keys, never by the network.
//
// v1 rides the tailnet the computer already has (Tailscale or Headscale),
// through tailscaled's LocalAPI. Tests use Loopback. A later adapter can
// embed the tailnet with tsnet without touching the sync protocol.
package transport

import (
	"context"
	"net"
	"strconv"
)

// DefaultPort is the port the Agent listens on unless told otherwise
// (PRD 22). It spells "kith" on a phone keypad.
const DefaultPort = 5484

// Transport binds and dials stream connections between Machines.
type Transport interface {
	// Listen binds port on this computer's addresses on the network, and
	// only those. It waits while the network is not up yet, until ctx ends.
	// The listener fails its Accept once those addresses change; the caller
	// then listens again.
	Listen(ctx context.Context, port int) (net.Listener, error)
	// Dial connects to addr, a host:port on the network.
	Dial(ctx context.Context, addr string) (net.Conn, error)
	// Name is the host other computers on the network reach this one at:
	// its MagicDNS name on the tailnet.
	Name(ctx context.Context) (string, error)
	// WhoIs says who the network says is at remote, as "user on host",
	// for an Admin to check a join request against; empty if it cannot
	// tell. It is a second check only (PRD 9.2).
	WhoIs(ctx context.Context, remote net.Addr) string
	// WatchPeers calls online whenever another computer on the network
	// comes online, until ctx ends or watching fails. online must not
	// block.
	WatchPeers(ctx context.Context, online func()) error
}

// Loopback is a Transport over 127.0.0.1, for tests and for several
// Machines on one computer.
type Loopback struct{}

func (Loopback) Listen(ctx context.Context, port int) (net.Listener, error) {
	var lc net.ListenConfig
	return lc.Listen(ctx, "tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
}

// Name is the loopback address itself.
func (Loopback) Name(context.Context) (string, error) { return "127.0.0.1", nil }

// WhoIs knows nobody on loopback.
func (Loopback) WhoIs(context.Context, net.Addr) string { return "" }

// WatchPeers hears nothing on loopback: it waits for ctx.
func (Loopback) WatchPeers(ctx context.Context, _ func()) error {
	<-ctx.Done()
	return nil
}

func (Loopback) Dial(ctx context.Context, addr string) (net.Conn, error) {
	var d net.Dialer
	return d.DialContext(ctx, "tcp", addr)
}
