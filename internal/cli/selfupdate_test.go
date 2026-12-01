package cli_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"aead.dev/minisign"

	"github.com/nd2204/kith/internal/release"
	"github.com/nd2204/kith/internal/transport"
)

// releases is a fake of github.com/nd2204/kith/releases: the archive of
// this OS/arch, checksums.txt and its signature for every tag published,
// under download/<tag>/ and, for the latest, latest/download/.
type releases struct {
	srv    *httptest.Server
	keys   release.Keys
	signer minisign.PrivateKey
	hits   atomic.Int64

	mu     sync.Mutex
	files  map[string][]byte // path under the server root → content
	latest string
}

func newReleases(t *testing.T) *releases {
	t.Helper()
	active, priv, err := minisign.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	backup, _, err := minisign.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r := &releases{
		keys:   release.Keys{Active: active.String(), Backup: backup.String()},
		signer: priv,
		files:  map[string][]byte{},
	}
	r.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.hits.Add(1)
		r.mu.Lock()
		path := strings.TrimPrefix(req.URL.Path, "/")
		if rest, ok := strings.CutPrefix(path, "latest/download/"); ok && r.latest != "" {
			path = "download/" + r.latest + "/" + rest
		}
		body, ok := r.files[path]
		r.mu.Unlock()
		if !ok {
			http.NotFound(w, req)
			return
		}
		w.Write(body)
	}))
	t.Cleanup(r.srv.Close)
	return r
}

// publish adds a release tag whose kith binary is bin, signed by the
// active key with the trusted comment `kith <tag>`.
func (r *releases) publish(t *testing.T, tag string, bin []byte) {
	t.Helper()
	r.publishSigned(t, tag, bin, func(sums []byte) []byte {
		return minisign.SignWithComments(r.signer, sums, "kith "+tag, "")
	})
}

// publishSigned adds a release tag with the signature sign makes; nil sign
// publishes no signature at all.
func (r *releases) publishSigned(t *testing.T, tag string, bin []byte, sign func(sums []byte) []byte) {
	t.Helper()
	target := release.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}
	archive := archiveOf(t, target, bin)
	sum := sha256.Sum256(archive)
	sums := []byte(hex.EncodeToString(sum[:]) + "  " + target.Archive() + "\n")
	r.mu.Lock()
	defer r.mu.Unlock()
	dir := "download/" + tag + "/"
	r.files[dir+target.Archive()] = archive
	r.files[dir+release.ChecksumsFile] = sums
	if sign != nil {
		r.files[dir+release.SignatureFile] = sign(sums)
	}
	if !strings.Contains(tag, "-") {
		r.latest = tag
	}
}

// replace swaps one file of a published release.
func (r *releases) replace(tag, name string, content []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.files["download/"+tag+"/"+name] = content
}

