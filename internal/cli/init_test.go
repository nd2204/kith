package cli_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/nd2204/kith/internal/cli"
	"github.com/nd2204/kith/internal/machine"
	"github.com/nd2204/kith/internal/release"
	"github.com/nd2204/kith/internal/transport"
)

// fakeKeyring stands in for the OS keyring. A non-nil failure makes every
// call fail, like a Linux box without Secret Service.
type fakeKeyring struct {
	items   map[string]string
	failure error
}

func newFakeKeyring() *fakeKeyring { return &fakeKeyring{items: map[string]string{}} }

func (k *fakeKeyring) Get(account string) (string, error) {
	if k.failure != nil {
		return "", k.failure
	}
	s, ok := k.items[account]
	if !ok {
		return "", machine.ErrKeyNotFound
	}
	return s, nil
}

func (k *fakeKeyring) Set(account, secret string) error {
	if k.failure != nil {
		return k.failure
	}
	k.items[account] = secret
	return nil
}

// box is one simulated computer: its data dir, state dir, keyring, hostname
// and environment variables survive across kith invocations. dir is the
// working directory kith runs in.
type box struct {
	dataDir  string
	stateDir string
	mountDir string
	dir      string
	keyring  *fakeKeyring
	hostname string
	env      map[string]string
	// transport and ctx, if set, reach other boxes and stop the Agent.
	transport transport.Transport
	ctx       context.Context
	// service stands in for launchd, systemd and Task Scheduler.
	service *fakeService
	// version is the kith that runs here; empty means "dev".
	version string
	// exe is the path of that kith binary; empty means the test binary.
	exe string
	// configDir holds settings.yaml.
	configDir string
	// keys, if set, are the release keys kith pins instead of the real ones.
	keys *release.Keys
	// formats is the highest format the kith here writes; zero is the real
	// one.
	formats uint16
}

// fakeService registers the Agent nowhere but in memory.
type fakeService struct {
	mu        sync.Mutex
	exe       string
	installed bool
	fail      error
}

func (f *fakeService) Install(exe string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	f.exe, f.installed = exe, true
	return nil
}

func (f *fakeService) Uninstall() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.installed = false
	return nil
}

func (f *fakeService) Installed() (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.installed, nil
}

func newBox(t *testing.T, hostname string) *box {
	t.Helper()
	return &box{
		dataDir: t.TempDir(), stateDir: shortTempDir(t), dir: t.TempDir(),
		mountDir: filepath.Join(t.TempDir(), "kith"),
		keyring:  newFakeKeyring(), hostname: hostname,
		// No test asks GitHub for the latest release unless it means to.
		env:     map[string]string{"KITH_NO_UPDATE_CHECK": "1"},
		service: &fakeService{}, configDir: t.TempDir(),
	}
}

// shortTempDir is a temporary directory with a short path: the Agent's
// socket lives in the state dir, and a socket path may not run past about
// 100 bytes, which t.TempDir does on macOS.
func shortTempDir(t *testing.T) string {
	t.Helper()
	d, err := os.MkdirTemp("", "k")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(d) })
	return d
}

// environ is the process environment kith's children inherit: the test's,
// plus b.env.
func (b *box) environ() []string {
	out := os.Environ()
	for k, v := range b.env {
		out = append(out, k+"="+v)
	}
	return out
}

func (b *box) run(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	return b.runIn(t, "", args...)
}

// runIn runs kith with stdin as what the user types.
func (b *box) runIn(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	return b.runWith(t, strings.NewReader(stdin), args...)
}

// runWith runs kith reading stdin from r.
func (b *box) runWith(t *testing.T, r io.Reader, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	version := b.version
	if version == "" {
		version = "dev"
	}
	code = cli.RunEnv(args, cli.BuildInfo{Version: version}, b.cliEnv(r, &out, &errb))
	return code, out.String(), errb.String()
}

// cliEnv is the computer of the box, with these standard streams.
func (b *box) cliEnv(r io.Reader, stdout, stderr io.Writer) cli.Env {
	var executable func() (string, error)
	if b.exe != "" {
		executable = func() (string, error) { return b.exe, nil }
	}
	return cli.Env{
		Stdin:       r,
		Stdout:      stdout,
		Stderr:      stderr,
		DataDir:     b.dataDir,
		StateDir:    b.stateDir,
		MountDir:    b.mountDir,
		Dir:         b.dir,
		Keyring:     b.keyring,
		Hostname:    func() (string, error) { return b.hostname, nil },
		Getenv:      func(k string) string { return b.env[k] },
		Environ:     b.environ,
		Transport:   b.transport,
		Context:     b.ctx,
		Service:     b.service,
		Executable:  executable,
		ConfigDir:   b.configDir,
		ReleaseKeys: b.keys,
		MaxFormat:   b.formats,
	}
}

