package scripts_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/nd2204/kith/internal/release"
)

// fakeRelease serves what a GitHub release serves, under
// /latest/download/<asset> and /download/<tag>/<asset>.
type fakeRelease struct {
	t      *testing.T
	srv    *httptest.Server
	assets map[string][]byte // by name, same for every tag

	mu     sync.Mutex
	gotten []string
}

func newFakeRelease(t *testing.T) *fakeRelease {
	r := &fakeRelease{t: t, assets: map[string][]byte{}}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.gotten = append(r.gotten, req.URL.Path)
		r.mu.Unlock()
		name := path.Base(req.URL.Path)
		dir := path.Dir(req.URL.Path)
		if dir != "/latest/download" && !strings.HasPrefix(dir, "/download/v") {
			http.NotFound(w, req)
			return
		}
		body, ok := r.assets[name]
		if !ok {
			http.NotFound(w, req)
			return
		}
		w.Write(body)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

// publish adds a tar.gz for target holding a `kith` that prints version,
// and lists it in checksums.txt.
func (r *fakeRelease) publish(target release.Target, version string) {
	r.publishBinary(target, []byte(fmt.Sprintf("#!/bin/sh\necho 'kith %s'\n", version)))
}

// publishBinary is publish with the kith executable given.
func (r *fakeRelease) publishBinary(target release.Target, kith []byte) {
	var buf bytes.Buffer
	if target.OS == "windows" {
		zw := zip.NewWriter(&buf)
		f, _ := zw.Create("kith.exe")
		f.Write(kith)
		zw.Close()
	} else {
		gz := gzip.NewWriter(&buf)
		tw := tar.NewWriter(gz)
		tw.WriteHeader(&tar.Header{Name: "kith", Mode: 0o755, Size: int64(len(kith))})
		tw.Write(kith)
		tw.Close()
		gz.Close()
	}
	name := target.Archive()
	r.assets[name] = buf.Bytes()
	sum := sha256.Sum256(buf.Bytes())
	r.assets[release.ChecksumsFile] = append(r.assets[release.ChecksumsFile],
		fmt.Sprintf("%x  %s\n", sum, name)...)
	r.assets[release.SignatureFile] = []byte("untrusted comment: fake\n")
}

func (r *fakeRelease) paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.gotten...)
}

// machine is the computer install.sh runs on: a HOME, and a bin dir of
// fake system commands that shadow the real ones.
type machine struct {
	t    *testing.T
	home string
	bin  string
	log  string // every fake command appends "name args..." here
	env  []string
}

func newMachine(t *testing.T, goos, arch string) *machine {
	if runtime.GOOS == "windows" {
		t.Skip("install.sh is for macOS and Linux")
	}
	dir := t.TempDir()
	m := &machine{t: t, home: filepath.Join(dir, "home"), bin: filepath.Join(dir, "bin"), log: filepath.Join(dir, "calls")}
	os.MkdirAll(m.home, 0o755)
	os.MkdirAll(m.bin, 0o755)
	unameS := map[string]string{"darwin": "Darwin", "linux": "Linux"}[goos]
	if unameS == "" {
		unameS = goos
	}
	m.fake("uname", fmt.Sprintf(`case "$1" in -s) echo %s;; -m) echo %s;; *) exit 1;; esac`, unameS, arch))
	m.env = []string{
		"HOME=" + m.home,
		"PATH=" + m.bin + ":/usr/bin:/bin",
	}
	return m
}

// fake installs a command named name running body, after logging its
// arguments.
func (m *machine) fake(name, body string) {
	m.t.Helper()
	script := fmt.Sprintf("#!/bin/sh\necho %q \"$@\" >> %q\n%s\n", name, m.log, body)
	if err := os.WriteFile(filepath.Join(m.bin, name), []byte(script), 0o755); err != nil {
		m.t.Fatal(err)
	}
}

func (m *machine) calls() string {
	b, _ := os.ReadFile(m.log)
	return string(b)
}

