package cli_test

import (
	"encoding/json"
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/cli"
)

// TestMain lets the test binary stand in for the programs kith runs:
// `<test binary> helper <role> [args]` plays role instead of running tests.
func TestMain(m *testing.M) {
	if len(os.Args) > 2 && os.Args[1] == "helper" {
		os.Exit(helper(os.Args[2], os.Args[3:]))
	}
	os.Exit(m.Run())
}

func helper(role string, args []string) int {
	switch role {
	case "env": // print the environment, sorted
		env := os.Environ()
		slices.Sort(env)
		for _, kv := range env {
			fmt.Println(kv)
		}
	case "args": // print each argument on its own line
		for _, a := range args {
			fmt.Println(a)
		}
	case "pwd":
		d, _ := os.Getwd()
		fmt.Println(d)
	case "exit":
		n, _ := strconv.Atoi(args[0])
		fmt.Fprintln(os.Stderr, "child stderr")
		return n
	case "trap":
		return trap()
	case "mount":
		return mountHelper()
	case "file":
		return fileHelper(args)
	case "clobber":
		return clobberHelper(args[0])
	case "hold":
		return holdHelper()
	case "kith": // kith itself, isolated by the KITH_TEST_* variables
		return kithHelper(args)
	default:
		fmt.Fprintf(os.Stderr, "unknown helper role %q\n", role)
		return 2
	}
	return 0
}