// archiveOf packs bin as goreleaser does for target: kith in a .tar.gz,
// kith.exe in a .zip, next to the README.
func archiveOf(t *testing.T, target release.Target, bin []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	readme := []byte("# kith\n")
	if target.OS == "windows" {
		zw := zip.NewWriter(&buf)
		for name, body := range map[string][]byte{"README.md": readme, "kith.exe": bin} {
			f, err := zw.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			f.Write(body)
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return buf.Bytes()
	}
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, f := range []struct {
		name string
		body []byte
	}{{"README.md", readme}, {"kith", bin}} {
		if err := tw.WriteHeader(&tar.Header{Name: f.name, Mode: 0o755, Size: int64(len(f.body))}); err != nil {
			t.Fatal(err)
		}
		tw.Write(f.body)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// installed is a box whose kith, version is the one install.sh put in
// KITH_INSTALL_DIR, fetching releases from r.
func installed(t *testing.T, r *releases, version string) *box {
	t.Helper()
	b := newBox(t, "alpha")
	dir := t.TempDir()
	b.exe = filepath.Join(dir, exeName())
	if err := os.WriteFile(b.exe, binary(version), 0o755); err != nil {
		t.Fatal(err)
	}
	b.version = version
	b.keys = &r.keys
	b.env["KITH_INSTALL_DIR"] = dir
	b.env["KITH_RELEASES_URL"] = r.srv.URL
	return b
}

func exeName() string {
	if runtime.GOOS == "windows" {
		return "kith.exe"
	}
	return "kith"
}

// binary stands in for the kith binary of version.
func binary(version string) []byte { return []byte(fmt.Sprintf("kith %s binary\n", version)) }

func (b *box) exeHolds(t *testing.T, version string) {
	t.Helper()
	got, err := os.ReadFile(b.exe)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, binary(version)) {
		t.Errorf("%s holds %q, want the %s binary", b.exe, got, version)
	}
}

func TestSelfUpdateToAVersionReplacesTheBinaryAndRestartsTheAgent(t *testing.T) {
	r := newReleases(t)
	r.publish(t, "v0.1.0-rc.1", binary("v0.1.0-rc.1"))
	r.publish(t, "v0.1.0-rc.2", binary("v0.1.0-rc.2"))
	b := installed(t, r, "v0.1.0-rc.1")
	b.service.installed = true

	code, stdout, stderr := b.run(t, "self-update", "--version", "v0.1.0-rc.2")
	if code != 0 {
		t.Fatalf("self-update: exit %d: %s", code, stderr)
	}
	if stdout != "" {
		t.Errorf("self-update wrote to stdout: %q", stdout)
	}
	b.exeHolds(t, "v0.1.0-rc.2")
	if want, _ := filepath.EvalSymlinks(b.exe); b.service.exe != want {
		t.Errorf("the Agent was restarted from %q, want %q", b.service.exe, want)
	}
	if !strings.Contains(stderr, "v0.1.0-rc.2") {
		t.Errorf("stderr = %q, want it to name the new version", stderr)
	}
}

func TestSelfUpdateRefusesWhatIsNotSignedByAPinnedKeyAndKeepsTheBinary(t *testing.T) {
	_, strangerKey, err := minisign.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cases := map[string]func(t *testing.T, r *releases){
		"signed by an unpinned key": func(t *testing.T, r *releases) {
			r.publishSigned(t, "v0.2.0", binary("v0.2.0"), func(sums []byte) []byte {
				return minisign.SignWithComments(strangerKey, sums, "kith v0.2.0", "")
			})
		},
		"no signature": func(t *testing.T, r *releases) {
			r.publishSigned(t, "v0.2.0", binary("v0.2.0"), nil)
		},
		"archive swapped after signing": func(t *testing.T, r *releases) {
			r.publish(t, "v0.2.0", binary("v0.2.0"))
			target := release.Target{OS: runtime.GOOS, Arch: runtime.GOARCH}
			r.replace("v0.2.0", target.Archive(), archiveOf(t, target, []byte("evil")))
		},
		"an older signed release served as the one asked for": func(t *testing.T, r *releases) {
			r.publish(t, "v0.0.9", binary("v0.0.9"))
			r.mu.Lock()
			for _, f := range []string{"kith_" + runtime.GOOS + "_" + runtime.GOARCH, release.ChecksumsFile, release.SignatureFile} {
				for name, body := range r.files {
					if strings.HasPrefix(name, "download/v0.0.9/"+f) {
						r.files[strings.Replace(name, "v0.0.9", "v0.2.0", 1)] = body
					}
				}
			}
			r.mu.Unlock()
		},
	}
	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			r := newReleases(t)
			setup(t, r)
			b := installed(t, r, "v0.1.0")
			b.service.installed = true

			code, _, stderr := b.run(t, "self-update", "--version", "v0.2.0")
			if code == 0 {
				t.Fatalf("self-update succeeded; stderr %q", stderr)
			}
			b.exeHolds(t, "v0.1.0")
			if b.service.exe != "" {
				t.Errorf("the Agent was restarted from %q although nothing was installed", b.service.exe)
			}
		})
	}
}

func TestSelfUpdateRefusesABinaryInstallShDidNotInstall(t *testing.T) {
	r := newReleases(t)
	r.publish(t, "v0.2.0", binary("v0.2.0"))
	b := installed(t, r, "v0.1.0")
	gobin := t.TempDir()
	b.exe = filepath.Join(gobin, exeName())
	if err := os.WriteFile(b.exe, binary("v0.1.0"), 0o755); err != nil {
		t.Fatal(err)
	}

	code, _, stderr := b.run(t, "self-update")
	if code == 0 {
		t.Fatal("self-update replaced a binary install.sh did not install")
	}
	if !strings.Contains(stderr, "go install github.com/nd2204/kith/cmd/kith@latest") {
		t.Errorf("stderr = %q, want how to upgrade a go install", stderr)
	}
	b.exeHolds(t, "v0.1.0")
	if n := r.hits.Load(); n != 0 {
		t.Errorf("self-update fetched %d files before refusing", n)
	}
}

