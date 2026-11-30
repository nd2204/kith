package secretfile_test

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nd2204/kith/internal/secretfile"
)

// TestMain lets the test binary play a `kith run` that writes Secret files
// and then hangs until killed: `<test binary> hold <ledger> <path>...`.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "hold" {
		var files []secretfile.File
		for _, p := range os.Args[3:] {
			files = append(files, secretfile.File{Path: p, Data: []byte("held")})
		}
		if _, err := secretfile.Write(os.Args[2], files, func(string) {}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		fmt.Println("ready")
		select {}
	}
	os.Exit(m.Run())
}

// diedHolding leaves what a run killed while holding paths leaves behind.
func diedHolding(t *testing.T, ledger string, paths ...string) {
	t.Helper()
	self, _ := os.Executable()
	cmd := exec.Command(self, append([]string{"hold", ledger}, paths...)...)
	cmd.Stderr = os.Stderr
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	if line, err := bufio.NewReader(out).ReadString('\n'); line != "ready\n" {
		cmd.Process.Kill()
		t.Fatalf("holder did not get ready: %q, %v", line, err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	cmd.Wait()
}

// warnings collects what a call warns about.
type warnings []string

func (w *warnings) add(msg string) { *w = append(*w, msg) }

func mustWrite(t *testing.T, ledger string, files ...secretfile.File) *secretfile.Set {
	t.Helper()
	var w warnings
	s, err := secretfile.Write(ledger, files, w.add)
	if err != nil {
		t.Fatal(err)
	}
	if len(w) > 0 {
		t.Errorf("Write warned: %q", w)
	}
	return s
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestWriteThenRemove(t *testing.T) {
	dir := t.TempDir()
	jks := filepath.Join(dir, "android", "app", "upload.jks")
	p8 := filepath.Join(dir, "key.p8")
	data := []byte{0xfe, 0xed, 0x00, 0x01}
	s := mustWrite(t, t.TempDir(), secretfile.File{Path: jks, Data: data}, secretfile.File{Path: p8, Data: []byte("-----BEGIN")})

	if got, err := os.ReadFile(jks); err != nil || string(got) != string(data) {
		t.Errorf("%s = %v, %v; want the bytes given", jks, got, err)
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{jks: 0o600, p8: 0o600, filepath.Dir(jks): 0o700, filepath.Join(dir, "android"): 0o700} {
			if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != want {
				t.Errorf("%s: %v, %v; want mode %o", path, fi.Mode(), err, want)
			}
		}
	}

	var w warnings
	s.Remove(w.add)
	if len(w) > 0 {
		t.Errorf("Remove warned: %q", w)
	}
	for _, p := range []string{jks, p8, filepath.Join(dir, "android")} {
		if exists(p) {
			t.Errorf("%s still there after Remove", p)
		}
	}
	if !exists(dir) {
		t.Errorf("Remove took %s, a directory kith did not make", dir)
	}
}

func TestRemoveKeepsAFileChangedWhileRunning(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "sub", "google-services.json")
	s := mustWrite(t, t.TempDir(), secretfile.File{Path: path, Data: []byte(`{"a":1}`)})
	if err := os.WriteFile(path, []byte(`{"a":2}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var w warnings
	s.Remove(w.add)
	if got, _ := os.ReadFile(path); string(got) != `{"a":2}` {
		t.Errorf("Remove took a file changed since kith wrote it; now %q", got)
	}
	if len(w) != 1 || !strings.Contains(w[0], path) {
		t.Errorf("warnings = %q, want one naming %s", w, path)
	}
}

func TestWriteRefusesAFileAlreadyThere(t *testing.T) {
	dir := t.TempDir()
	mine := filepath.Join(dir, "new", "a.json")
	theirs := filepath.Join(dir, "key.p8")
	if err := os.WriteFile(theirs, []byte("the user's own"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := secretfile.Write(t.TempDir(), []secretfile.File{{Path: mine, Data: []byte("x")}, {Path: theirs, Data: []byte("y")}}, func(string) {})
	if err == nil || !strings.Contains(err.Error(), theirs) {
		t.Fatalf("err = %v, want a refusal naming %s", err, theirs)
	}
	if got, _ := os.ReadFile(theirs); string(got) != "the user's own" {
		t.Errorf("%s was overwritten: %q", theirs, got)
	}
	if exists(mine) || exists(filepath.Dir(mine)) {
		t.Errorf("the refused Write still wrote %s", mine)
	}
}

func TestWriteRefusesAPathALiveRunHolds(t *testing.T) {
	ledger := t.TempDir()
	path := filepath.Join(t.TempDir(), "upload.jks")
	first := mustWrite(t, ledger, secretfile.File{Path: path, Data: []byte("first")})
	_, err := secretfile.Write(ledger, []secretfile.File{{Path: path, Data: []byte("second")}}, func(string) {})
	if err == nil || !strings.Contains(err.Error(), path) {
		t.Fatalf("err = %v, want a refusal naming %s", err, path)
	}
	if got, _ := os.ReadFile(path); string(got) != "first" {
		t.Errorf("%s = %q, want the first run's", path, got)
	}
	first.Remove(func(string) {})
	if exists(path) {
		t.Errorf("%s still there after the first run ended", path)
	}
}

func TestWriteUndoesAHalfDoneWrite(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "blocker"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ok := filepath.Join(dir, "made", "a.json")
	bad := filepath.Join(dir, "blocker", "b.json") // its parent is a file
	ledger := t.TempDir()
	if _, err := secretfile.Write(ledger, []secretfile.File{{Path: ok, Data: []byte("a")}, {Path: bad, Data: []byte("b")}}, func(string) {}); err == nil {
		t.Fatal("Write succeeded under a file")
	}
	if exists(ok) || exists(filepath.Dir(ok)) {
		t.Errorf("the failed Write left %s behind", ok)
	}
	if entries, _ := os.ReadDir(ledger); len(entries) != 0 {
		t.Errorf("the failed Write left %d ledger entries", len(entries))
	}
}

func TestWriteNeverTakesAFileItDidNotMake(t *testing.T) {
	dir := t.TempDir()
	theirs := filepath.Join(dir, "key.p8")
	if err := os.WriteFile(theirs, []byte("same"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := secretfile.Write(t.TempDir(), []secretfile.File{{Path: filepath.Join(dir, "a"), Data: []byte("a")}, {Path: theirs, Data: []byte("same")}}, func(string) {})
	if err == nil {
		t.Fatal("Write over an existing file succeeded")
	}
	if !strings.Contains(err.Error(), "already") {
		t.Errorf("err = %v, want it to say the file is already there", err)
	}
	if !exists(theirs) {
		t.Errorf("the refused Write removed %s, which it did not make", theirs)
	}
}

func TestWriteSweepsTheLeftoversOfADeadRun(t *testing.T) {
	ledger, dir := t.TempDir(), t.TempDir()
	path := filepath.Join(dir, "made", "upload.jks")
	diedHolding(t, ledger, path)
	if !exists(path) {
		t.Fatalf("the killed run left no %s; the test proves nothing", path)
	}
	s := mustWrite(t, ledger, secretfile.File{Path: path, Data: []byte("next")})
	if got, _ := os.ReadFile(path); string(got) != "next" {
		t.Errorf("%s = %q, want the next run's", path, got)
	}
	s.Remove(func(string) {})
	if exists(filepath.Dir(path)) {
		t.Errorf("%s still there after both runs ended", filepath.Dir(path))
	}
	if entries, _ := os.ReadDir(ledger); len(entries) != 0 {
		t.Errorf("ledger holds %d entries after both runs ended", len(entries))
	}
}

func TestSweepKeepsALeftoverChangedSince(t *testing.T) {
	ledger := t.TempDir()
	path := filepath.Join(t.TempDir(), "key.p8")
	diedHolding(t, ledger, path)
	if err := os.WriteFile(path, []byte("edited"), 0o600); err != nil {
		t.Fatal(err)
	}
	var w warnings
	if err := secretfile.Sweep(ledger, w.add); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(path); string(got) != "edited" {
		t.Errorf("Sweep took a leftover changed since: %q", got)
	}
	if len(w) != 1 || !strings.Contains(w[0], path) {
		t.Errorf("warnings = %q, want one naming %s", w, path)
	}
	if _, err := secretfile.Write(ledger, []secretfile.File{{Path: path, Data: []byte("x")}}, func(string) {}); err == nil {
		t.Error("Write over the kept leftover succeeded")
	}
}

// gitRepo makes a git work tree whose .gitignore holds ignore.
func gitRepo(t *testing.T, ignore string) string {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	root := t.TempDir()
	if out, err := exec.Command("git", "init", "-q", root).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	if err := os.WriteFile(filepath.Join(root, ".gitignore"), []byte(ignore), 0o600); err != nil {
		t.Fatal(err)
	}
	return root
}

func TestWriteRefusesAPathGitWouldTrack(t *testing.T) {
	root := gitRepo(t, "*.p8\n")
	tracked := filepath.Join(root, "android", "app", "upload.jks")
	ignored := filepath.Join(root, "keys", "AuthKey.p8")
	_, err := secretfile.Write(t.TempDir(), []secretfile.File{{Path: ignored, Data: []byte("a")}, {Path: tracked, Data: []byte("b")}}, func(string) {})
	if err == nil {
		t.Fatal("Write into the work tree without a .gitignore entry succeeded")
	}
	if !strings.Contains(err.Error(), "\n  /android/app/upload.jks\n") && !strings.HasSuffix(err.Error(), "\n  /android/app/upload.jks") {
		t.Errorf("err = %q, want the line to add to .gitignore", err)
	}
	if strings.Contains(err.Error(), "AuthKey.p8") {
		t.Errorf("err = %q names an ignored path", err)
	}
	if exists(ignored) || exists(filepath.Join(root, "android")) {
		t.Error("the refused Write still wrote something")
	}
	s := mustWrite(t, t.TempDir(), secretfile.File{Path: ignored, Data: []byte("a")})
	s.Remove(func(string) {})
}