// kithHelper runs kith on the box described by KITH_TEST_DATA,
// KITH_TEST_STATE, KITH_TEST_MOUNT and KITH_TEST_KEYRING (a JSON file of
// keyring items).
func kithHelper(args []string) int {
	k := newFakeKeyring()
	b, err := os.ReadFile(os.Getenv("KITH_TEST_KEYRING"))
	if err == nil {
		err = json.Unmarshal(b, &k.items)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	code := cli.RunEnv(args, cli.BuildInfo{Version: "dev"}, cli.Env{
		DataDir: os.Getenv("KITH_TEST_DATA"), StateDir: os.Getenv("KITH_TEST_STATE"),
		MountDir: os.Getenv("KITH_TEST_MOUNT"), Keyring: k,
	})
	if b, err := json.Marshal(k.items); err == nil {
		_ = os.WriteFile(os.Getenv("KITH_TEST_KEYRING"), b, 0o600)
	}
	return code
}

var helperBin, _ = os.Executable()

// helperArgs is the argv of a helper playing role.
func helperArgs(role string, args ...string) []string {
	return append([]string{helperBin, "helper", role}, args...)
}

// helperLine is a shell line running a helper, for a Named command's `run`.
func helperLine(role string, args ...string) string {
	q := func(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
	prefix := ""
	if runtime.GOOS == "windows" {
		q = func(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }
		prefix = "& "
	}
	var parts []string
	for _, a := range helperArgs(role, args...) {
		parts = append(parts, q(a))
	}
	return prefix + strings.Join(parts, " ")
}

// writeSetup writes kith.yaml into dir.
func writeSetup(t *testing.T, dir, body string) {
	t.Helper()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "kith.yaml"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
}

// yamlQuote quotes s as a YAML double-quoted scalar.
func yamlQuote(s string) string { b, _ := json.Marshal(s); return string(b) }

// lines splits stdout into its lines.
func lines(s string) []string { return strings.Split(strings.TrimSuffix(s, "\n"), "\n") }

func TestRunInjectsTheConfigAndKithVariables(t *testing.T) {
	b := withDev(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\n")
	b.env["PATH_FROM_PARENT"] = "kept"
	b.env["A"] = "overridden by the Config"
	code, stdout, stderr := b.run(t, append([]string{"run", "--"}, helperArgs("env")...)...)
	if code != 0 {
		t.Fatalf("exit code %d, stderr = %q", code, stderr)
	}
	env := lines(stdout)
	for _, want := range []string{"A=1", "B=2", "KITH_PROJECT=vet45", "KITH_CONFIG=dev", "KITH_ENVIRONMENT=dev", "PATH_FROM_PARENT=kept"} {
		if !slices.Contains(env, want) {
			t.Errorf("child env lacks %q", want)
		}
	}
	if slices.Contains(env, "A=overridden by the Config") {
		t.Errorf("child env kept the parent's A over the Config's")
	}
}

func TestRunStdoutCarriesOnlyTheChildsOutput(t *testing.T) {
	b := withDev(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\nsurprise: 1\n")
	code, stdout, stderr := b.run(t, append([]string{"run", "--"}, helperArgs("args", "only this")...)...)
	if code != 0 {
		t.Fatalf("exit code %d, stderr = %q", code, stderr)
	}
	if stdout != "only this\n" {
		t.Errorf("stdout = %q, want only the child's output", stdout)
	}
	if !strings.Contains(stderr, `"surprise"`) {
		t.Errorf("stderr = %q, want the unknown-field warning there", stderr)
	}
}

func TestRunPassesTheExitCodeThrough(t *testing.T) {
	b := withDev(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\n")
	code, _, stderr := b.run(t, append([]string{"run", "--"}, helperArgs("exit", "3")...)...)
	if code != 3 {
		t.Errorf("exit code = %d, want 3", code)
	}
	if stderr != "child stderr\n" {
		t.Errorf("stderr = %q, want only the child's: kith adds nothing when the child fails", stderr)
	}
}

func TestRunNamedCommandAppendsShellEscapedArgs(t *testing.T) {
	b := withDev(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\ncommands:\n  echo: "+yamlQuote(helperLine("args", "first"))+"\n")
	args := []string{"two words", "it's", "$A", "`whoami`", `back\slash`, ""}
	stdout := b.mustRun(t, "", append([]string{"run", "echo", "--"}, args...)...)
	if got, want := lines(stdout), append([]string{"first"}, args...); !slices.Equal(got, want) {
		t.Errorf("child args = %q, want %q", got, want)
	}
}

func TestRunNamedCommandRunsInItsDir(t *testing.T) {
	b := withDev(t)
	app := filepath.Join(b.dir, "apps", "erp")
	writeSetup(t, app, "version: 1\nproject: vet45\ncommands:\n"+
		"  here: "+yamlQuote(helperLine("pwd"))+"\n"+
		"  up:\n    run: "+yamlQuote(helperLine("pwd"))+"\n    dir: ..\n")
	b.dir = filepath.Join(app, "lib")
	if err := os.MkdirAll(b.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	same := func(got, want string) bool {
		g, _ := filepath.EvalSymlinks(strings.TrimSpace(got))
		w, _ := filepath.EvalSymlinks(want)
		return g == w
	}
	if got := b.mustRun(t, "", "run", "here"); !same(got, app) {
		t.Errorf("here ran in %q, want %q", got, app)
	}
	if got := b.mustRun(t, "", "run", "up"); !same(got, filepath.Dir(app)) {
		t.Errorf("up ran in %q, want %q", got, filepath.Dir(app))
	}
}

func TestRunUnknownNamedCommandListsTheKnownOnes(t *testing.T) {
	b := withDev(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\ncommands:\n  test: go test\n  build: go build\n")
	code, _, stderr := b.run(t, "run", "deploy")
	if code == 0 || !strings.Contains(stderr, `"deploy"`) || !strings.Contains(stderr, "build") || !strings.Contains(stderr, "test") {
		t.Errorf("exit %d, stderr = %q; want an error naming deploy and listing build, test", code, stderr)
	}
}

func TestRunNeedsASetupForANamedCommand(t *testing.T) {
	b := withDev(t)
	code, _, stderr := b.run(t, "run", "test")
	if code == 0 || !strings.Contains(stderr, "kith setup") {
		t.Errorf("exit %d, stderr = %q; want the hint at `kith setup`", code, stderr)
	}
}

func TestRunChecksEnvironments(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "configs", "create", "dev_alice")
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\ncommands:\n"+
		"  release:\n    run: "+yamlQuote(helperLine("args", "released"))+"\n    environments: [production, staging]\n"+
		"  debug:\n    run: "+yamlQuote(helperLine("args", "debugging"))+"\n    environments: [development, dev]\n")
	code, stdout, stderr := b.run(t, "run", "release")
	if code == 0 || stdout != "" {
		t.Fatalf("release on dev: exit %d, stdout %q; want it refused", code, stdout)
	}
	for _, want := range []string{`"dev"`, "production", "staging"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr = %q, want it to mention %s", stderr, want)
		}
	}
	if got := b.mustRun(t, "", "run", "-c", "dev_alice", "debug"); got != "debugging\n" {
		t.Errorf("debug on dev_alice = %q; a Branch config satisfies its Environment", got)
	}
}

func TestRunChecksRequires(t *testing.T) {
	b := withDev(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nrequires: [A, MISSING_ONE, MISSING_TWO]\n")
	cmd := append([]string{"run", "--"}, helperArgs("args", "ran")...)
	code, stdout, stderr := b.run(t, cmd...)
	if code == 0 || stdout != "" {
		t.Fatalf("exit %d, stdout %q; want it stopped", code, stdout)
	}
	if !strings.Contains(stderr, "MISSING_ONE") || !strings.Contains(stderr, "MISSING_TWO") || strings.Contains(stderr, " A\n") {
		t.Errorf("stderr = %q, want exactly the missing keys listed", stderr)
	}
	if got := b.mustRun(t, "", append([]string{"run", "--allow-missing", "--"}, helperArgs("args", "ran")...)...); got != "ran\n" {
		t.Errorf("--allow-missing: stdout = %q", got)
	}
}

func TestRunRefusesReservedKeys(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "secrets", "set", "KITH_CONFIG", "sneaky")
	writeSetup(t, b.dir, "version: 1\nproject: vet45\n")
	code, stdout, stderr := b.run(t, append([]string{"run", "--"}, helperArgs("args", "ran")...)...)
	if code == 0 || stdout != "" || !strings.Contains(stderr, "KITH_CONFIG") {
		t.Errorf("exit %d, stdout %q, stderr %q; want a refusal naming KITH_CONFIG", code, stdout, stderr)
	}
}

func TestRunResolvesReferences(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "secrets", "set", "URL", "https://${A}.example/${B}")
	writeSetup(t, b.dir, "version: 1\nproject: vet45\n")
	stdout := b.mustRun(t, "", append([]string{"run", "--"}, helperArgs("env")...)...)
	if !slices.Contains(lines(stdout), "URL=https://1.example/2") {
		t.Errorf("child env lacks the resolved URL:\n%s", stdout)
	}
	b.mustRun(t, "", "secrets", "set", "BROKEN", "${NOPE}")
	code, stdout, stderr := b.run(t, append([]string{"run", "--"}, helperArgs("env")...)...)
	if code == 0 || stdout != "" || !strings.Contains(stderr, "NOPE") {
		t.Errorf("exit %d, stdout %q, stderr %q; want a stop naming the missing reference", code, stdout, stderr)
	}
}

func TestRunWithoutGrantStops(t *testing.T) {
	alice := withDev(t)
	bob := newBox(t, "bobs-laptop")
	admit(t, alice, bob, "bob", false)
	writeSetup(t, bob.dir, "version: 1\nproject: vet45\nconfig: dev\n")
	code, stdout, stderr := bob.run(t, append([]string{"run", "--"}, helperArgs("args", "ran")...)...)
	if code == 0 || stdout != "" || !strings.Contains(stderr, "no Grant") {
		t.Errorf("exit %d, stdout %q, stderr %q; want a no-Grant stop", code, stdout, stderr)
	}
}

func TestRunWithoutSetupUsesFlagsAndTheOnlyProject(t *testing.T) {
	b := withDev(t)
	if got := b.mustRun(t, "", append([]string{"run", "--"}, helperArgs("args", "ran")...)...); got != "ran\n" {
		t.Errorf("stdout = %q", got)
	}
}

// configOf runs `kith run -- env` and returns the KITH_CONFIG the child saw.
func configOf(t *testing.T, b *box, args ...string) string {
	t.Helper()
	stdout := b.mustRun(t, "", append(append([]string{"run"}, args...), append([]string{"--"}, helperArgs("env")...)...)...)
	for _, l := range lines(stdout) {
		if v, ok := strings.CutPrefix(l, "KITH_CONFIG="); ok {
			return v
		}
	}
	t.Fatalf("no KITH_CONFIG in child env")
	return ""
}

func TestActiveConfigPrecedence(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "environments", "create", "staging")
	b.mustRun(t, "", "environments", "create", "production")
	b.mustRun(t, "", "configs", "create", "dev_alice")

	code, _, stderr := b.run(t, append([]string{"run", "--"}, helperArgs("env")...)...)
	if code == 0 || !strings.Contains(stderr, "dev_alice") || !strings.Contains(stderr, "staging") {
		t.Fatalf("several configs, nothing chosen: exit %d, stderr %q; want an error listing the configs", code, stderr)
	}
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\n")
	if got := configOf(t, b); got != "dev" {
		t.Errorf("with Setup: %q, want dev", got)
	}
	b.mustRun(t, "", "use", "staging")
	if got := configOf(t, b); got != "staging" {
		t.Errorf("after use: %q, want staging", got)
	}
	b.env["KITH_CONFIG"] = "production"
	if got := configOf(t, b); got != "production" {
		t.Errorf("with KITH_CONFIG: %q, want production", got)
	}
	if got := configOf(t, b, "-c", "dev_alice"); got != "dev_alice" {
		t.Errorf("with -c: %q, want dev_alice", got)
	}
	// The Active config applies to the other commands too.
	delete(b.env, "KITH_CONFIG")
	b.mustRun(t, "", "secrets", "set", "S", "in staging")
	if got := b.get(t, "staging", "S"); got != "in staging" {
		t.Errorf("secrets set went elsewhere than the Active config")
	}
}

func TestUseAppliesToEveryWorktreeOfTheProject(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "configs", "create", "dev_alice")
	main, wt := filepath.Join(b.dir, "main"), filepath.Join(b.dir, "wt")
	writeSetup(t, main, "version: 1\nproject: vet45\nconfig: dev\n")
	writeSetup(t, wt, "version: 1\nproject: vet45\nconfig: dev\n")
	b.dir = main
	out := b.mustRun(t, "", "use", "dev_alice")
	if !strings.Contains(out, "dev_alice") {
		t.Errorf("use stdout = %q", out)
	}
	b.dir = wt
	if got := configOf(t, b); got != "dev_alice" {
		t.Errorf("other worktree runs %q, want dev_alice", got)
	}
}

func TestUseRejectsAnUnknownConfig(t *testing.T) {
	b := withDev(t)
	code, _, stderr := b.run(t, "use", "nope")
	if code == 0 || !strings.Contains(stderr, `"nope"`) || !strings.Contains(stderr, "dev") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

func TestSetupChoosesTheProject(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "alice\n", "projects", "create", "other", "--environments", "dev")
	b.mustRun(t, "", "secrets", "set", "-p", "other", "WHO", "other")
	b.mustRun(t, "", "secrets", "set", "-p", "vet45", "WHO", "vet45")
	writeSetup(t, b.dir, "version: 1\nproject: other\n")
	if got := b.mustRun(t, "", "secrets", "get", "WHO"); got != "other" {
		t.Errorf("secrets get WHO = %q; kith.yaml should pick project other", got)
	}
	b.env["KITH_PROJECT"] = "vet45"
	if got := b.mustRun(t, "", "secrets", "get", "WHO"); got != "vet45" {
		t.Errorf("secrets get WHO = %q; KITH_PROJECT outranks kith.yaml", got)
	}
}

func TestSetupConfigAppliesOnlyToItsProject(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "alice\n", "projects", "create", "other", "--environments", "dev,staging")
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\n")
	code, _, stderr := b.run(t, append([]string{"run", "-p", "other", "--"}, helperArgs("env")...)...)
	if code == 0 || !strings.Contains(stderr, "several configs") {
		t.Errorf("exit %d, stderr %q; the Setup's config belongs to vet45, not other", code, stderr)
	}
}

func TestUseAllSetsEveryProjectWithTheConfig(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "environments", "create", "staging")
	b.mustRun(t, "alice\n", "projects", "create", "pos", "--environments", "dev,staging")
	b.mustRun(t, "alice\n", "projects", "create", "deploy", "--environments", "production")
	if err := os.Mkdir(filepath.Join(b.dir, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	writeSetup(t, filepath.Join(b.dir, "apps", "erp"), "version: 1\nproject: vet45\nconfig: dev\n")
	writeSetup(t, filepath.Join(b.dir, "apps", "pos"), "version: 1\nproject: pos\nconfig: dev\n")
	writeSetup(t, filepath.Join(b.dir, "tools", "deploy"), "version: 1\nproject: deploy\n")
	writeSetup(t, filepath.Join(b.dir, "tools", "stranger"), "version: 1\nproject: unknown-here\n")
	b.dir = filepath.Join(b.dir, "apps", "erp")

	code, stdout, stderr := b.run(t, "use", "--all", "staging")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q; a Project lacking the Config must not stop use --all", code, stderr)
	}
	for _, want := range []string{"vet45", "pos"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want %s set", stdout, want)
		}
	}
	if !strings.Contains(stderr, "deploy") || !strings.Contains(stderr, "unknown-here") {
		t.Errorf("stderr = %q, want deploy and unknown-here reported", stderr)
	}
	if got := configOf(t, b); got != "staging" {
		t.Errorf("vet45 runs %q, want staging", got)
	}
	if got := configOf(t, b, "-p", "pos"); got != "staging" {
		t.Errorf("pos runs %q, want staging", got)
	}
}