// install runs install.sh against r with args, returning its combined
// output.
func (m *machine) install(r *fakeRelease, extraEnv []string, args ...string) (string, error) {
	m.t.Helper()
	cmd := exec.Command("sh", append([]string{"install.sh"}, args...)...)
	cmd.Env = append(append([]string{"KITH_RELEASES_URL=" + r.srv.URL}, m.env...), extraEnv...)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func (m *machine) defaultBinary() string { return filepath.Join(m.home, ".local", "bin", "kith") }

func runKith(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command(path).CombinedOutput()
	if err != nil {
		t.Fatalf("running installed kith: %v\n%s", err, out)
	}
	return strings.TrimSpace(string(out))
}

var linuxAMD64 = release.Target{OS: "linux", Arch: "amd64"}

func TestInstallsLatestIntoLocalBin(t *testing.T) {
	r := newFakeRelease(t)
	r.publish(linuxAMD64, "v1.2.3")
	m := newMachine(t, "linux", "x86_64")

	out, err := m.install(r, nil)
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if got := runKith(t, m.defaultBinary()); got != "kith v1.2.3" {
		t.Errorf("installed kith prints %q", got)
	}
	if !strings.Contains(strings.Join(r.paths(), " "), "/latest/download/kith_linux_amd64.tar.gz") {
		t.Errorf("fetched %v, want the latest linux amd64 archive", r.paths())
	}
	// ~/.local/bin is not on this PATH: say what to add, touch no rc file.
	wantHint := fmt.Sprintf(`export PATH="%s:$PATH"`, filepath.Dir(m.defaultBinary()))
	if !strings.Contains(out, wantHint) {
		t.Errorf("output lacks PATH hint %q:\n%s", wantHint, out)
	}
	if entries, _ := os.ReadDir(m.home); len(entries) != 1 {
		t.Errorf("HOME holds %v, want only .local", entries)
	}
}

func TestChecksumMismatchStopsBeforeInstalling(t *testing.T) {
	r := newFakeRelease(t)
	r.publish(linuxAMD64, "v1.2.3")
	r.assets[linuxAMD64.Archive()] = append(r.assets[linuxAMD64.Archive()], 0) // tampered after checksumming
	m := newMachine(t, "linux", "x86_64")
	old := m.defaultBinary()
	os.MkdirAll(filepath.Dir(old), 0o755)
	os.WriteFile(old, []byte("#!/bin/sh\necho 'kith v1.0.0'\n"), 0o755)

	out, err := m.install(r, nil)
	if err == nil {
		t.Fatalf("install succeeded with a tampered archive:\n%s", out)
	}
	if !strings.Contains(out, "SHA-256 mismatch") {
		t.Errorf("output does not name the mismatch:\n%s", out)
	}
	if got := runKith(t, old); got != "kith v1.0.0" {
		t.Errorf("existing kith replaced: prints %q", got)
	}
	if entries, _ := os.ReadDir(filepath.Dir(old)); len(entries) != 1 {
		t.Errorf("install dir holds %v, want only the old kith", entries)
	}
}

func TestArchiveMissingFromChecksumsStops(t *testing.T) {
	r := newFakeRelease(t)
	r.publish(linuxAMD64, "v1.2.3")
	r.assets[release.ChecksumsFile] = []byte("00  kith_darwin_arm64.tar.gz\n")
	m := newMachine(t, "linux", "x86_64")

	if out, err := m.install(r, nil); err == nil {
		t.Fatalf("install succeeded without a checksum:\n%s", out)
	}
	if _, err := os.Stat(m.defaultBinary()); err == nil {
		t.Error("kith installed without a checksum")
	}
}

func TestInstallDirFromEnvironment(t *testing.T) {
	r := newFakeRelease(t)
	r.publish(linuxAMD64, "v1.2.3")
	m := newMachine(t, "linux", "x86_64")
	dir := filepath.Join(t.TempDir(), "tools")
	m.env = append(m.env, "PATH="+dir+":"+m.bin+":/usr/bin:/bin")

	out, err := m.install(r, []string{"KITH_INSTALL_DIR=" + dir})
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if got := runKith(t, filepath.Join(dir, "kith")); got != "kith v1.2.3" {
		t.Errorf("installed kith prints %q", got)
	}
	if strings.Contains(out, "export PATH") {
		t.Errorf("PATH hint printed though %s is on PATH:\n%s", dir, out)
	}
}

func TestVersionPinsTheRelease(t *testing.T) {
	for _, arg := range [][]string{{"--version", "v0.4.0"}, {"--version=0.4.0"}} {
		r := newFakeRelease(t)
		r.publish(linuxAMD64, "v0.4.0")
		m := newMachine(t, "linux", "x86_64")

		out, err := m.install(r, nil, arg...)
		if err != nil {
			t.Fatalf("install %v: %v\n%s", arg, err, out)
		}
		for _, p := range r.paths() {
			if !strings.HasPrefix(p, "/download/v0.4.0/") {
				t.Errorf("install %v fetched %s, want only /download/v0.4.0/", arg, p)
			}
		}
	}
}

func TestPicksArchiveForThisComputer(t *testing.T) {
	cases := []struct {
		os, unameM, rosetta string
		want                release.Target
	}{
		{"linux", "aarch64", "", release.Target{OS: "linux", Arch: "arm64"}},
		{"darwin", "arm64", "", release.Target{OS: "darwin", Arch: "arm64"}},
		{"darwin", "x86_64", "0", release.Target{OS: "darwin", Arch: "amd64"}},
		// An x86_64 shell under Rosetta on Apple silicon gets the native build.
		{"darwin", "x86_64", "1", release.Target{OS: "darwin", Arch: "arm64"}},
	}
	for _, c := range cases {
		r := newFakeRelease(t)
		for _, target := range release.Targets {
			r.publish(target, "v1.2.3")
		}
		m := newMachine(t, c.os, c.unameM)
		m.fake("sysctl", fmt.Sprintf(`[ "$*" = "-n sysctl.proc_translated" ] && echo %s`, c.rosetta))

		out, err := m.install(r, nil)
		if err != nil {
			t.Fatalf("%v: install: %v\n%s", c, err, out)
		}
		want := "/latest/download/" + c.want.Archive()
		if !strings.Contains(strings.Join(r.paths(), " "), want) {
			t.Errorf("%s %s rosetta=%q fetched %v, want %s", c.os, c.unameM, c.rosetta, r.paths(), want)
		}
	}
}

func TestRefusesUnsupportedComputer(t *testing.T) {
	r := newFakeRelease(t)
	for _, c := range []struct{ os, arch string }{{"FreeBSD", "amd64"}, {"linux", "i686"}} {
		m := newMachine(t, c.os, c.arch)
		if out, err := m.install(r, nil); err == nil {
			t.Errorf("%s %s: install succeeded:\n%s", c.os, c.arch, out)
		}
	}
}

// fakeMinisign accepts the signature only when checked with key.
func (m *machine) fakeMinisign(key string) {
	m.fake("minisign", fmt.Sprintf(`for a in "$@"; do [ "$a" = %q ] && exit 0; done; exit 1`, key))
}

func TestSignatureCheckedWhenMinisignInstalled(t *testing.T) {
	// A release signed by the backup key, after the active key was lost.
	r := newFakeRelease(t)
	r.publish(linuxAMD64, "v1.2.3")
	m := newMachine(t, "linux", "x86_64")
	m.fakeMinisign(release.Pinned.Backup)

	out, err := m.install(r, nil)
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if !strings.Contains(strings.Join(r.paths(), " "), "/latest/download/"+release.SignatureFile) {
		t.Errorf("signature never fetched: %v", r.paths())
	}
	if !strings.Contains(m.calls(), "-m") || !strings.Contains(m.calls(), release.ChecksumsFile) {
		t.Errorf("minisign not run on %s: %s", release.ChecksumsFile, m.calls())
	}
}

func TestBadSignatureStops(t *testing.T) {
	r := newFakeRelease(t)
	r.publish(linuxAMD64, "v1.2.3")
	m := newMachine(t, "linux", "x86_64")
	m.fakeMinisign("RWSsomeOtherKeyThatIsNotPinned")

	out, err := m.install(r, nil)
	if err == nil {
		t.Fatalf("install succeeded with a signature no pinned key made:\n%s", out)
	}
	if _, err := os.Stat(m.defaultBinary()); err == nil {
		t.Error("kith installed despite the bad signature")
	}
	for _, key := range []string{release.Pinned.Active, release.Pinned.Backup} {
		if !strings.Contains(m.calls(), key) {
			t.Errorf("minisign never tried pinned key %s: %s", key, m.calls())
		}
	}
}

func TestWithoutMinisignExplainsManualCheck(t *testing.T) {
	r := newFakeRelease(t)
	r.publish(linuxAMD64, "v1.2.3")
	m := newMachine(t, "linux", "x86_64")
	if _, err := exec.LookPath("minisign"); err == nil {
		t.Skip("minisign is installed on this computer")
	}

	out, err := m.install(r, nil)
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if !strings.Contains(out, "minisign -Vm checksums.txt -P "+release.Pinned.Active) {
		t.Errorf("output lacks the manual check:\n%s", out)
	}
}

func TestScriptsPinTheBinarysKeys(t *testing.T) {
	want := map[string][]string{
		"install.sh": {
			fmt.Sprintf("KEY_ACTIVE=%q\n", release.Pinned.Active),
			fmt.Sprintf("KEY_BACKUP=%q\n", release.Pinned.Backup),
		},
		"install.ps1": {
			fmt.Sprintf("$KithKeyActive = '%s'\n", release.Pinned.Active),
			fmt.Sprintf("$KithKeyBackup = '%s'\n", release.Pinned.Backup),
		},
	}
	for file, lines := range want {
		src, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		text := strings.ReplaceAll(string(src), "\r\n", "\n") // a Windows checkout
		for _, line := range lines {
			if !strings.Contains(text, line) {
				t.Errorf("%s lacks %q; keep it in step with release.Pinned", file, line)
			}
		}
	}
}

// The service names `kith agent install` registers (ticket #50).
const (
	launchdLabel = "com.github.nd2204.kith.agent"
	systemdUnit  = "kith-agent.service"
)

func TestRestartsInstalledAgent(t *testing.T) {
	uid := fmt.Sprint(os.Getuid())
	cases := []struct {
		name, os, arch string
		fakes          map[string]string
		want, notWant  string
	}{
		{
			name: "systemd unit installed", os: "linux", arch: "x86_64",
			fakes: map[string]string{"systemctl": `exit 0`},
			want:  "systemctl --user try-restart " + systemdUnit,
		},
		{
			name: "no systemd unit", os: "linux", arch: "x86_64",
			fakes:   map[string]string{"systemctl": `[ "$2" = cat ] && exit 1; exit 0`},
			notWant: "try-restart",
		},
		{
			name: "LaunchAgent loaded", os: "darwin", arch: "arm64",
			fakes: map[string]string{"launchctl": `exit 0`},
			want:  "launchctl kickstart -k gui/" + uid + "/" + launchdLabel,
		},
		{
			name: "no LaunchAgent", os: "darwin", arch: "arm64",
			fakes:   map[string]string{"launchctl": `[ "$1" = print ] && exit 113; exit 0`},
			notWant: "kickstart",
		},
	}
	for _, c := range cases {
		r := newFakeRelease(t)
		for _, target := range release.Targets {
			r.publish(target, "v1.2.3")
		}
		m := newMachine(t, c.os, c.arch)
		for name, body := range c.fakes {
			m.fake(name, body)
		}

		out, err := m.install(r, nil)
		if err != nil {
			t.Fatalf("%s: install: %v\n%s", c.name, err, out)
		}
		if c.want != "" && !strings.Contains(m.calls(), c.want+"\n") {
			t.Errorf("%s: calls lack %q:\n%s", c.name, c.want, m.calls())
		}
		if c.notWant != "" && strings.Contains(m.calls(), c.notWant) {
			t.Errorf("%s: calls hold %q:\n%s", c.name, c.notWant, m.calls())
		}
	}
}

func TestAgentRestartFailureDoesNotFailInstall(t *testing.T) {
	r := newFakeRelease(t)
	r.publish(linuxAMD64, "v1.2.3")
	m := newMachine(t, "linux", "x86_64")
	m.fake("systemctl", `[ "$2" = cat ] && exit 0; exit 1`)

	out, err := m.install(r, nil)
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if !strings.Contains(out, "restart") {
		t.Errorf("output does not say the Agent was not restarted:\n%s", out)
	}
}
