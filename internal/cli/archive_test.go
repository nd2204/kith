package cli_test

import (
	"encoding/json"
	"maps"
	"strings"
	"testing"
)

// withStaging returns a founded box with Environments dev and staging, each
// holding A=1.
func withStaging(t *testing.T) *box {
	t.Helper()
	b := withDev(t)
	b.mustRun(t, "", "environments", "create", "staging")
	b.mustRun(t, "", "secrets", "set", "-c", "staging", "A", "1")
	return b
}

func TestArchivedConfigRefusesUseButStillReads(t *testing.T) {
	b := withStaging(t)
	b.mustRun(t, "", "configs", "archive", "staging")

	refused := map[string][]string{
		"run":              append([]string{"run", "-c", "staging", "--"}, helperArgs("env")...),
		"use":              {"use", "staging"},
		"secrets set":      {"secrets", "set", "-c", "staging", "B", "2"},
		"secrets unset":    {"secrets", "unset", "-c", "staging", "A"},
		"secrets download": {"secrets", "download", "-c", "staging"},
	}
	for name, args := range refused {
		code, stdout, stderr := b.run(t, args...)
		if code == 0 || !strings.Contains(stderr, `config "staging" is archived`) ||
			!strings.Contains(stderr, "kith configs unarchive staging") {
			t.Errorf("%s: exit %d, stderr %q; want a refusal naming the unarchive command", name, code, stderr)
		}
		if stdout != "" {
			t.Errorf("%s: stdout = %q, want empty", name, stdout)
		}
	}
	code, _, stderr := b.runIn(t, "B=2\n", "secrets", "upload", "-c", "staging", "--format", "env", "-")
	if code == 0 || !strings.Contains(stderr, "is archived") {
		t.Errorf("upload: exit %d, stderr %q; want a refusal", code, stderr)
	}

	if got := b.get(t, "staging", "A"); got != "1" {
		t.Errorf("secrets get on archived staging = %q, want 1", got)
	}
	b.mustRun(t, "", "secrets", "-c", "staging")
	if got := b.get(t, "dev", "A"); got != "1" {
		t.Errorf("dev A = %q; archiving staging touched dev", got)
	}

	b.mustRun(t, "", "configs", "unarchive", "staging")
	b.mustRun(t, "", "secrets", "set", "-c", "staging", "B", "2")
	b.mustRun(t, "", "use", "staging")
}

// listed returns the NAME and STATUS columns of `configs list` args.
func listed(t *testing.T, b *box, args ...string) map[string]string {
	t.Helper()
	out := b.mustRun(t, "", append([]string{"configs", "list", "--json"}, args...)...)
	var cs []struct {
		Name   string   `json:"name"`
		Status []string `json:"status"`
	}
	if err := json.Unmarshal([]byte(out), &cs); err != nil {
		t.Fatalf("configs list --json: %v\n%s", err, out)
	}
	got := map[string]string{}
	for _, c := range cs {
		got[c.Name] = strings.Join(c.Status, ",")
	}
	return got
}

func TestArchivingARootTakesItsBranchesAndListHidesThem(t *testing.T) {
	b := withStaging(t)
	b.mustRun(t, "", "configs", "create", "dev_alice")
	b.mustRun(t, "", "configs", "create", "dev_bob")
	b.mustRun(t, "", "configs", "archive", "dev_bob")
	out := b.mustRun(t, "", "configs", "archive", "dev")
	if out != "archived config dev\narchived config dev_alice\n" {
		t.Errorf("archive dev stdout = %q", out)
	}

	if got := listed(t, b); !maps.Equal(got, map[string]string{"staging": ""}) {
		t.Errorf("configs list = %v, want only staging", got)
	}
	want := map[string]string{"dev": "archived", "dev_alice": "archived", "dev_bob": "archived", "staging": ""}
	if got := listed(t, b, "--archived"); !maps.Equal(got, want) {
		t.Errorf("configs list --archived = %v, want %v", got, want)
	}
	text := b.mustRun(t, "", "configs", "list", "--archived")
	if !strings.Contains(text, "dev_alice") || !strings.Contains(text, "archived") {
		t.Errorf("configs list --archived text = %q", text)
	}

	code, _, stderr := b.run(t, "run", "-c", "dev_alice", "--", "true")
	if code == 0 || !strings.Contains(stderr, "`kith configs unarchive dev`") {
		t.Errorf("run on a branch of an archived root: exit %d, stderr %q; want the root's unarchive", code, stderr)
	}
	if code, _, stderr := b.run(t, "configs", "unarchive", "dev_alice"); code == 0 || !strings.Contains(stderr, `root "dev" is archived`) {
		t.Errorf("unarchive a branch of an archived root: exit %d, stderr %q", code, stderr)
	}
	if code, _, stderr := b.run(t, "configs", "create", "dev_carol"); code == 0 || !strings.Contains(stderr, "kith configs unarchive dev") {
		t.Errorf("branch of an archived root: exit %d, stderr %q", code, stderr)
	}

	if out := b.mustRun(t, "", "configs", "unarchive", "dev"); out != "unarchived config dev\nunarchived config dev_alice\n" {
		t.Errorf("unarchive dev stdout = %q", out)
	}
	if got := listed(t, b); !maps.Equal(got, map[string]string{"dev": "", "dev_alice": "", "staging": ""}) {
		t.Errorf("configs list after unarchive = %v; dev_bob was archived on its own", got)
	}
}

