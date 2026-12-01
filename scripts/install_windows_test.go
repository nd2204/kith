//go:build windows

package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/nd2204/kith/internal/release"
)

var windowsAMD64 = release.Target{OS: "windows", Arch: "amd64"}

var kithExe struct {
	once sync.Once
	body []byte
	err  error
}

// realKith is a kith.exe built from this repository, printing version
// v1.2.3: install.ps1 runs it, and how it exits matters to callers.
func realKith(t *testing.T) []byte {
	t.Helper()
	kithExe.once.Do(func() {
		dir, err := os.MkdirTemp("", "kith-exe")
		if err != nil {
			kithExe.err = err
			return
		}
		defer os.RemoveAll(dir)
		exe := filepath.Join(dir, "kith.exe")
		out, err := exec.Command("go", "build", "-o", exe, "-ldflags", "-X main.version=v1.2.3", "../cmd/kith").CombinedOutput()
		if err != nil {
			kithExe.err = &buildError{err, out}
			return
		}
		kithExe.body, kithExe.err = os.ReadFile(exe)
	})
	if kithExe.err != nil {
		t.Fatal(kithExe.err)
	}
	return kithExe.body
}

type buildError struct {
	err error
	out []byte
}

func (e *buildError) Error() string { return e.err.Error() + "\n" + string(e.out) }

// powershell runs script the way users do, with install.ps1 served by r.
// install.ps1 adds its directory to the user PATH in the registry, so this
// runs only on throwaway CI machines.
func powershell(t *testing.T, r *fakeRelease, dir, script string) (string, error) {
	t.Helper()
	if os.Getenv("GITHUB_ACTIONS") != "true" {
		t.Skip("install.ps1 edits the user PATH; runs on GitHub Actions only")
	}
	src, err := os.ReadFile("install.ps1")
	if err != nil {
		t.Fatal(err)
	}
	r.assets["install.ps1"] = src
	// Fail on a leftover native exit code, as a GitHub Actions powershell
	// step and most CI wrappers do.
	script += "; if (Test-Path variable:\\LASTEXITCODE) { exit $LASTEXITCODE }"
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.Env = append(os.Environ(), "KITH_RELEASES_URL="+r.srv.URL, "KITH_INSTALL_DIR="+dir)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestInstallPs1InstallsLatest(t *testing.T) {
	r := newFakeRelease(t)
	r.publishBinary(windowsAMD64, realKith(t))
	dir := filepath.Join(t.TempDir(), "kith")

	out, err := powershell(t, r, dir, "irm $env:KITH_RELEASES_URL/latest/download/install.ps1 | iex")
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Installed kith v1.2.3 to") {
		t.Errorf("output does not name the installed version:\n%s", out)
	}
	if got, err := exec.Command(filepath.Join(dir, "kith.exe"), "version").Output(); err != nil || !strings.HasPrefix(string(got), "kith v1.2.3") {
		t.Fatalf("installed kith.exe version: %q, %v", got, err)
	}
	userPath, _ := exec.Command("powershell", "-NoProfile", "-Command",
		"[Environment]::GetEnvironmentVariable('Path', 'User')").Output()
	if !strings.Contains(string(userPath), dir) {
		t.Errorf("user PATH %q lacks %s", userPath, dir)
	}
}

func TestInstallPs1ChecksumMismatchStops(t *testing.T) {
	r := newFakeRelease(t)
	r.publish(windowsAMD64, "v1.2.3")
	r.assets[windowsAMD64.Archive()] = append(r.assets[windowsAMD64.Archive()], 0)
	dir := filepath.Join(t.TempDir(), "kith")
	os.MkdirAll(dir, 0o755)
	os.WriteFile(filepath.Join(dir, "kith.exe"), []byte("old"), 0o755)

	out, err := powershell(t, r, dir, "irm $env:KITH_RELEASES_URL/latest/download/install.ps1 | iex")
	if err == nil {
		t.Fatalf("install succeeded with a tampered archive:\n%s", out)
	}
	if !strings.Contains(out, "SHA-256 mismatch") {
		t.Errorf("output does not name the mismatch:\n%s", out)
	}
	if got, _ := os.ReadFile(filepath.Join(dir, "kith.exe")); string(got) != "old" {
		t.Errorf("existing kith.exe replaced with %q", got)
	}
}

func TestInstallPs1VersionPinsTheRelease(t *testing.T) {
	r := newFakeRelease(t)
	r.publish(windowsAMD64, "v0.4.0")
	dir := filepath.Join(t.TempDir(), "kith")

	out, err := powershell(t, r, dir,
		"& ([scriptblock]::Create((irm $env:KITH_RELEASES_URL/latest/download/install.ps1))) -Version 0.4.0")
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	for _, p := range r.paths() {
		if p != "/latest/download/install.ps1" && !strings.HasPrefix(p, "/download/v0.4.0/") {
			t.Errorf("fetched %s, want only /download/v0.4.0/", p)
		}
	}
}
