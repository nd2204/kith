package cli_test

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nd2204/kith/internal/cli"
)

func run(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errb bytes.Buffer
	code = cli.Run(args, cli.BuildInfo{Version: "dev"}, &out, &errb)
	return code, out.String(), errb.String()
}

func TestVersionPrintsDevForManualBuild(t *testing.T) {
	code, stdout, stderr := run(t, "version")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if !strings.HasPrefix(stdout, "kith dev") {
		t.Errorf("stdout = %q, want prefix %q", stdout, "kith dev")
	}
}

func TestVersionPrintsInjectedBuildInfo(t *testing.T) {
	var out, errb bytes.Buffer
	info := cli.BuildInfo{Version: "v1.2.3", Commit: "0123abcd", Date: "2026-11-30T08:00:00Z"}
	code := cli.Run([]string{"version"}, info, &out, &errb)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errb.String())
	}
	want := "kith v1.2.3\ncommit: 0123abcd\nbuilt:  2026-11-30T08:00:00Z\n"
	if got := out.String(); !strings.HasPrefix(got, want) {
		t.Errorf("stdout = %q, want prefix %q", got, want)
	}
}

func TestVersionJSON(t *testing.T) {
	var out, errb bytes.Buffer
	info := cli.BuildInfo{Version: "v1.2.3", Commit: "0123abcd", Date: "2026-11-30T08:00:00Z"}
	code := cli.Run([]string{"version", "--json"}, info, &out, &errb)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errb.String())
	}
	var got map[string]string
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, out.String())
	}
	for k, v := range map[string]string{"version": "v1.2.3", "commit": "0123abcd", "date": "2026-11-30T08:00:00Z"} {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	for _, k := range []string{"go", "os", "arch"} {
		if got[k] == "" {
			t.Errorf("%s missing from %v", k, got)
		}
	}
}

func TestCompletionScriptsGoToStdout(t *testing.T) {
	// Each script contains a marker only that shell's script carries.
	markers := map[string]string{
		"bash":       "complete -o default -F __start_kith kith",
		"zsh":        "#compdef kith",
		"fish":       "complete -c kith",
		"powershell": "Register-ArgumentCompleter",
	}
	for shell, marker := range markers {
		t.Run(shell, func(t *testing.T) {
			code, stdout, stderr := run(t, "completion", shell)
			if code != 0 {
				t.Fatalf("exit code = %d, stderr = %q", code, stderr)
			}
			if !strings.Contains(stdout, marker) {
				t.Errorf("stdout lacks %q", marker)
			}
			if stderr != "" {
				t.Errorf("stderr = %q, want empty", stderr)
			}
		})
	}
}

func TestUnknownCommandFailsOnStderrOnly(t *testing.T) {
	code, stdout, stderr := run(t, "frobnicate")
	if code == 0 {
		t.Fatalf("exit code = 0, want non-zero")
	}
	if stdout != "" {
		t.Errorf("stdout = %q, want empty", stdout)
	}
	if !strings.Contains(stderr, `unknown command "frobnicate"`) {
		t.Errorf("stderr = %q, want unknown command error", stderr)
	}
}
