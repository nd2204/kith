package cli_test

import (
	"context"
	"net"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/transport"
)

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

// startAgent runs `kith agent` on b until the test ends and returns its
// address once it accepts connections.
func startAgent(t *testing.T, b *box) string {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	agent := *b
	agent.ctx = ctx
	port := freePort(t)
	done := make(chan string)
	go func() {
		code, _, stderr := agent.run(t, "agent", "--port", strconv.Itoa(port))
		if code != 0 {
			t.Errorf("agent exit code %d: %s", code, stderr)
		}
		done <- stderr
	}()
	t.Cleanup(func() {
		cancel()
		t.Logf("agent stderr:\n%s", <-done)
	})
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	for range 200 {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			return addr
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("agent never listened")
	return ""
}

func configNames(t *testing.T, b *box) []string {
	t.Helper()
	out := b.mustRun(t, "", "configs", "list")
	var names []string
	for _, line := range strings.Split(strings.TrimSpace(out), "\n")[1:] {
		names = append(names, strings.Fields(line)[0])
	}
	slices.Sort(names)
	return names
}

func TestSyncWithAnAgentConvergesBothWays(t *testing.T) {
	a, b := newBox(t, "alpha"), newBox(t, "bravo")
	a.transport, b.transport = transport.Loopback{}, transport.Loopback{}
	a.mustRun(t, "alice\n", "projects", "create", "app", "--environments", "dev")
	admit(t, a, b, "bob", true)
	a.mustRun(t, "", "environments", "create", "staging")
	b.mustRun(t, "", "environments", "create", "qa")
	addr := startAgent(t, a)

	code, stdout, stderr := b.run(t, "sync", "--addr", addr)
	if code != 0 {
		t.Fatalf("sync exit code %d: %s", code, stderr)
	}
	if stdout != "" {
		t.Errorf("sync wrote to stdout: %q", stdout)
	}
	if !strings.Contains(stderr, "synced with alpha ("+addr+")") {
		t.Errorf("stderr = %q, want it to name alpha", stderr)
	}
	want := []string{"dev", "qa", "staging"}
	for _, bx := range []*box{a, b} {
		if got := configNames(t, bx); !slices.Equal(got, want) {
			t.Errorf("%s: configs = %v, want %v", bx.hostname, got, want)
		}
	}

	// The address book now knows alpha: a bare `sync` reaches it again.
	code, _, stderr = b.run(t, "sync")
	if code != 0 || !strings.Contains(stderr, "synced with alpha") {
		t.Fatalf("second sync: exit %d, stderr %q", code, stderr)
	}
}

func TestSyncWithoutAnyAddressSaysSo(t *testing.T) {
	b := newBox(t, "bravo")
	b.transport = transport.Loopback{}
	b.mustRun(t, "alice\n", "projects", "create", "app")
	code, _, stderr := b.run(t, "sync")
	if code == 0 || !strings.Contains(stderr, "--addr") {
		t.Fatalf("exit %d, stderr %q; want an error pointing at --addr", code, stderr)
	}
}

func TestSyncWithAStrangerFails(t *testing.T) {
	a, c := newBox(t, "alpha"), newBox(t, "charlie")
	a.transport, c.transport = transport.Loopback{}, transport.Loopback{}
	a.mustRun(t, "alice\n", "projects", "create", "app")
	c.mustRun(t, "carol\n", "projects", "create", "other")
	addr := startAgent(t, a)
	code, _, stderr := c.run(t, "sync", "--addr", addr)
	if code == 0 || !strings.Contains(stderr, "could not sync with "+addr) {
		t.Fatalf("exit %d, stderr %q; want a failed sync", code, stderr)
	}
}

func TestAgentRejectsBadPort(t *testing.T) {
	a := newBox(t, "alpha")
	a.mustRun(t, "", "init")
	if code, _, stderr := a.run(t, "agent", "--port", "70000"); code == 0 || !strings.Contains(stderr, "--port") {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
}
