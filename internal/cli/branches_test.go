package cli_test

import (
	"encoding/json"
	"strings"
	"testing"
)

// withDev returns a founded box with Environment dev holding A=1 and B=2.
func withDev(t *testing.T) *box {
	t.Helper()
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "1")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "B", "2")
	return b
}

func (b *box) get(t *testing.T, config, key string) string {
	t.Helper()
	return b.mustRun(t, "", "secrets", "get", "-c", config, key)
}

func TestBranchConfigInheritsAndOverridesPerKey(t *testing.T) {
	b := withDev(t)
	out := b.mustRun(t, "", "configs", "create", "dev_alice")
	for _, want := range []string{"config:      dev_alice\n", "inherits:    dev\n", "grants:      alices-macbook\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("configs create stdout = %q, want %q", out, want)
		}
	}
	b.mustRun(t, "", "secrets", "set", "-c", "dev_alice", "A", "mine")
	if got := b.get(t, "dev_alice", "A"); got != "mine" {
		t.Errorf("dev_alice A = %q, want the override", got)
	}
	if got := b.get(t, "dev_alice", "B"); got != "2" {
		t.Errorf("dev_alice B = %q, want 2 inherited from dev", got)
	}
	if got := b.get(t, "dev", "A"); got != "1" {
		t.Errorf("dev A = %q; the branch's override leaked into its root", got)
	}

	b.mustRun(t, "", "secrets", "unset", "-c", "dev_alice", "A")
	if got := b.get(t, "dev_alice", "A"); got != "1" {
		t.Errorf("dev_alice A after unset = %q, want dev's 1 again", got)
	}

	b.mustRun(t, "", "secrets", "set", "-c", "dev", "C", "root")
	b.mustRun(t, "", "secrets", "set", "-c", "dev_alice", "C", "branch")
	b.mustRun(t, "", "secrets", "unset", "-c", "dev", "C")
	if got := b.get(t, "dev_alice", "C"); got != "branch" {
		t.Errorf("dev_alice C after root unset = %q, want the override kept", got)
	}
	if code, _, _ := b.run(t, "secrets", "get", "-c", "dev", "C"); code == 0 {
		t.Errorf("dev C still set after unset")
	}
}

func TestBranchConfigNameAndRoot(t *testing.T) {
	b := withDev(t)
	cases := map[string]string{
		"devalice":  "invalid branch config name",
		"dev_":      "invalid branch config name",
		"dev_Alice": "invalid branch config name",
		"prod_x":    `root config "prod"`,
	}
	for name, want := range cases {
		if code, _, stderr := b.run(t, "configs", "create", name); code == 0 || !strings.Contains(stderr, want) {
			t.Errorf("create %s: exit %d, stderr %q; want %q", name, code, stderr, want)
		}
	}
	b.mustRun(t, "", "configs", "create", "dev_alice")
	if code, _, stderr := b.run(t, "configs", "create", "dev_alice"); code == 0 || !strings.Contains(stderr, "already exists") {
		t.Errorf("create twice: exit %d, stderr %q", code, stderr)
	}
	if code, _, stderr := b.run(t, "configs", "create", "dev_alice_x"); code != 0 {
		t.Errorf("suffix with underscore: exit %d, stderr %q", code, stderr)
	}

	out := b.mustRun(t, "", "configs", "list")
	if !hasRow(out, "dev_alice", "dev", "dev", "1") {
		t.Errorf("configs list = %q, want dev_alice inheriting dev", out)
	}
	var cfgs []map[string]any
	if err := json.Unmarshal([]byte(b.mustRun(t, "", "configs", "list", "--json")), &cfgs); err != nil {
		t.Fatal(err)
	}
	if len(cfgs) != 3 || cfgs[1]["name"] != "dev_alice" || cfgs[1]["inherits"] != "dev" || cfgs[1]["environment"] != "dev" {
		t.Errorf("--json = %v", cfgs)
	}
}

// hasRow reports whether out has a line whose fields start with want.
func hasRow(out string, want ...string) bool {
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) >= len(want) && strings.Join(f[:len(want)], " ") == strings.Join(want, " ") {
			return true
		}
	}
	return false
}

func TestNonAdminCannotCreateBranchConfig(t *testing.T) {
	alice := withDev(t)
	bob := newBox(t, "bobs-laptop")
	admit(t, alice, bob, "bob", false)
	if code, _, stderr := bob.run(t, "configs", "create", "dev_bob"); code == 0 || !strings.Contains(stderr, "Admin") {
		t.Errorf("exit %d, stderr %q; want an Admin-only error", code, stderr)
	}
}

func TestSecretsListShowsWhereEachValueComesFrom(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "configs", "create", "dev_alice")
	b.mustRun(t, "", "secrets", "set", "-c", "dev_alice", "A", "mine")
	b.mustRun(t, "", "secrets", "set", "-c", "dev_alice", "R", "x${B}")

	out := b.mustRun(t, "", "secrets", "-c", "dev_alice", "--reveal")
	for _, want := range [][]string{{"A", "mine", "override"}, {"B", "2", "↳", "dev"}, {"R", "x${B}", "ref"}} {
		if !hasRow(out, want...) {
			t.Errorf("secrets = %q, want a row %v", out, want)
		}
	}
	var got []map[string]any
	if err := json.Unmarshal([]byte(b.mustRun(t, "", "secrets", "-c", "dev_alice", "--json")), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 3 || got[0]["source"] != "override" || got[1]["source"] != "↳ dev" || got[2]["source"] != "ref" {
		t.Errorf("--json = %v", got)
	}
}