var fingerprintLine = regexp.MustCompile(`(?m)^fingerprint: ([0-9a-f]{64})$`)

func TestInitCreatesMachineNamedAfterHost(t *testing.T) {
	b := newBox(t, "Alice's MacBook")
	code, stdout, stderr := b.run(t, "init")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "name:        alices-macbook\n") {
		t.Errorf("stdout = %q, want machine name alices-macbook", stdout)
	}
	if !fingerprintLine.MatchString(stdout) {
		t.Errorf("stdout = %q, want a 64-hex fingerprint line", stdout)
	}
}

func TestInitAgainOnlyPrintsFingerprint(t *testing.T) {
	b := newBox(t, "alices-macbook")
	_, first, _ := b.run(t, "init")
	want := fingerprintLine.FindString(first)
	key := b.keyring.items["machine"]

	code, stdout, stderr := b.run(t, "init")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if stdout != want+"\n" {
		t.Errorf("stdout = %q, want only %q", stdout, want)
	}
	if b.keyring.items["machine"] != key {
		t.Errorf("private key changed on second init")
	}
	if !strings.Contains(stderr, "already initialized") {
		t.Errorf("stderr = %q, want a note that the machine already exists", stderr)
	}
}

func TestInitNameFlagOverridesHostname(t *testing.T) {
	b := newBox(t, "alices-macbook")
	code, stdout, stderr := b.run(t, "init", "--name", "ci-runner-2")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "name:        ci-runner-2\n") {
		t.Errorf("stdout = %q, want machine name ci-runner-2", stdout)
	}
}

func TestInitRejectsNameOutsideSlugPattern(t *testing.T) {
	for _, name := range []string{"Alice", "-box", "my_box", "box.local"} {
		t.Run(name, func(t *testing.T) {
			b := newBox(t, "alices-macbook")
			code, stdout, stderr := b.run(t, "init", "--name", name)
			if code == 0 {
				t.Fatalf("exit code = 0, want failure; stdout = %q", stdout)
			}
			if !strings.Contains(stderr, "[a-z0-9][a-z0-9-]*") {
				t.Errorf("stderr = %q, want the name pattern", stderr)
			}
			if len(b.keyring.items) != 0 {
				t.Errorf("keyring written despite invalid name")
			}
		})
	}
}

func TestInitAgainWithDifferentNameFails(t *testing.T) {
	b := newBox(t, "alices-macbook")
	b.run(t, "init")
	code, _, stderr := b.run(t, "init", "--name", "other")
	if code == 0 {
		t.Fatalf("exit code = 0, want failure")
	}
	if !strings.Contains(stderr, "kith machines rename") {
		t.Errorf("stderr = %q, want a pointer to kith machines rename", stderr)
	}
}

func TestInitWithoutKeyringStoresKeyInPrivateFile(t *testing.T) {
	b := newBox(t, "headless")
	b.keyring.failure = errors.New("org.freedesktop.secrets was not provided")

	code, stdout, stderr := b.run(t, "init")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if !fingerprintLine.MatchString(stdout) {
		t.Errorf("stdout = %q, want a fingerprint line", stdout)
	}
	keyFile := filepath.Join(b.dataDir, "machine.key")
	if !strings.Contains(stderr, "warning:") || !strings.Contains(stderr, keyFile) {
		t.Errorf("stderr = %q, want a warning naming %s", stderr, keyFile)
	}
	info, err := os.Stat(keyFile)
	if err != nil {
		t.Fatalf("key file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Errorf("key file mode = %v, want 0600", info.Mode().Perm())
	}

	// The fallback is remembered: a second run neither regenerates the key
	// nor repeats the warning.
	before, _ := os.ReadFile(keyFile)
	code, again, stderr := b.run(t, "init")
	if code != 0 {
		t.Fatalf("second init exit code = %d, stderr = %q", code, stderr)
	}
	if after, _ := os.ReadFile(keyFile); !bytes.Equal(before, after) {
		t.Errorf("key file rewritten on second init")
	}
	if again != fingerprintLine.FindString(stdout)+"\n" {
		t.Errorf("second init stdout = %q, want the same fingerprint", again)
	}
	if strings.Contains(stderr, "warning:") {
		t.Errorf("second init stderr = %q, want no repeated warning", stderr)
	}
}