func TestRunWithoutNamePicksACommandInline(t *testing.T) {
	b := withDev(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\ncommands:\n"+
		"  first:\n    run: "+yamlQuote(helperLine("args", "first ran"))+"\n    description: The first one\n"+
		"  second: "+yamlQuote(helperLine("args", "second ran"))+"\n")
	code, stdout, stderr := b.runWith(t, &typist{keys: "j\r"}, "run")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if stdout != "second ran\n" {
		t.Errorf("stdout = %q, want only the chosen command's output", stdout)
	}
	if !strings.Contains(stderr, "The first one") {
		t.Errorf("stderr = %q, want the picker drawn there with descriptions", stderr)
	}
	if strings.Contains(stderr, "\x1b[?1049h") {
		t.Errorf("the picker switched to the alternate screen")
	}

	code, stdout, _ = b.runWith(t, &typist{keys: "\x1b"}, "run")
	if code == 0 || stdout != "" {
		t.Errorf("esc: exit %d, stdout %q; want cancelled, nothing run", code, stdout)
	}
}

func TestRunPickerLooksLikeABubblesList(t *testing.T) {
	b := withDev(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\ncommands:\n"+
		"  build: "+yamlQuote(helperLine("args", "build ran"))+"\n"+
		"  serve:\n    run: "+yamlQuote(helperLine("args", "serve ran"))+"\n    description: Serve the app\n")
	code, _, stderr := b.runWith(t, &typist{keys: "\x1b"}, "run")
	if code != 130 {
		t.Fatalf("esc: exit %d, want 130", code)
	}
	plain := ansi.Strip(stderr)
	for _, want := range []string{"Run with dev", "2 commands", "build", "serve", "Serve the app", "/ filter", "q quit"} {
		if !strings.Contains(plain, want) {
			t.Errorf("the picker never showed %q:\n%s", want, plain)
		}
	}
}

