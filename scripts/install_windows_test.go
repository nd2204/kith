//go:build windows

package scripts_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nd2204/kith/internal/release"
)

var windowsAMD64 = release.Target{OS: "windows", Arch: "amd64"}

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
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", script)
	cmd.Env = append(os.Environ(), "KITH_RELEASES_URL="+r.srv.URL, "KITH_INSTALL_DIR="+dir)
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestInstallPs1InstallsLatest(t *testing.T) {
	r := newFakeRelease(t)
	r.publish(windowsAMD64, "v1.2.3")
	dir := filepath.Join(t.TempDir(), "kith")

	out, err := powershell(t, r, dir, "irm $env:KITH_RELEASES_URL/latest/download/install.ps1 | iex")
	if err != nil {
		t.Fatalf("install: %v\n%s", err, out)
	}
	got, err := os.ReadFile(filepath.Join(dir, "kith.exe"))
	if err != nil || !strings.Contains(string(got), "kith v1.2.3") {
		t.Fatalf("kith.exe = %q, %v\n%s", got, err, out)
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
