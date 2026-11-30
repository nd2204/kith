package cli_test

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// fileHelper prints, for each path, what the child of `run` finds there:
// `<path> <mode> <base64 of the bytes>`, or `<path> missing`.
func fileHelper(paths []string) int {
	for _, p := range paths {
		fi, err := os.Stat(p)
		if err != nil {
			fmt.Println(p, "missing")
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		fmt.Printf("%s %o %s\n", p, fi.Mode().Perm(), base64.StdEncoding.EncodeToString(data))
	}
	return 0
}

// clobberHelper overwrites the file at path, as a tool might while it runs.
func clobberHelper(path string) int {
	if err := os.WriteFile(path, []byte("changed by the tool"), 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	return 0
}

// gitInit makes dir a git work tree ignoring what .gitignore lines say.
func gitInit(t *testing.T, dir string, ignore ...string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	if out, err := exec.Command("git", "init", "-q", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	body := strings.Join(ignore, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// keystore is the binary file the tests store as base64.
var keystore = []byte{0xfe, 0xed, 0xfe, 0xed, 0x00, 0x00, 0x00, 0x02, 0xff}

// withKeystore is a founded box whose Config dev holds the keystore as
// base64 in ANDROID_KEYSTORE, in a git work tree that ignores *.jks.
func withKeystore(t *testing.T) *box {
	t.Helper()
	b := withDev(t)
	gitInit(t, b.dir, "*.jks")
	b.mustRun(t, "", "secrets", "set", "ANDROID_KEYSTORE", base64.StdEncoding.EncodeToString(keystore))
	return b
}

func TestRunWritesSecretFilesForTheCommandOnly(t *testing.T) {
	b := withKeystore(t)
	jks := filepath.Join(b.dir, "android", "app", "upload.jks")
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\ncommands:\n  release:\n"+
		"    run: "+yamlQuote(helperLine("file", jks))+"\n"+
		"    files:\n      android/app/upload.jks: { key: ANDROID_KEYSTORE, decode: base64 }\n")
	out := b.mustRun(t, "", "run", "release")
	want := fmt.Sprintf("%s %o %s\n", jks, 0o600, base64.StdEncoding.EncodeToString(keystore))
	if os.PathSeparator == '\\' {
		want = jks + " " + strings.Fields(out)[1] + " " + base64.StdEncoding.EncodeToString(keystore) + "\n"
	}
	if out != want {
		t.Errorf("the command saw %q, want %q", out, want)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "android")); !os.IsNotExist(err) {
		t.Errorf("the secret file or its directories outlived the command: %v", err)
	}
}

func TestRunRefusesASecretFileGitWouldTrack(t *testing.T) {
	b := withKeystore(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\ncommands:\n  release:\n"+
		"    run: "+yamlQuote(helperLine("args", "ran"))+"\n"+
		"    files:\n      keys/upload.keystore: { key: ANDROID_KEYSTORE, decode: base64 }\n")
	code, stdout, stderr := b.run(t, "run", "release")
	if code == 0 || stdout != "" {
		t.Fatalf("exit %d, stdout %q; want it stopped", code, stdout)
	}
	if !strings.Contains(stderr, "\n  /keys/upload.keystore") {
		t.Errorf("stderr = %q, want the line to add to .gitignore", stderr)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "keys")); !os.IsNotExist(err) {
		t.Errorf("the refused run wrote something: %v", err)
	}
}

func TestRunRefusesToReplaceARealFile(t *testing.T) {
	b := withKeystore(t)
	jks := filepath.Join(b.dir, "upload.jks")
	if err := os.WriteFile(jks, []byte("the team's real keystore"), 0o600); err != nil {
		t.Fatal(err)
	}
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\ncommands:\n  release:\n"+
		"    run: "+yamlQuote(helperLine("args", "ran"))+"\n"+
		"    files:\n      upload.jks: { key: ANDROID_KEYSTORE, decode: base64 }\n")
	code, stdout, stderr := b.run(t, "run", "release")
	if code == 0 || stdout != "" || !strings.Contains(stderr, jks) {
		t.Errorf("exit %d, stdout %q, stderr %q; want a refusal naming %s", code, stdout, stderr, jks)
	}
	if got, _ := os.ReadFile(jks); string(got) != "the team's real keystore" {
		t.Errorf("%s = %q; kith touched it", jks, got)
	}
}

// kithEnv lets a child of `run` run kith on b's store, through the kith
// helper.
func kithEnv(t *testing.T, b *box) {
	t.Helper()
	ring := filepath.Join(t.TempDir(), "keyring.json")
	data, _ := json.Marshal(b.keyring.items)
	if err := os.WriteFile(ring, data, 0o600); err != nil {
		t.Fatal(err)
	}
	b.env["KITH_TEST_DATA"], b.env["KITH_TEST_STATE"] = b.dataDir, b.stateDir
	b.env["KITH_TEST_MOUNT"], b.env["KITH_TEST_KEYRING"] = b.mountDir, ring
}

func TestRunRefusesASecretFileAnotherRunHolds(t *testing.T) {
	b := withKeystore(t)
	kithEnv(t, b)
	files := "    files:\n      upload.jks: { key: ANDROID_KEYSTORE, decode: base64 }\n"
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\ncommands:\n"+
		"  outer:\n    run: "+yamlQuote(helperLine("kith", "run", "inner"))+"\n"+files+
		"  inner:\n    run: "+yamlQuote(helperLine("args", "inner ran"))+"\n"+files)
	code, stdout, stderr := b.run(t, "run", "outer")
	if code == 0 || stdout != "" {
		t.Fatalf("exit %d, stdout %q; want the second run refused", code, stdout)
	}
	if !strings.Contains(stderr, "still running") {
		t.Errorf("stderr = %q, want it to say another run holds the file", stderr)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "upload.jks")); !os.IsNotExist(err) {
		t.Errorf("upload.jks outlived both runs: %v", err)
	}
}