func TestSecretsGetResolvesReferences(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "environments", "create", "staging")
	b.mustRun(t, "", "secrets", "set", "-c", "staging", "NAME", "stg")
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "URL", "db://${A}/${staging.NAME}/${vet45.staging.NAME}")
	if got := b.get(t, "dev", "URL"); got != "db://1/stg/stg" {
		t.Errorf("get URL = %q", got)
	}

	// A reference in the root sees the branch's override.
	b.mustRun(t, "", "configs", "create", "dev_alice")
	b.mustRun(t, "", "secrets", "set", "-c", "dev_alice", "A", "9")
	if got := b.get(t, "dev_alice", "URL"); got != "db://9/stg/stg" {
		t.Errorf("get URL in dev_alice = %q", got)
	}

	b.mustRun(t, "", "secrets", "set", "-c", "dev", "LOOP", "${staging.BACK}")
	b.mustRun(t, "", "secrets", "set", "-c", "staging", "BACK", "${dev.LOOP}")
	if code, _, stderr := b.run(t, "secrets", "get", "-c", "dev", "LOOP"); code == 0 || !strings.Contains(stderr, "cycle") {
		t.Errorf("cycle: exit %d, stderr %q", code, stderr)
	}
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "BAD", "${nope.X}")
	if code, _, stderr := b.run(t, "secrets", "get", "-c", "dev", "BAD"); code == 0 || !strings.Contains(stderr, `"nope"`) {
		t.Errorf("unknown config: exit %d, stderr %q", code, stderr)
	}
}

func TestReferenceAcrossProjects(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "alice\n", "projects", "create", "shared", "--environments", "prod")
	b.mustRun(t, "", "secrets", "set", "-p", "shared", "-c", "prod", "TOKEN", "t0k")
	b.mustRun(t, "", "secrets", "set", "-p", "vet45", "-c", "dev", "T", "${shared.prod.TOKEN}")
	if got := b.mustRun(t, "", "secrets", "get", "-p", "vet45", "-c", "dev", "T"); got != "t0k" {
		t.Errorf("get T = %q", got)
	}
}

func TestGrantDoesNotExtendToReferencedConfigs(t *testing.T) {
	alice := founded(t)
	bob := newBox(t, "bobs-laptop")
	admit(t, alice, bob, "bob", false)
	alice.mustRun(t, "", "environments", "create", "staging")
	alice.mustRun(t, "", "secrets", "set", "-c", "staging", "S", "s3cret")
	alice.mustRun(t, "", "environments", "create", "dev", "--grant", "alices-macbook", "--grant", "bobs-laptop")
	alice.mustRun(t, "", "secrets", "set", "-c", "dev", "X", "${staging.S}")
	if got := alice.get(t, "dev", "X"); got != "s3cret" {
		t.Fatalf("alice reads %q", got)
	}

	syncStore(t, alice, bob)
	code, _, stderr := bob.run(t, "secrets", "get", "-c", "dev", "X")
	if code == 0 || !strings.Contains(stderr, `"staging"`) || !strings.Contains(stderr, "no Grant") {
		t.Errorf("bob: exit %d, stderr %q; want an error naming staging", code, stderr)
	}
	if out := bob.mustRun(t, "", "secrets", "-c", "dev", "--reveal"); !strings.Contains(out, "${staging.S}") {
		t.Errorf("bob's list = %q, want the raw reference", out)
	}
}

func TestBranchGrantReadsTheRootButDoesNotWriteIt(t *testing.T) {
	alice := withDev(t)
	bob := newBox(t, "bobs-laptop")
	admit(t, alice, bob, "bob", false)
	alice.mustRun(t, "", "configs", "create", "dev_bob", "--grant", "bobs-laptop")
	syncStore(t, alice, bob)

	// dev's data key is wrapped for bob once a machine holding dev syncs;
	// until then he is told so, not that he lacks a Grant.
	code, _, stderr := bob.run(t, "secrets", "get", "-c", "dev_bob", "A")
	if code == 0 || !strings.Contains(stderr, `"dev"`) || !strings.Contains(stderr, "not been wrapped") {
		t.Errorf("bob reads dev_bob: exit %d, stderr %q", code, stderr)
	}
	if code, _, stderr := bob.run(t, "secrets", "set", "-c", "dev", "A", "x"); code == 0 || !strings.Contains(stderr, "no Grant") {
		t.Errorf("bob writes dev: exit %d, stderr %q", code, stderr)
	}
}

func TestProjectsLogShowsBranchConfig(t *testing.T) {
	b := withDev(t)
	b.mustRun(t, "", "configs", "create", "dev_alice")
	out := b.mustRun(t, "", "projects", "log")
	if first := strings.SplitN(out, "\n", 2)[0]; !strings.HasSuffix(first, "create config dev_alice inheriting dev; grant dev_alice to alices-macbook") {
		t.Errorf("newest log line = %q", first)
	}
	var got []struct {
		Ops []map[string]any `json:"ops"`
	}
	if err := json.Unmarshal([]byte(b.mustRun(t, "", "projects", "log", "--json")), &got); err != nil {
		t.Fatal(err)
	}
	op := got[0].Ops[0]
	if op["op"] != "create_branch" || op["config"] != "dev_alice" || op["environment"] != "dev" || op["inherits"] != "dev" ||
		len(op["config_id"].(string)) != 32 || len(op["root_id"].(string)) != 32 {
		t.Errorf("op = %v", op)
	}
}
