package cli_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/transport"
)

// deadPID is the pid of a process that has exited.
func deadPID(t *testing.T) int {
	t.Helper()
	name, args := "true", []string{}
	if runtime.GOOS == "windows" {
		name, args = "cmd", []string{"/c", "exit"}
	}
	cmd := exec.Command(name, args...)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	return cmd.ProcessState.Pid()
}

func TestAgentSweepsTheMountsOfDeadRunsWhenItStarts(t *testing.T) {
	a := newBox(t, "alpha")
	a.transport = transport.Loopback{}
	a.mustRun(t, "alice\n", "projects", "create", "app")
	if err := os.MkdirAll(a.mountDir, 0o700); err != nil {
		t.Fatal(err)
	}
	left := filepath.Join(a.mountDir, "kith-"+strconv.Itoa(deadPID(t))+"-0123456789abcdef.json")
	if err := os.WriteFile(left, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	startAgent(t, a)
	if _, err := os.Stat(left); !os.IsNotExist(err) {
		t.Errorf("the dead run's mount is still there (%v); the Agent should sweep it when it starts", err)
	}
}

// knowsAnAddress waits until b's address book has an Agent's address,
// as Agents learn from each other's hello.
func knowsAnAddress(t *testing.T, b *box) {
	t.Helper()
	path := filepath.Join(b.stateDir, "addresses.json")
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		var book map[string]struct{ Addr string }
		if data, err := os.ReadFile(path); err == nil && json.Unmarshal(data, &book) == nil {
			for _, e := range book {
				if e.Addr != "" {
					return
				}
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s never learned where another Agent is", b.hostname)
}

func TestAWriteReachesAnOnlinePeerWithoutRunningAnythingThere(t *testing.T) {
	a, b, addrA := pair(t)
	a.mustRun(t, "", "grants", "add", "bravo", "dev")
	b.sync(t, addrA)
	startAgent(t, b)
	knowsAnAddress(t, a)

	code, _, stderr := a.run(t, "secrets", "set", "-c", "dev", "FRESH", "from-alpha")
	if code != 0 {
		t.Fatalf("secrets set: exit %d: %s", code, stderr)
	}
	if strings.Contains(stderr, "not synced") {
		t.Errorf("stderr = %q; the Agent is running, so the write is on its way", stderr)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		code, stdout, _ := b.run(t, "secrets", "get", "-c", "dev", "FRESH")
		if code == 0 && stdout == "from-alpha" {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("bravo still lacks FRESH 5s after alpha wrote it: exit %d, %q", code, stdout)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestAWriteWithoutAnAgentSaysNotSynced(t *testing.T) {
	a := newBox(t, "alpha")
	a.mustRun(t, "alice\n", "projects", "create", "app", "--environments", "dev")
	code, _, stderr := a.run(t, "secrets", "set", "-c", "dev", "K", "v")
	if code != 0 {
		t.Fatalf("secrets set: exit %d: %s", code, stderr)
	}
	if !strings.Contains(stderr, "not synced") {
		t.Errorf("stderr = %q, want it to say the write is not synced", stderr)
	}
}

func TestSyncFlagPullsBeforeReading(t *testing.T) {
	a, b, addrA := pair(t)
	a.mustRun(t, "", "grants", "add", "bravo", "dev")
	b.sync(t, addrA)
	// alpha writes after bravo's sync; bravo has no Agent to hear of it.
	a.mustRun(t, "", "secrets", "set", "-c", "dev", "LATE", "news")
	if code, _, _ := b.run(t, "secrets", "get", "-c", "dev", "LATE"); code == 0 {
		t.Fatal("bravo read LATE before pulling; the test proves nothing")
	}
	code, stdout, stderr := b.run(t, "secrets", "get", "--sync", "-c", "dev", "LATE")
	if code != 0 || stdout != "news" {
		t.Fatalf("secrets get --sync: exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestRunSyncWithThePeerOfflineFallsBackToTheLocalCopy(t *testing.T) {
	a, b, addrA := pair(t)
	a.mustRun(t, "", "grants", "add", "bravo", "dev")
	b.sync(t, addrA)
	// Point bravo's address book for alpha at a computer that never answers.
	book := filepath.Join(b.stateDir, "addresses.json")
	data, err := os.ReadFile(book)
	if err != nil {
		t.Fatal(err)
	}
	hung := blackholeAddr(t)
	if err := os.WriteFile(book, []byte(strings.ReplaceAll(string(data), addrA, hung)), 0o600); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	code, stdout, stderr := b.run(t, append([]string{"run", "--sync", "-c", "dev", "--"}, helperArgs("env")...)...)
	took := time.Since(start)
	if code != 0 || !strings.Contains(stdout, "A=1\n") {
		t.Fatalf("run --sync: exit %d, stdout %q, stderr %q; want it to run on the local copy", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "warning") || !strings.Contains(stderr, "local copy") {
		t.Errorf("stderr = %q, want a warning that the local copy was used", stderr)
	}
	if took > 10*time.Second {
		t.Errorf("run --sync took %v; the pull should give up after a short timeout", took)
	}
}

// blackholeAddr is an address that takes connections and never answers.
func blackholeAddr(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		var held []net.Conn
		for {
			c, err := ln.Accept()
			if err != nil {
				for _, c := range held {
					c.Close()
				}
				return
			}
			held = append(held, c)
		}
	}()
	t.Cleanup(func() { ln.Close() })
	return ln.Addr().String()
}

// tapAgent puts a recorder between b's commands and its running Agent:
// it moves the Agent's socket aside and listens in its place, copying
// every byte both ways. The returned function says what went through.
func tapAgent(t *testing.T, b *box) func() []byte {
	t.Helper()
	sock := filepath.Join(b.stateDir, "agent.sock")
	real := filepath.Join(b.stateDir, "agent.real.sock")
	if err := os.Rename(sock, real); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var mu sync.Mutex
	var seen bytes.Buffer
	record := func(p []byte) {
		mu.Lock()
		defer mu.Unlock()
		seen.Write(p)
	}
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				up, err := net.Dial("unix", real)
				if err != nil {
					return
				}
				defer up.Close()
				done := make(chan struct{})
				go func() { io.Copy(io.MultiWriter(c, writerFunc(record)), up); close(done) }()
				io.Copy(io.MultiWriter(up, writerFunc(record)), c)
				up.(*net.UnixConn).CloseWrite()
				<-done
			}()
		}
	}()
	return func() []byte {
		mu.Lock()
		defer mu.Unlock()
		return bytes.Clone(seen.Bytes())
	}
}

type writerFunc func([]byte)

func (f writerFunc) Write(p []byte) (int, error) { f(p); return len(p), nil }

func TestNoSecretCrossesTheAgentSocket(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the tap renames a bound Unix socket, which Windows does not allow")
	}
	const secret = "s3cr3t-value-that-must-stay-put"
	a, b, addrA := pair(t)
	a.mustRun(t, "", "grants", "add", "bravo", "dev")
	b.sync(t, addrA)
	tapped := tapAgent(t, a)

	a.mustRun(t, "", "secrets", "set", "-c", "dev", "TOKEN", secret)
	a.mustRun(t, secret, "secrets", "set", "-c", "dev", "PIPED")
	a.mustRun(t, "", "secrets", "get", "--sync", "-c", "dev", "TOKEN")
	a.mustRun(t, "", "secrets", "download", "--sync", "-c", "dev")
	a.mustRun(t, "", "secrets", "--reveal", "-c", "dev")
	a.mustRun(t, "", append([]string{"run", "--sync", "-c", "dev", "--"}, helperArgs("args")...)...)
	a.mustRun(t, "", "machines", "list")

	got := tapped()
	if !bytes.Contains(got, []byte("POST /nudge")) {
		t.Fatalf("the tap saw no nudge, so it proves nothing:\n%s", got)
	}
	if bytes.Contains(got, []byte(secret)) {
		t.Errorf("the secret crossed the Agent's socket:\n%s", got)
	}
}

func TestAgentInstallAndUninstall(t *testing.T) {
	a := newBox(t, "alpha")
	a.mustRun(t, "n\n", "init")
	if ok, _ := a.service.Installed(); ok {
		t.Fatal("init installed the Agent although the user said no")
	}
	code, stdout, stderr := a.run(t, "agent", "install")
	if code != 0 {
		t.Fatalf("agent install: exit %d: %s", code, stderr)
	}
	if stdout != "" {
		t.Errorf("agent install wrote to stdout: %q", stdout)
	}
	if ok, _ := a.service.Installed(); !ok || !filepath.IsAbs(a.service.exe) {
		t.Errorf("after agent install: installed %v, exe %q; want this kith's absolute path", ok, a.service.exe)
	}
	if code, _, stderr := a.run(t, "agent", "uninstall"); code != 0 {
		t.Fatalf("agent uninstall: exit %d: %s", code, stderr)
	}
	if ok, _ := a.service.Installed(); ok {
		t.Error("the Agent is still installed after agent uninstall")
	}
}

func TestAgentInstallFailureIsAnError(t *testing.T) {
	a := newBox(t, "alpha")
	a.service.fail = errors.New("launchctl: no GUI session")
	if code, _, stderr := a.run(t, "agent", "install"); code == 0 || !strings.Contains(stderr, "no GUI session") {
		t.Errorf("agent install: exit %d, stderr %q; want the OS's refusal", code, stderr)
	}
}

func TestInitOffersTheAgentAndInstallsItByDefault(t *testing.T) {
	a := newBox(t, "alpha")
	code, _, stderr := a.runIn(t, "\n", "init")
	if code != 0 {
		t.Fatalf("init: exit %d: %s", code, stderr)
	}
	if !strings.Contains(stderr, "Install the Agent") {
		t.Errorf("init stderr = %q, want it to offer the Agent", stderr)
	}
	if ok, _ := a.service.Installed(); !ok {
		t.Error("init did not install the Agent on an empty answer")
	}
	// Run again, init only prints the fingerprint: no question.
	_, _, stderr = a.runIn(t, "", "init")
	if strings.Contains(stderr, "Install the Agent") {
		t.Errorf("init asked again: %q", stderr)
	}
}

func TestInitDeclinedOrFailedPointsAtAgentInstall(t *testing.T) {
	a := newBox(t, "alpha")
	_, _, stderr := a.runIn(t, "n\n", "init")
	if !strings.Contains(stderr, "kith agent install") {
		t.Errorf("init stderr = %q, want a pointer at `kith agent install`", stderr)
	}
	b := newBox(t, "bravo")
	b.service.fail = errors.New("systemctl: no user bus")
	code, _, stderr := b.runIn(t, "y\n", "init")
	if code != 0 {
		t.Fatalf("init failed with the Agent: exit %d: %s; the Machine is made, the Agent is extra", code, stderr)
	}
	if !strings.Contains(stderr, "no user bus") || !strings.Contains(stderr, "kith agent install") {
		t.Errorf("init stderr = %q, want the failure and a pointer at `kith agent install`", stderr)
	}
}

func TestProjectsCreateOffersTheAgentWhenItMakesTheMachine(t *testing.T) {
	a := newBox(t, "alpha")
	a.mustRun(t, "alice\n", "projects", "create", "app")
	if ok, _ := a.service.Installed(); !ok {
		t.Error("projects create made the Machine without installing the Agent by default")
	}
}