func TestRunKeepsASecretFileTheCommandChanged(t *testing.T) {
	b := withKeystore(t)
	jks := filepath.Join(b.dir, "upload.jks")
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\ncommands:\n  release:\n"+
		"    run: "+yamlQuote(helperLine("clobber", jks))+"\n"+
		"    files:\n      upload.jks: { key: ANDROID_KEYSTORE, decode: base64 }\n")
	code, _, stderr := b.run(t, "run", "release")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if got, _ := os.ReadFile(jks); string(got) != "changed by the tool" {
		t.Errorf("%s = %q, want the command's change kept", jks, got)
	}
	if !strings.Contains(stderr, "warning") || !strings.Contains(stderr, jks) {
		t.Errorf("stderr = %q, want a warning naming %s", stderr, jks)
	}
}

func TestRunSecretFileKeysAreRequired(t *testing.T) {
	b := withKeystore(t)
	present := filepath.Join(b.dir, "upload.jks")
	absent := filepath.Join(b.dir, "other.jks")
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\ncommands:\n  release:\n"+
		"    run: "+yamlQuote(helperLine("file", present, absent))+"\n"+
		"    files:\n      upload.jks: { key: ANDROID_KEYSTORE, decode: base64 }\n      other.jks: NO_SUCH_KEY\n")
	code, stdout, stderr := b.run(t, "run", "release")
	if code == 0 || stdout != "" || !strings.Contains(stderr, "NO_SUCH_KEY") {
		t.Fatalf("exit %d, stdout %q, stderr %q; want a stop naming NO_SUCH_KEY", code, stdout, stderr)
	}
	out := b.mustRun(t, "", "run", "--allow-missing", "release")
	got := lines(out)
	if len(got) != 2 || !strings.HasPrefix(got[0], present+" ") || strings.HasSuffix(got[0], " missing") || got[1] != absent+" missing" {
		t.Errorf("with --allow-missing the command saw %q; want upload.jks written and other.jks not", got)
	}
}