func TestSelfUpdateTakesTheLatestRelease(t *testing.T) {
	r := newReleases(t)
	r.publish(t, "v0.2.0", binary("v0.2.0"))
	r.publish(t, "v0.3.0-rc.1", binary("v0.3.0-rc.1")) // latest skips candidates
	b := installed(t, r, "v0.1.0")

	if code, _, stderr := b.run(t, "self-update"); code != 0 {
		t.Fatalf("self-update: exit %d: %s", code, stderr)
	}
	b.exeHolds(t, "v0.2.0")

	b.version = "v0.2.0"
	code, _, stderr := b.run(t, "self-update")
	if code != 0 || !strings.Contains(stderr, "already installed") {
		t.Errorf("self-update on the latest: exit %d, stderr %q; want nothing to do", code, stderr)
	}
}

// checking is a box whose Agent checks r for new releases.
func checking(t *testing.T, r *releases, version string) *box {
	t.Helper()
	b := installed(t, r, version)
	delete(b.env, "KITH_NO_UPDATE_CHECK")
	b.transport = transport.Loopback{}
	b.mustRun(t, "n\n", "init")
	return b
}

// waitForHits waits until r has served n requests.
func waitForHits(t *testing.T, r *releases, n int64) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for r.hits.Load() < n {
		if time.Now().After(deadline) {
			t.Fatalf("the Agent asked for %d files, want %d", r.hits.Load(), n)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func TestTheAgentAsksForTheLatestReleaseAtMostOnceADay(t *testing.T) {
	r := newReleases(t)
	r.publish(t, "v0.2.0", binary("v0.2.0"))
	b := checking(t, r, "v0.1.0")
	if _, _, stderr := b.run(t, "version"); strings.Contains(stderr, "available") {
		t.Fatalf("version told of a release before anything asked: %q", stderr)
	}

	stop := startAgentStoppable(t, b)
	// checksums.txt and its signature: nothing more.
	waitForHits(t, r, 2)
	stop()
	_, stdout, stderr := b.run(t, "version")
	if !strings.Contains(stderr, "v0.2.0") || !strings.Contains(stderr, "kith self-update") {
		t.Errorf("version stderr = %q, want it to tell of v0.2.0 and self-update", stderr)
	}
	if strings.Contains(stdout, "v0.2.0") {
		t.Errorf("version put the notice on stdout: %q", stdout)
	}

	startAgentStoppable(t, b)
	time.Sleep(300 * time.Millisecond)
	if n := r.hits.Load(); n != 2 {
		t.Errorf("a second Agent the same day asked again: %d requests in all", n)
	}
}

func TestTheUpdateCheckCanBeTurnedOff(t *testing.T) {
	cases := map[string]func(b *box){
		"KITH_NO_UPDATE_CHECK=1": func(b *box) { b.env["KITH_NO_UPDATE_CHECK"] = "1" },
		"settings.yaml": func(b *box) {
			os.WriteFile(filepath.Join(b.configDir, "settings.yaml"), []byte("update_check: false\n"), 0o644)
		},
	}
	for name, off := range cases {
		t.Run(name, func(t *testing.T) {
			r := newReleases(t)
			r.publish(t, "v0.2.0", binary("v0.2.0"))
			b := checking(t, r, "v0.1.0")
			off(b)
			startAgentStoppable(t, b)
			time.Sleep(300 * time.Millisecond)
			if n := r.hits.Load(); n != 0 {
				t.Errorf("the Agent asked for %d files with the check off", n)
			}
		})
	}
}

// startAgentStoppable starts b's Agent like startAgent, and returns what
// stops it and waits until it has.
func startAgentStoppable(t *testing.T, b *box) (stop func()) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	agent := *b
	agent.ctx = ctx
	port := freePort(t)
	done := make(chan struct{})
	go func() {
		defer close(done)
		if code, _, stderr := agent.run(t, "agent", "--port", strconv.Itoa(port)); code != 0 {
			t.Errorf("agent exit code %d: %s", code, stderr)
		}
	}()
	var once sync.Once
	stop = func() { once.Do(func() { cancel(); <-done }) }
	t.Cleanup(stop)
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	for range 200 {
		if c, err := net.Dial("tcp", addr); err == nil {
			c.Close()
			return stop
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("agent never listened")
	return stop
}