func TestArchivingTheProjectArchivesEveryConfig(t *testing.T) {
	b := withStaging(t)
	b.mustRun(t, "", "configs", "archive", "staging")
	if out := b.mustRun(t, "", "projects", "archive", "vet45"); out != "archived project vet45\narchived config dev\n" {
		t.Errorf("projects archive stdout = %q", out)
	}
	if code, _, stderr := b.run(t, "secrets", "set", "-c", "dev", "B", "2"); code == 0 || !strings.Contains(stderr, "`kith projects unarchive vet45`") {
		t.Errorf("set in an archived project: exit %d, stderr %q", code, stderr)
	}
	if code, _, stderr := b.run(t, "environments", "create", "prod"); code == 0 || !strings.Contains(stderr, "`kith projects unarchive vet45`") {
		t.Errorf("environment in an archived project: exit %d, stderr %q", code, stderr)
	}
	if code, _, stderr := b.run(t, "configs", "unarchive", "dev"); code == 0 || !strings.Contains(stderr, "kith projects unarchive vet45") {
		t.Errorf("unarchive a config of an archived project: exit %d, stderr %q", code, stderr)
	}
	if got := b.get(t, "dev", "A"); got != "1" {
		t.Errorf("secrets get in an archived project = %q, want 1", got)
	}

	if out := b.mustRun(t, "", "projects", "unarchive", "vet45"); out != "unarchived project vet45\nunarchived config dev\n" {
		t.Errorf("projects unarchive stdout = %q; staging was archived on its own", out)
	}
	b.mustRun(t, "", "environments", "create", "prod")
	log := b.mustRun(t, "", "projects", "log")
	for _, want := range []string{"archive config staging", "archive project", "unarchive project"} {
		if !strings.Contains(log, want) {
			t.Errorf("projects log lacks %q:\n%s", want, log)
		}
	}
}

func TestNonAdminCannotArchive(t *testing.T) {
	alice := withStaging(t)
	bob := newBox(t, "bobs-laptop")
	admit(t, alice, bob, "bob", false)
	for _, args := range [][]string{
		{"configs", "archive", "staging"},
		{"projects", "archive", "vet45"},
	} {
		if code, _, stderr := bob.run(t, args...); code == 0 || !strings.Contains(stderr, "only an Admin") {
			t.Errorf("%v: exit %d, stderr %q; want an Admin-only error", args, code, stderr)
		}
	}
	alice.mustRun(t, "", "configs", "archive", "staging")
	syncStore(t, alice, bob)
	if code, _, stderr := bob.run(t, "configs", "unarchive", "staging"); code == 0 || !strings.Contains(stderr, "only an Admin") {
		t.Errorf("unarchive: exit %d, stderr %q; want an Admin-only error", code, stderr)
	}
}

func TestTheOnlyConfigLeftUnarchivedIsTheDefault(t *testing.T) {
	b := withStaging(t)
	b.mustRun(t, "", "secrets", "set", "-c", "staging", "A", "staging")
	b.mustRun(t, "", "configs", "archive", "dev")
	if got := b.mustRun(t, "", "secrets", "get", "A"); got != "staging" {
		t.Errorf("secrets get without -c = %q, want staging's value", got)
	}
	b.mustRun(t, "", "configs", "archive", "staging")
	if code, _, stderr := b.run(t, "secrets", "get", "A"); code == 0 || !strings.Contains(stderr, "--archived") {
		t.Errorf("every config archived: exit %d, stderr %q", code, stderr)
	}
}