func TestRunPickerFiltersByNameAndDescription(t *testing.T) {
	b := withDev(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\ncommands:\n"+
		"  build: "+yamlQuote(helperLine("args", "build ran"))+"\n"+
		"  serve:\n    run: "+yamlQuote(helperLine("args", "serve ran"))+"\n    description: Start the web app\n")
	// "web" is only in serve's description: filter, accept, run.
	code, stdout, stderr := b.runWith(t, &typist{keys: "/web\r\r"}, "run")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if stdout != "serve ran\n" {
		t.Errorf("stdout = %q, want serve picked by its description", stdout)
	}
}

func TestRunPickerFilterIsNotFuzzy(t *testing.T) {
	b := withDev(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\ncommands:\n"+
		"  debug:\n    run: "+yamlQuote(helperLine("args", "debug ran"))+"\n    description: Run the app\n"+
		"  deploy: "+yamlQuote(helperLine("args", "deploy ran"))+"\n")
	// d-e-p is in "debug Run the app" too, but not as one piece.
	code, stdout, stderr := b.runWith(t, &typist{keys: "/dep\r\r"}, "run")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if stdout != "deploy ran\n" {
		t.Errorf("stdout = %q, want deploy, the only command holding dep", stdout)
	}
	if !strings.Contains(ansi.Strip(stderr), "1 filtered") {
		t.Errorf("want one command kept:\n%s", ansi.Strip(stderr))
	}
}