func TestRunStopsOnBadBase64BeforeWritingAnything(t *testing.T) {
	b := withKeystore(t)
	b.mustRun(t, "", "secrets", "set", "BROKEN", "not base64!")
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\ncommands:\n  release:\n"+
		"    run: "+yamlQuote(helperLine("args", "ran"))+"\n    mount: env\n"+
		"    files:\n      upload.jks: { key: ANDROID_KEYSTORE, decode: base64 }\n      broken.jks: { key: BROKEN, decode: base64 }\n")
	code, stdout, stderr := b.run(t, "run", "release")
	if code == 0 || stdout != "" || !strings.Contains(stderr, "BROKEN") {
		t.Fatalf("exit %d, stdout %q, stderr %q; want a stop naming BROKEN", code, stdout, stderr)
	}
	if _, err := os.Stat(filepath.Join(b.dir, "upload.jks")); !os.IsNotExist(err) {
		t.Errorf("upload.jks was written: %v", err)
	}
	if entries, _ := os.ReadDir(b.mountDir); len(entries) != 0 {
		t.Errorf("a mount was written")
	}
}

func TestRunWarnsOnAJSONMountWithSecretFiles(t *testing.T) {
	b := withKeystore(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\ncommands:\n  release:\n"+
		"    run: "+yamlQuote(helperLine("args", "ran"))+"\n    mount: json\n"+
		"    files:\n      upload.jks: { key: ANDROID_KEYSTORE, decode: base64 }\n")
	code, stdout, stderr := b.run(t, "run", "release")
	if code != 0 || stdout != "ran\n" {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	if !strings.Contains(stderr, "warning") || !strings.Contains(stderr, "mount") {
		t.Errorf("stderr = %q, want a warning about the json mount", stderr)
	}
}

func TestSecretsSetFromFileStoresTheTextAsIs(t *testing.T) {
	b := withDev(t)
	p8 := "-----BEGIN PRIVATE KEY-----\nMIGT\n-----END PRIVATE KEY-----\n"
	if err := os.WriteFile(filepath.Join(b.dir, "AuthKey.p8"), []byte(p8), 0o600); err != nil {
		t.Fatal(err)
	}
	b.mustRun(t, "", "secrets", "set", "ASC_KEY", "--from-file", "AuthKey.p8")
	if got := b.get(t, "dev", "ASC_KEY"); got != p8 {
		t.Errorf("ASC_KEY = %q, want the file as is", got)
	}
	b.mustRun(t, "from stdin\n", "secrets", "set", "PIPED", "--from-file", "-")
	if got := b.get(t, "dev", "PIPED"); got != "from stdin\n" {
		t.Errorf("PIPED = %q, want stdin as is", got)
	}
}

func TestSecretsSetFromFileRefusesBinaryUnlessBase64(t *testing.T) {
	b := withDev(t)
	if err := os.WriteFile(filepath.Join(b.dir, "upload.jks"), keystore, 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := b.run(t, "secrets", "set", "ANDROID_KEYSTORE", "--from-file", "upload.jks")
	if code == 0 || !strings.Contains(stderr, "--base64") {
		t.Fatalf("exit %d, stderr %q; want a refusal pointing at --base64", code, stderr)
	}
	b.mustRun(t, "", "secrets", "set", "ANDROID_KEYSTORE", "--from-file", "upload.jks", "--base64")
	if got := b.get(t, "dev", "ANDROID_KEYSTORE"); got != base64.StdEncoding.EncodeToString(keystore) {
		t.Errorf("ANDROID_KEYSTORE = %q, want the file in base64", got)
	}
}

func TestSecretsSetFromFileLimitCountsTheEncodedSize(t *testing.T) {
	b := withDev(t)
	// 50 KiB of bytes is under 64 KiB, but not once in base64.
	if err := os.WriteFile(filepath.Join(b.dir, "big.bin"), make([]byte, 50<<10), 0o600); err != nil {
		t.Fatal(err)
	}
	code, _, stderr := b.run(t, "secrets", "set", "BIG", "--from-file", "big.bin", "--base64")
	if code == 0 || !strings.Contains(stderr, "64 KiB") {
		t.Errorf("exit %d, stderr %q; want the 64 KiB limit", code, stderr)
	}
}

func TestSecretsSetFromFileFlags(t *testing.T) {
	b := withDev(t)
	for _, args := range [][]string{
		{"secrets", "set", "K", "v", "--from-file", "x"},
		{"secrets", "set", "K", "v", "--base64"},
	} {
		if code, _, _ := b.run(t, args...); code == 0 {
			t.Errorf("kith %s succeeded", strings.Join(args, " "))
		}
	}
}
