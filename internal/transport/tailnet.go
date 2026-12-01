package transport

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"tailscale.com/client/local"
	"tailscale.com/ipn"
	"tailscale.com/tailcfg"
)

// ErrAddressChanged is what a Tailnet listener's Accept returns once this
// computer's tailnet addresses are no longer the ones it bound.
var ErrAddressChanged = errors.New("tailnet addresses changed")

// Tailnet is the Transport over the tailnet tailscaled already runs, reached
// through its LocalAPI.
type Tailnet struct {
	// Poll is how often Listen checks tailscaled; zero means 5 seconds.
	Poll time.Duration
	// status returns this computer's tailnet IPs, none while tailscaled is
	// not running or not logged in. Tests replace it.
	status func(context.Context) ([]netip.Addr, error)
	// bus subscribes to tailscaled's IPN bus, returning the function that
	// reads its next message. Tests replace it.
	bus    func(context.Context) (func() (ipn.Notify, error), error)
	client *local.Client
}

// NewTailnet returns the Transport over the local tailscaled.
func NewTailnet() *Tailnet {
	t := &Tailnet{client: &local.Client{}}
	t.status = func(ctx context.Context) ([]netip.Addr, error) {
		st, err := t.client.StatusWithoutPeers(ctx)
		if err != nil {
			return nil, err
		}
		if st.BackendState != "Running" {
			return nil, nil
		}
		return st.TailscaleIPs, nil
	}
	t.bus = func(ctx context.Context) (func() (ipn.Notify, error), error) {
		w, err := t.client.WatchIPNBus(ctx, ipn.NotifyInitialStatus|ipn.NotifyPeerChanges)
		if err != nil {
			return nil, err
		}
		context.AfterFunc(ctx, func() { w.Close() })
		return w.Next, nil
	}
	return t
}

// WatchPeers follows tailscaled's IPN bus and calls online each time a
// peer goes from offline, or unknown, to online.
func (t *Tailnet) WatchPeers(ctx context.Context, online func()) error {
	next, err := t.bus(ctx)
	if err != nil {
		return err
	}
	seen := map[tailcfg.StableNodeID]bool{}
	for {
		n, err := next()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		if st := n.InitialStatus; st != nil {
			for _, p := range st.Peer {
				seen[p.ID] = p.Online
			}
		}
		for _, p := range n.PeersChanged {
			now := p.Online != nil && *p.Online
			if now && !seen[p.StableID] {
				online()
			}
			seen[p.StableID] = now
		}
	}
}

func (t *Tailnet) poll() time.Duration {
	if t.Poll > 0 {
		return t.Poll
	}
	return 5 * time.Second
}

// Listen binds port on every tailnet IP of this computer, waiting until
// tailscaled is up and has one.
func (t *Tailnet) Listen(ctx context.Context, port int) (net.Listener, error) {
	for {
		ips, err := t.status(ctx)
		if err == nil && len(ips) > 0 {
			return t.bind(ctx, ips, port)
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(t.poll()):
		}
	}
}

func (t *Tailnet) bind(ctx context.Context, ips []netip.Addr, port int) (net.Listener, error) {
	ips = slices.Clone(ips)
	slices.SortFunc(ips, netip.Addr.Compare)
	var lc net.ListenConfig
	m := &multiListener{conns: make(chan net.Conn), done: make(chan struct{})}
	for _, ip := range ips {
		l, err := lc.Listen(ctx, "tcp", netip.AddrPortFrom(ip, uint16(port)).String())
		if err != nil {
			m.close(nil)
			return nil, fmt.Errorf("listen on tailnet address %s: %w", ip, err)
		}
		m.ls = append(m.ls, l)
	}
	for _, l := range m.ls {
		go m.accept(l)
	}
	go func() {
		for {
			select {
			case <-m.done:
				return
			case <-time.After(t.poll()):
			}
			now, err := t.status(context.Background())
			if err != nil {
				now = nil
			}
			slices.SortFunc(now, netip.Addr.Compare)
			if !slices.Equal(now, ips) {
				m.close(ErrAddressChanged)
				return
			}
		}
	}()
	return m, nil
}

// Dial connects to addr through tailscaled, which works whether it runs a
// TUN device or userspace networking.
func (t *Tailnet) Dial(ctx context.Context, addr string) (net.Conn, error) {
	host, p, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	port, err := strconv.ParseUint(p, 10, 16)
	if err != nil {
		return nil, fmt.Errorf("bad port in %q", addr)
	}
	return t.client.DialTCP(ctx, host, uint16(port))
}

// Name is this computer's MagicDNS name on the tailnet.
func (t *Tailnet) Name(ctx context.Context) (string, error) {
	st, err := t.client.StatusWithoutPeers(ctx)
	if err != nil {
		return "", fmt.Errorf("ask tailscaled for this computer's name: %w", err)
	}
	if st.BackendState != "Running" || st.Self == nil || st.Self.DNSName == "" {
		return "", errors.New("tailscale is not up on this computer; run `tailscale up` first")
	}
	return strings.TrimSuffix(st.Self.DNSName, "."), nil
}

// WhoIs asks tailscaled who owns remote.
func (t *Tailnet) WhoIs(ctx context.Context, remote net.Addr) string {
	w, err := t.client.WhoIs(ctx, remote.String())
	if err != nil || w == nil {
		return ""
	}
	var user, host string
	if w.UserProfile != nil {
		user = w.UserProfile.LoginName
	}
	if w.Node != nil {
		host = w.Node.ComputedName
		if host == "" {
			host, _, _ = strings.Cut(w.Node.Name, ".")
		}
	}
	switch {
	case user != "" && host != "":
		return user + " on " + host
	case user != "":
		return user
	}
	return host
}

// multiListener accepts from several listeners as one.
type multiListener struct {
	ls    []net.Listener
	conns chan net.Conn
	done  chan struct{}
	once  sync.Once
	err   error
}

func (m *multiListener) accept(l net.Listener) {
	for {
		c, err := l.Accept()
		if err != nil {
			m.close(err)
			return
		}
		select {
		case m.conns <- c:
		case <-m.done:
			c.Close()
			return
		}
	}
}

func (m *multiListener) Accept() (net.Conn, error) {
	select {
	case c := <-m.conns:
		return c, nil
	case <-m.done:
		return nil, m.err
	}
}

// close shuts every listener; Accept then returns err.
func (m *multiListener) close(err error) {
	m.once.Do(func() {
		if err == nil {
			err = net.ErrClosed
		}
		m.err = err
		close(m.done)
		for _, l := range m.ls {
			l.Close()
		}
	})
}

func (m *multiListener) Close() error { m.close(nil); return nil }

func (m *multiListener) Addr() net.Addr { return m.ls[0].Addr() }

// Addrs returns the address of every listener, for tests.
func (m *multiListener) Addrs() []net.Addr {
	out := make([]net.Addr, len(m.ls))
	for i, l := range m.ls {
		out[i] = l.Addr()
	}
	return out
}
