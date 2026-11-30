package cli_test

import (
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// mountHelper prints what the child of `run` finds at $KITH_MOUNT: the path,
// whether it is a regular file and its permissions, then its contents.
func mountHelper() int {
	p := os.Getenv("KITH_MOUNT")
	fi, err := os.Stat(p)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	data, err := os.ReadFile(p)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	fmt.Println(p)
	fmt.Printf("%v %o\n", fi.Mode().IsRegular(), fi.Mode().Perm())
	os.Stdout.Write(data)
	return 0
}

// mounted is what mountHelper saw.
type mounted struct {
	path, mode, body string
}

func runMounted(t *testing.T, b *box, args ...string) mounted {
	t.Helper()
	out := b.mustRun(t, "", args...)
	parts := strings.SplitN(out, "\n", 3)
	if len(parts) < 3 {
		t.Fatalf("mount helper printed %q", out)
	}
	return mounted{path: parts[0], mode: parts[1], body: parts[2]}
}

func TestRunMountJSONHoldsWhatTheEnvironmentGets(t *testing.T) {
	b := withDev(t)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\n")
	m := runMounted(t, b, append([]string{"run", "--mount", "json", "--"}, helperArgs("mount")...)...)

	var got map[string]string
	if err := json.Unmarshal([]byte(m.body), &got); err != nil {
		t.Fatalf("mount is not a flat JSON object of strings: %v\n%s", err, m.body)
	}
	want := map[string]string{
		"A": "1", "B": "2",
		"KITH_PROJECT": "vet45", "KITH_CONFIG": "dev", "KITH_ENVIRONMENT": "dev",
		"KITH_MOUNT": m.path,
	}
	if !maps.Equal(got, want) {
		t.Errorf("mount = %v, want %v", got, want)
	}
	if filepath.Dir(m.path) != b.mountDir || filepath.Ext(m.path) != ".json" {
		t.Errorf("mount at %q, want a .json file in %q", m.path, b.mountDir)
	}
	if !strings.Contains(filepath.Base(m.path), strconv.Itoa(os.Getpid())) {
		t.Errorf("mount name %q lacks the pid of kith run (%d)", filepath.Base(m.path), os.Getpid())
	}
	if !strings.HasPrefix(m.mode, "true ") {
		t.Errorf("mount is not a regular file: %q", m.mode)
	}
	if runtime.GOOS != "windows" {
		if m.mode != "true 600" {
			t.Errorf("mount mode = %q, want 0600", m.mode)
		}
		if fi, err := os.Stat(b.mountDir); err != nil || fi.Mode().Perm() != 0o700 {
			t.Errorf("mount dir: %v, %v; want 0700", fi.Mode(), err)
		}
	}
	if _, err := os.Stat(m.path); !os.IsNotExist(err) {
		t.Errorf("mount still there after the command ended: %v", err)
	}
}

func TestRunMountFieldOfANamedCommand(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "secrets", "set", "QUOTED", `say "hi"`)
	writeSetup(t, b.dir, "version: 1\nproject: vet45\nconfig: dev\ncommands:\n"+
		"  debug:\n    run: "+yamlQuote(helperLine("mount"))+"\n    mount: env\n")
	m := runMounted(t, b, "run", "debug")
	if filepath.Ext(m.path) != ".env" {
		t.Errorf("mount at %q, want a .env file", m.path)
	}
	for _, want := range []string{`A="1"` + "\n", `QUOTED="say \"hi\""` + "\n", `KITH_MOUNT="` + strings.ReplaceAll(m.path, `\`, `\\`) + `"` + "\n"} {
		if !strings.Contains(m.body, want) {
			t.Errorf("env mount lacks %q:\n%s", want, m.body)
		}
	}
	if m := runMounted(t, b, "run", "--mount", "json", "debug"); filepath.Ext(m.path) != ".json" {
		t.Errorf("--mount json on a `mount: env` command wrote %q", m.path)
	}
}

func TestRunMountHasNoDefaultFormat(t *testing.T) {
	for _, tc := range []struct {
		name, setup string
		args        []string
	}{
		{"empty field", "  bare:\n    run: " + yamlQuote(helperLine("args", "ran")) + "\n    mount:\n", []string{"run", "bare"}},
		{"unknown field value", "  odd:\n    run: " + yamlQuote(helperLine("args", "ran")) + "\n    mount: yaml\n", []string{"run", "odd"}},
		{"flag without value", "", []string{"run", "--mount"}},
		{"empty flag", "", append([]string{"run", "--mount", "", "--"}, helperArgs("args", "ran")...)},
		{"unknown flag value", "", append([]string{"run", "--mount", "yaml", "--"}, helperArgs("args", "ran")...)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := withDev(t)
			body := "version: 1\nproject: vet45\n"
			if tc.setup != "" {
				body += "commands:\n" + tc.setup
			}
			writeSetup(t, b.dir, body)
			code, stdout, stderr := b.run(t, tc.args...)
			if code == 0 || stdout != "" || !strings.Contains(stderr, "mount") {
				t.Errorf("exit %d, stdout %q, stderr %q; want a refusal naming the mount", code, stdout, stderr)
			}
			if entries, _ := os.ReadDir(b.mountDir); len(entries) != 0 {
				t.Errorf("the refused run left %d files in the mount dir", len(entries))
			}
		})
	}
}

func TestRunMountIsRemovedWhenTheCommandFails(t *testing.T) {
	b := withDev(t)
	code, _, stderr := b.run(t, append([]string{"run", "--mount", "env", "--"}, helperArgs("exit", "3")...)...)
	if code != 3 {
		t.Fatalf("exit %d, stderr %q; want the child's 3", code, stderr)
	}
	if entries, err := os.ReadDir(b.mountDir); err != nil || len(entries) != 0 {
		t.Errorf("mount dir after a failed command: %v, %v; want it empty", entries, err)
	}
}
