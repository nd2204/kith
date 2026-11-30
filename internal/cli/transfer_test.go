package cli_test

import (
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// tricky are values a dotenv writer gets wrong: quotes, backslashes,
// newlines, a carriage return, `#`, `$` and surrounding spaces.
var tricky = map[string]string{
	"PLAIN":   "abc123",
	"QUOTES":  `say "hi" it's`,
	"SLASHES": `C:\path\n\to`,
	"PEM":     "-----BEGIN KEY-----\nMIIB\n-----END KEY-----\n",
	"CRLF":    "a\r\nb",
	"HASH":    "pass # not a comment",
	"DOLLAR":  "$HOME and $$",
	"SPACES":  "  padded  ",
	"EMPTY":   "",
}

func TestDownloadEnvThenUploadRoundTrips(t *testing.T) {
	src := founded(t)
	src.mustRun(t, "", "environments", "create", "dev")
	for k, v := range tricky {
		src.mustRun(t, v, "secrets", "set", k)
	}
	dump := src.mustRun(t, "", "secrets", "download", "--format", "env")

	dst := founded(t)
	dst.mustRun(t, "", "environments", "create", "dev")
	dst.mustRun(t, dump, "secrets", "upload", "-")
	for k, want := range tricky {
		if got := dst.mustRun(t, "", "secrets", "get", k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
	if got := dst.mustRun(t, "", "secrets", "download", "--format", "env"); got != dump {
		t.Errorf("second download differs:\n%s\nfirst:\n%s", got, dump)
	}
}

func TestDownloadEnvWritesOneQuotedLinePerKey(t *testing.T) {
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	b.mustRun(t, "", "secrets", "set", "B", "two\nlines")
	b.mustRun(t, "", "secrets", "set", "A", `x"y`)
	got := b.mustRun(t, "", "secrets", "download", "--format", "env")
	want := "A=\"x\\\"y\"\nB=\"two\\nlines\"\n"
	if got != want {
		t.Errorf("download = %q, want %q", got, want)
	}
	if !strings.HasSuffix(got, "\n") {
		t.Errorf("no final newline")
	}
}

func TestDownloadJSONIsAFlatObjectOfStrings(t *testing.T) {
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	b.mustRun(t, "", "secrets", "set", "PORT", "8080")
	b.mustRun(t, "", "secrets", "set", "HTML", "<a & b>")
	got := b.mustRun(t, "", "secrets", "download", "--format", "json")
	want := "{\n  \"HTML\": \"<a & b>\",\n  \"PORT\": \"8080\"\n}\n"
	if got != want {
		t.Errorf("download = %q, want %q", got, want)
	}
}

func TestDownloadJSONThenUploadRoundTrips(t *testing.T) {
	src := founded(t)
	src.mustRun(t, "", "environments", "create", "dev")
	for k, v := range tricky {
		src.mustRun(t, v, "secrets", "set", k)
	}
	dump := src.mustRun(t, "", "secrets", "download", "--format", "json")

	dst := founded(t)
	dst.mustRun(t, "", "environments", "create", "dev")
	dst.mustRun(t, dump, "secrets", "upload", "--format", "json", "-")
	for k, want := range tricky {
		if got := dst.mustRun(t, "", "secrets", "get", k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

func TestDownloadExpandsReferencesUnlessRaw(t *testing.T) {
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	b.mustRun(t, "", "secrets", "set", "HOST", "db.local")
	b.mustRun(t, "", "secrets", "set", "URL", "postgres://${HOST}/app")
	if got := b.mustRun(t, "", "secrets", "download"); !strings.Contains(got, `URL="postgres://db.local/app"`) {
		t.Errorf("download = %q, want URL expanded", got)
	}
	if got := b.mustRun(t, "", "secrets", "download", "--raw"); !strings.Contains(got, `URL="postgres://${HOST}/app"`) {
		t.Errorf("download --raw = %q, want URL as stored", got)
	}
}

func TestDownloadFailsOnAReferenceThatDoesNotResolve(t *testing.T) {
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	b.mustRun(t, "", "secrets", "set", "URL", "${MISSING}")
	code, stdout, stderr := b.run(t, "secrets", "download")
	if code == 0 || stdout != "" || !strings.Contains(stderr, "MISSING") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
	}
}

func TestDownloadOfABranchConfigIncludesInheritedKeys(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "root")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "B", "root")
	b.mustRun(t, "", "configs", "create", "dev_alice")
	b.mustRun(t, "", "secrets", "set", "-c", "dev_alice", "B", "mine")
	got := b.mustRun(t, "", "secrets", "download", "-c", "dev_alice")
	if want := "A=\"root\"\nB=\"mine\"\n"; got != want {
		t.Errorf("download = %q, want %q", got, want)
	}
}

func TestDownloadOutWritesAPrivateFile(t *testing.T) {
	b := withDev(t)
	stdout := b.mustRun(t, "", "secrets", "download", "--out", "dev.json")
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	path := filepath.Join(b.dir, "dev.json")
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := "{\n  \"A\": \"1\",\n  \"B\": \"2\"\n}\n"; string(data) != want {
		t.Errorf("dev.json = %q, want json from the extension: %q", data, want)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
			t.Errorf("mode = %v, want 0600", fi.Mode().Perm())
		}
	}
	// Downloading again replaces the file, still private.
	os.Chmod(path, 0o644)
	b.mustRun(t, "", "secrets", "download", "--format", "env", "--out", "dev.json")
	data, _ = os.ReadFile(path)
	if string(data) != "A=\"1\"\nB=\"2\"\n" {
		t.Errorf("after --format env: %q", data)
	}
	if runtime.GOOS != "windows" {
		if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o600 {
			t.Errorf("mode after replace = %v, want 0600", fi.Mode().Perm())
		}
	}
}

func TestDownloadOutWarnsWhenGitWouldTrackTheFile(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	b := withDev(t)
	const warning = "not ignored by git"
	if _, _, stderr := b.runIn(t, "", "secrets", "download", "--out", "outside.env"); strings.Contains(stderr, warning) {
		t.Errorf("outside a work tree: stderr = %q, want no warning", stderr)
	}
	if out, err := exec.Command("git", "init", "-q", b.dir).CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	if _, _, stderr := b.runIn(t, "", "secrets", "download", "--out", "dev.env"); !strings.Contains(stderr, "dev.env holds secrets and is "+warning) {
		t.Errorf("unignored: stderr = %q, want a warning", stderr)
	}
	os.WriteFile(filepath.Join(b.dir, ".gitignore"), []byte("*.env\n"), 0o644)
	if _, _, stderr := b.runIn(t, "", "secrets", "download", "--out", "dev.env"); strings.Contains(stderr, warning) {
		t.Errorf("ignored: stderr = %q, want no warning", stderr)
	}
}

// changeFiles counts the Change files in b's store.
func changeFiles(t *testing.T, b *box) int {
	t.Helper()
	n := 0
	filepath.WalkDir(filepath.Join(b.dataDir, "store", "logs"), func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() && !strings.HasPrefix(d.Name(), ".") {
			n++
		}
		return err
	})
	return n
}

func TestUploadWritesOneChangeAndKeepsOtherKeys(t *testing.T) {
	b := withDev(t)
	before := changeFiles(t, b)
	os.WriteFile(filepath.Join(b.dir, "new.env"), []byte("B=two\nC=three\nD=four\n"), 0o600)
	_, _, stderr := b.runIn(t, "", "secrets", "upload", "new.env")
	if !strings.Contains(stderr, `uploaded 3 keys to config "dev"`) {
		t.Errorf("stderr = %q", stderr)
	}
	if n := changeFiles(t, b) - before; n != 1 {
		t.Errorf("upload wrote %d Changes, want 1", n)
	}
	got := b.mustRun(t, "", "secrets", "download")
	if want := "A=\"1\"\nB=\"two\"\nC=\"three\"\nD=\"four\"\n"; got != want {
		t.Errorf("after upload: %q, want %q", got, want)
	}
}

func TestUploadReadsHandWrittenDotenv(t *testing.T) {
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	file := "# app settings\n" +
		"\n" +
		"export API_URL=https://api.example.com  # prod\n" +
		"TOKEN = 'abc\"def'\r\n" +
		"CERT=\"-----BEGIN-----\nMIIB\n-----END-----\"\n" +
		"EMPTY=\n" +
		"COLOR=#fff\n"
	b.mustRun(t, file, "secrets", "upload", "-")
	want := map[string]string{
		"API_URL": "https://api.example.com",
		"TOKEN":   `abc"def`,
		"CERT":    "-----BEGIN-----\nMIIB\n-----END-----",
		"EMPTY":   "",
		"COLOR":   "#fff",
	}
	for k, v := range want {
		if got := b.mustRun(t, "", "secrets", "get", k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
}

func TestUploadRefusesABadFileAndWritesNothing(t *testing.T) {
	b := withDev(t)
	cases := map[string]struct{ format, file, want string }{
		"no equals":         {"env", "A=1\nJUSTTEXT\n", "line 2"},
		"unterminated":      {"env", "A=\"open\n", "unterminated"},
		"junk after quote":  {"env", "A=\"x\" y\n", "line 1"},
		"key twice":         {"env", "A=1\nB=2\nA=3\n", "line 3: A is already set on line 1"},
		"bad key":           {"env", "MY-KEY=1\n", "invalid key"},
		"NUL":               {"env", "A=\"a\x00b\"\n", "NUL"},
		"too large":         {"env", "A=" + strings.Repeat("x", 64<<10+1) + "\n", "limit"},
		"json number":       {"json", `{"A": 1}`, "not a string"},
		"json nested":       {"json", `{"A": {"B": "1"}}`, "nested object"},
		"json array":        {"json", `["A"]`, "JSON object"},
		"json key twice":    {"json", `{"A": "1", "A": "2"}`, "twice"},
		"json trailing":     {"json", `{"A": "1"} {}`, "after the JSON object"},
		"json not finished": {"json", `{"A": "1"`, ""},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			before := changeFiles(t, b)
			code, _, stderr := b.runIn(t, c.file, "secrets", "upload", "--format", c.format, "-")
			if code == 0 || !strings.Contains(stderr, c.want) {
				t.Errorf("exit %d, stderr %q, want it to mention %q", code, stderr, c.want)
			}
			if n := changeFiles(t, b) - before; n != 0 {
				t.Errorf("wrote %d Changes", n)
			}
		})
	}
	if got := b.mustRun(t, "", "secrets", "download"); got != "A=\"1\"\nB=\"2\"\n" {
		t.Errorf("config changed: %q", got)
	}
}

func TestUploadOfAnEmptyFileWritesNothing(t *testing.T) {
	b := withDev(t)
	before := changeFiles(t, b)
	code, _, stderr := b.runIn(t, "# nothing\n", "secrets", "upload", "-")
	if code != 0 || !strings.Contains(stderr, "no keys") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
	if changeFiles(t, b) != before {
		t.Errorf("wrote a Change")
	}
}

func TestUploadPicksJSONFromTheExtension(t *testing.T) {
	b := withDev(t)
	os.WriteFile(filepath.Join(b.dir, "keys.json"), []byte(`{"C": "3"}`), 0o600)
	b.mustRun(t, "", "secrets", "upload", "keys.json")
	if got := b.get(t, "dev", "C"); got != "3" {
		t.Errorf("C = %q", got)
	}
}

func TestUploadNeedsAGrant(t *testing.T) {
	alice := withDev(t)
	bob := newBox(t, "bobs-laptop")
	admit(t, alice, bob, "bob", false)
	code, _, stderr := bob.runIn(t, "A=9\n", "secrets", "upload", "-p", "vet45", "-c", "dev", "-")
	if code == 0 || !strings.Contains(stderr, "no Grant") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

func TestDownloadUploadMovesKeysToAnotherConfigKeepingReferences(t *testing.T) {
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	b.mustRun(t, "", "environments", "create", "dev2")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "HOST", "db.local")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "URL", "pg://${HOST}")
	dump := b.mustRun(t, "", "secrets", "download", "-c", "dev", "--raw")
	b.mustRun(t, dump, "secrets", "upload", "-c", "dev2", "-")
	b.mustRun(t, "", "secrets", "set", "-c", "dev2", "HOST", "db.new")
	if got := b.get(t, "dev2", "URL"); got != "pg://db.new" {
		t.Errorf("dev2 URL = %q, want the reference kept", got)
	}
}