func TestRunPickerWillNotPickACommandRunWouldRefuse(t *testing.T) {
	b := withDev(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\ncommands:\n"+
		"  deploy:\n    run: "+yamlQuote(helperLine("args", "deploy ran"))+"\n    environments: [prd]\n"+
		"  serve: "+yamlQuote(helperLine("args", "serve ran"))+"\n")
	// enter on deploy says why and stays; then serve.
	code, stdout, stderr := b.runWith(t, &typist{keys: "\rj\r"}, "run")
	if code != 0 {
		t.Fatalf("exit %d, stderr %q", code, stderr)
	}
	if stdout != "serve ran\n" {
		t.Errorf("stdout = %q, want only serve run", stdout)
	}
	if !strings.Contains(ansi.Strip(stderr), "⊘ runs only in prd") {
		t.Errorf("the picker never said why deploy cannot run:\n%s", ansi.Strip(stderr))
	}
}

func TestRunWithoutNameOrCommandsSaysWhatToDo(t *testing.T) {
	b := withDev(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\n")
	code, _, stderr := b.run(t, "run")
	if code == 0 || !strings.Contains(stderr, "kith run -- <cmd>") {
		t.Errorf("exit %d, stderr %q", code, stderr)
	}
}

// typist types keys one at a time, pausing first so the picker is drawn.
// The TUI's reader and a child of run may read it at once.
type typist struct {
	mu   sync.Mutex
	keys string
}

func (r *typist) Read(p []byte) (int, error) {
	time.Sleep(50 * time.Millisecond)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.keys == "" {
		return 0, io.EOF
	}
	n := copy(p, r.keys[:1])
	r.keys = r.keys[n:]
	return n, nil
}
