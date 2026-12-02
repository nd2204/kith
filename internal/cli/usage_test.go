package cli_test

import (
	"strings"
	"testing"
)

// misused runs kith with a command line it should reject before running
// anything, and returns what it printed on stderr.
func misused(t *testing.T, args ...string) string {
	t.Helper()
	code, stdout, stderr := newBox(t, "host").run(t, args...)
	if code != 2 {
		t.Fatalf("kith %s: exit code = %d, want 2; stderr = %q", strings.Join(args, " "), code, stderr)
	}
	if stdout != "" {
		t.Errorf("kith %s: stdout = %q, want empty", strings.Join(args, " "), stdout)
	}
	return stderr
}

func TestMissingArgumentPrintsUsage(t *testing.T) {
	stderr := misused(t, "secrets", "get")
	for _, want := range []string{
		"kith: secrets get: missing <KEY>\n",
		"Usage:\n  kith secrets get <KEY> [flags]\n",
		"Run 'kith secrets get --help' for more.\n",
	} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr lacks %q:\n%s", want, stderr)
		}
	}
	if !strings.HasPrefix(stderr, "kith: secrets get: missing <KEY>\n") {
		t.Errorf("stderr does not start with the error:\n%s", stderr)
	}
}

func TestExtraArgumentPrintsUsage(t *testing.T) {
	stderr := misused(t, "secrets", "get", "A", "B")
	if !strings.HasPrefix(stderr, "kith: secrets get: unexpected argument \"B\"\nUsage:\n  kith secrets get <KEY> [flags]\n") {
		t.Errorf("stderr:\n%s", stderr)
	}
}

func TestBadFlagPrintsUsage(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"secrets", "get", "A", "--frob"}, "kith: secrets get: unknown flag --frob\n"},
		{[]string{"secrets", "get", "A", "-z"}, "kith: secrets get: unknown flag -z\n"},
		{[]string{"secrets", "resolve", "A", "--pick", "abc"}, "kith: secrets resolve: invalid value \"abc\" for --pick: want int\n"},
		{[]string{"secrets", "resolve", "A", "--pick"}, "kith: secrets resolve: --pick needs a value\n"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			stderr := misused(t, tc.args...)
			if !strings.HasPrefix(stderr, tc.want+"Usage:\n") {
				t.Errorf("stderr:\n%s", stderr)
			}
		})
	}
}

func TestUnknownCommandPrintsUsage(t *testing.T) {
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"nope"}, "kith: unknown command \"nope\"\nUsage:\n  kith [flags]\n  kith [command]\n"},
		{[]string{"scerets"}, "kith: unknown command \"scerets\"; did you mean \"secrets\"?\n"},
		{[]string{"secrets", "frob"}, "kith: secrets: unknown command \"frob\"\nUsage:\n  kith secrets [flags]\n  kith secrets [command]\n"},
		{[]string{"projects", "frob"}, "kith: projects: unknown command \"frob\"\nUsage:\n  kith projects [command]\n"},
		{[]string{"agent", "frob"}, "kith: agent: unknown command \"frob\"\n"},
	} {
		t.Run(strings.Join(tc.args, " "), func(t *testing.T) {
			stderr := misused(t, tc.args...)
			if !strings.HasPrefix(stderr, tc.want) {
				t.Errorf("stderr:\n%s", stderr)
			}
			if !strings.Contains(stderr, "Commands:\n") {
				t.Errorf("stderr lists no commands:\n%s", stderr)
			}
		})
	}
}

func TestFailureOfTheCommandItselfPrintsNoUsage(t *testing.T) {
	b := withDev(t)
	for _, args := range [][]string{
		{"secrets", "get", "-c", "dev", "bad key"},
		{"secrets", "get", "-c", "nope", "A"},
	} {
		code, _, stderr := b.run(t, args...)
		if code != 1 {
			t.Errorf("kith %s: exit code = %d, want 1", strings.Join(args, " "), code)
		}
		if !strings.HasPrefix(stderr, "kith: ") || strings.Contains(stderr, "Usage:") {
			t.Errorf("kith %s: stderr = %q, want the error alone", strings.Join(args, " "), stderr)
		}
	}
}

func TestCommandsThatTakeNoArgumentsStillRun(t *testing.T) {
	b := withDev(t)
	code, stdout, stderr := b.run(t, "projects")
	if code != 0 || !strings.Contains(stdout, "Usage:") || stderr != "" {
		t.Errorf("kith projects: exit code = %d, stdout = %q, stderr = %q; want help on stdout", code, stdout, stderr)
	}
	code, stdout, stderr = b.run(t, "projects", "frob", "--help")
	if code != 0 || !strings.Contains(stdout, "Usage:") {
		t.Errorf("kith projects frob --help: exit code = %d, stderr = %q; want help", code, stderr)
	}
	code, stdout, stderr = b.run(t, "secrets", "-c", "dev")
	if code != 0 || !strings.Contains(stdout, "A") || !strings.Contains(stdout, "B") {
		t.Errorf("kith secrets: exit code = %d, stdout = %q, stderr = %q; want the keys", code, stdout, stderr)
	}
}

func TestArgumentsCobraChecksAreMisuseToo(t *testing.T) {
	// The completion commands are cobra's own, with cobra's validators.
	stderr := misused(t, "completion", "bash", "x")
	if !strings.HasPrefix(stderr, "kith: completion bash: ") || !strings.Contains(stderr, "Usage:\n  kith completion bash") {
		t.Errorf("stderr:\n%s", stderr)
	}
}

// pflag takes the first `quoted` word of a flag's usage as the name of its
// value, so a quoted command in the text would show up as the value name.
func TestFlagValueNamesAreWords(t *testing.T) {
	b := withDev(t)
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"secrets", "get", "--help"}, "-c, --config string "},
		{[]string{"secrets", "resolve", "--help"}, "--pick n "},
		{[]string{"secrets", "set", "--help"}, "--from-file file "},
	} {
		code, stdout, stderr := b.run(t, c.args...)
		if code != 0 || !strings.Contains(stdout, c.want) {
			t.Errorf("kith %s: exit code = %d, stderr = %q; want %q in:\n%s", strings.Join(c.args, " "), code, stderr, c.want, stdout)
		}
	}
}
