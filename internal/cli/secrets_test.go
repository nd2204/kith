package cli_test

import (
	"encoding/json"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/hlc"
	"github.com/nd2204/kith/internal/machine"
	"github.com/nd2204/kith/internal/project"
	"github.com/nd2204/kith/internal/store"
)

// founded returns a box whose machine founded Project vet45 as alice.
func founded(t *testing.T) *box {
	t.Helper()
	b := newBox(t, "alices-macbook")
	b.mustRun(t, "alice\n", "projects", "create", "vet45")
	return b
}

// admit adds other's Machine to admin's only Project under a new Member,
// signed by admin: a shortcut for invite, join and approve, which
// join_test.go drives for real. Then it copies admin's store to other, as
// a sync would.
func admit(t *testing.T, admin, other *box, member string, isAdmin bool) {
	t.Helper()
	other.mustRun(t, "", "init")
	_, keys, err := machine.Load(admin.dataDir, admin.keyring)
	if err != nil {
		t.Fatal(err)
	}
	m, _, err := machine.Load(other.dataDir, other.keyring)
	if err != nil {
		t.Fatal(err)
	}
	s, err := store.Open(admin.dataDir)
	if err != nil {
		t.Fatal(err)
	}
	ids, err := s.Projects()
	if err != nil || len(ids) != 1 {
		t.Fatalf("projects = %v, %v", ids, err)
	}
	log := s.Log(ids[0], change.ConfigID{})
	cs, err := log.All()
	if err != nil {
		t.Fatal(err)
	}
	st, err := project.Replay(cs)
	if err != nil {
		t.Fatal(err)
	}
	var mid project.MemberID
	copy(mid[:], member)
	c, err := project.Build(project.Draft{
		Project: st.ID, Format: change.MaxFormat, Parents: st.Heads,
		Clock: hlc.Next(time.Now().Add(time.Second), st.Log[len(st.Log)-1].Clock),
		Ops: []project.Op{
			project.AddMember{ID: mid, Name: member, Admin: isAdmin},
			project.AddMachine{Key: m.SigningKey, Recipient: m.Recipient.String(), Name: m.Name, Member: mid},
		},
	}, keys.Signing)
	if err != nil {
		t.Fatal(err)
	}
	if err := log.Put(c); err != nil {
		t.Fatal(err)
	}
	syncStore(t, admin, other)
}

// syncStore copies every Change file in from's store to to's.
func syncStore(t *testing.T, from, to *box) {
	t.Helper()
	src := filepath.Join(from.dataDir, "store", "logs")
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || strings.HasPrefix(d.Name(), ".") {
			return err
		}
		rel, _ := filepath.Rel(src, path)
		dst := filepath.Join(to.dataDir, "store", "logs", rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return err
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o600)
	})
	if err != nil {
		t.Fatal(err)
	}
	os.RemoveAll(filepath.Join(to.dataDir, "store", "cache"))
}

func TestSetThenGetASecretOffline(t *testing.T) {
	b := founded(t)
	out := b.mustRun(t, "", "environments", "create", "dev")
	for _, want := range []string{"environment: dev\n", "grants:      alices-macbook\n"} {
		if !strings.Contains(out, want) {
			t.Errorf("environments create stdout = %q, want %q", out, want)
		}
	}
	b.mustRun(t, "", "secrets", "set", "A", "1")
	if got := b.mustRun(t, "", "secrets", "get", "A"); got != "1" {
		t.Errorf("secrets get A = %q, want 1", got)
	}
}

func TestSecretsSetReadsValueFromStdin(t *testing.T) {
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	b.mustRun(t, "line one\nline two\n", "secrets", "set", "CERT")
	if got := b.mustRun(t, "", "secrets", "get", "CERT"); got != "line one\nline two\n" {
		t.Errorf("secrets get CERT = %q", got)
	}
}

func TestSecretsUnset(t *testing.T) {
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	b.mustRun(t, "", "secrets", "set", "A", "1")
	b.mustRun(t, "", "secrets", "unset", "A")
	code, _, stderr := b.run(t, "secrets", "get", "A")
	if code == 0 || !strings.Contains(stderr, `"A" not found`) {
		t.Errorf("get after unset: exit %d, stderr %q", code, stderr)
	}
}

func TestSecretsAreNotInTheClearOnDisk(t *testing.T) {
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	b.mustRun(t, "", "secrets", "set", "STRIPE_SECRET_KEY", "sk_live_abcdef")
	filepath.WalkDir(b.dataDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, _ := os.ReadFile(path)
		for _, s := range []string{"STRIPE_SECRET_KEY", "sk_live_abcdef"} {
			if strings.Contains(string(data), s) {
				t.Errorf("%s contains %q", path, s)
			}
		}
		return nil
	})
}

func TestSecretsSetRejectsBadValues(t *testing.T) {
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	cases := map[string][]string{
		"NUL":       {"secrets", "set", "A", "a\x00b"},
		"too large": {"secrets", "set", "A", strings.Repeat("x", 64<<10+1)},
		"bad key":   {"secrets", "set", "MY-KEY", "1"},
	}
	for name, args := range cases {
		t.Run(name, func(t *testing.T) {
			if code, _, _ := b.run(t, args...); code == 0 {
				t.Errorf("accepted")
			}
		})
	}
}

func TestEnvironmentSlugMustMatchPattern(t *testing.T) {
	b := founded(t)
	for _, slug := range []string{"Dev", "dev_alice", "-dev"} {
		code, _, stderr := b.run(t, "environments", "create", "--", slug)
		if code == 0 || !strings.Contains(stderr, "[a-z0-9][a-z0-9-]*") {
			t.Errorf("%s: exit %d, stderr %q", slug, code, stderr)
		}
	}
	b.mustRun(t, "", "environments", "create", "dev")
	if code, _, stderr := b.run(t, "environments", "create", "dev"); code == 0 || !strings.Contains(stderr, "already exists") {
		t.Errorf("duplicate: exit %d, stderr %q", code, stderr)
	}
}

func TestProjectsCreateWithEnvironments(t *testing.T) {
	b := newBox(t, "alices-macbook")
	b.mustRun(t, "alice\n", "projects", "create", "vet45", "--environments", "dev,staging,prod")
	b.mustRun(t, "", "secrets", "set", "-c", "prod", "A", "1")
	if got := b.mustRun(t, "", "secrets", "get", "-c", "prod", "A"); got != "1" {
		t.Errorf("get = %q", got)
	}
	out := b.mustRun(t, "", "configs", "list")
	for _, name := range []string{"dev", "staging", "prod"} {
		if !strings.Contains(out, name) {
			t.Errorf("configs list = %q, want %s", out, name)
		}
	}
}

func TestConfigSelection(t *testing.T) {
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	b.mustRun(t, "", "environments", "create", "prod")
	code, _, stderr := b.run(t, "secrets", "set", "A", "1")
	if code == 0 || !strings.Contains(stderr, "-c") || !strings.Contains(stderr, "  prod\n") {
		t.Errorf("no -c with two configs: exit %d, stderr %q", code, stderr)
	}
	b.mustRun(t, "", "secrets", "set", "-c", "dev", "A", "dev-value")
	b.env["KITH_CONFIG"] = "prod"
	b.mustRun(t, "", "secrets", "set", "A", "prod-value")
	if got := b.mustRun(t, "", "secrets", "get", "A"); got != "prod-value" {
		t.Errorf("KITH_CONFIG=prod: get = %q", got)
	}
	if got := b.mustRun(t, "", "secrets", "get", "--config", "dev", "A"); got != "dev-value" {
		t.Errorf("-c beats KITH_CONFIG: get = %q", got)
	}
	if code, _, stderr := b.run(t, "secrets", "-c", "nope"); code == 0 || !strings.Contains(stderr, `unknown config "nope"`) {
		t.Errorf("unknown -c: exit %d, stderr %q", code, stderr)
	}
}

func TestNonAdminCannotCreateEnvironment(t *testing.T) {
	alice := founded(t)
	bob := newBox(t, "bobs-laptop")
	admit(t, alice, bob, "bob", false)
	code, _, stderr := bob.run(t, "environments", "create", "dev")
	if code == 0 || !strings.Contains(stderr, "Admin") {
		t.Errorf("exit %d, stderr %q; want an Admin-only error", code, stderr)
	}
}

func TestGrantCanLeaveOutTheCreator(t *testing.T) {
	alice := founded(t)
	ci := newBox(t, "ci-runner")
	admit(t, alice, ci, "ci", false)
	fp := strings.TrimPrefix(fingerprintLine.FindString(ci.mustRun(t, "", "init")), "fingerprint: ")

	out := alice.mustRun(t, "", "environments", "create", "prod", "--grant", fp[:8])
	if !strings.Contains(out, "grants:      ci-runner\n") {
		t.Errorf("stdout = %q, want only ci-runner granted", out)
	}
	if code, _, stderr := alice.run(t, "secrets", "set", "A", "1"); code == 0 || !strings.Contains(stderr, "no Grant") {
		t.Errorf("creator without Grant sets: exit %d, stderr %q", code, stderr)
	}
	if code, _, stderr := alice.run(t, "secrets"); code == 0 || !strings.Contains(stderr, "no Grant") {
		t.Errorf("creator without Grant lists: exit %d, stderr %q", code, stderr)
	}
	if out := alice.mustRun(t, "", "configs", "list"); !strings.Contains(out, "no grant") {
		t.Errorf("configs list = %q, want status no grant", out)
	}

	syncStore(t, alice, ci)
	ci.mustRun(t, "", "secrets", "set", "A", "1")
	if got := ci.mustRun(t, "", "secrets", "get", "A"); got != "1" {
		t.Errorf("granted machine reads %q", got)
	}
}

func TestGrantNamesMachines(t *testing.T) {
	alice := founded(t)
	bob := newBox(t, "bobs-laptop")
	admit(t, alice, bob, "bob", false)
	out := alice.mustRun(t, "", "environments", "create", "dev", "--grant", "bobs-laptop", "--grant", "alices-macbook")
	if !strings.Contains(out, "grants:      bobs-laptop, alices-macbook\n") {
		t.Errorf("stdout = %q", out)
	}
	for _, ref := range []string{"nobody", "abc"} {
		if code, _, stderr := alice.run(t, "environments", "create", "prod", "--grant", ref); code == 0 || !strings.Contains(stderr, ref) {
			t.Errorf("--grant %s: exit %d, stderr %q", ref, code, stderr)
		}
	}
}

func TestSecretsListMasksValues(t *testing.T) {
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	b.mustRun(t, "", "secrets", "set", "B", "two")
	b.mustRun(t, "", "secrets", "set", "A", "one")

	out := b.mustRun(t, "", "secrets")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 3 || strings.Fields(lines[0])[0] != "KEY" || !strings.Contains(lines[0], "VALUE") ||
		!strings.Contains(lines[0], "SOURCE") || !strings.Contains(lines[0], "FLAGS") {
		t.Fatalf("secrets = %q", out)
	}
	if !strings.HasPrefix(lines[1], "A ") || !strings.HasPrefix(lines[2], "B ") {
		t.Errorf("keys not sorted: %q", out)
	}
	if strings.Contains(out, "one") || strings.Contains(out, "two") {
		t.Errorf("values shown without --reveal: %q", out)
	}
	if out := b.mustRun(t, "", "secrets", "--reveal"); !strings.Contains(out, "one") || !strings.Contains(out, "two") {
		t.Errorf("--reveal = %q", out)
	}

	var got []map[string]any
	if err := json.Unmarshal([]byte(b.mustRun(t, "", "secrets", "--json")), &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0]["key"] != "A" || got[0]["value"] != nil {
		t.Errorf("--json = %v, want keys without values", got)
	}
	if err := json.Unmarshal([]byte(b.mustRun(t, "", "secrets", "--json", "--reveal")), &got); err != nil {
		t.Fatal(err)
	}
	if got[0]["value"] != "one" {
		t.Errorf("--json --reveal = %v", got)
	}
}

func TestConfigsList(t *testing.T) {
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	out := b.mustRun(t, "", "configs", "list")
	lines := strings.Split(strings.TrimSuffix(out, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("configs list = %q", out)
	}
	if got := strings.Fields(lines[0]); strings.Join(got, " ") != "NAME ENVIRONMENT INHERITS GRANTS STATUS" {
		t.Errorf("header = %q", lines[0])
	}
	if got := strings.Fields(lines[1]); len(got) != 4 || got[0] != "dev" || got[1] != "dev" || got[2] != "-" || got[3] != "1" {
		t.Errorf("row = %q", lines[1])
	}

	var cfgs []map[string]any
	if err := json.Unmarshal([]byte(b.mustRun(t, "", "configs", "list", "--json")), &cfgs); err != nil {
		t.Fatal(err)
	}
	if len(cfgs) != 1 || cfgs[0]["name"] != "dev" || cfgs[0]["environment"] != "dev" ||
		cfgs[0]["grants"] != 1.0 || cfgs[0]["granted"] != true {
		t.Errorf("--json = %v", cfgs)
	}
}

func TestProjectsLogShowsEnvironmentAndGrant(t *testing.T) {
	b := founded(t)
	b.mustRun(t, "", "environments", "create", "dev")
	out := b.mustRun(t, "", "projects", "log")
	first := strings.SplitN(out, "\n", 2)[0]
	if !strings.HasSuffix(first, "create environment dev; grant dev to alices-macbook") {
		t.Errorf("newest log line = %q", first)
	}
	var got []struct {
		Ops []map[string]any `json:"ops"`
	}
	if err := json.Unmarshal([]byte(b.mustRun(t, "", "projects", "log", "--json")), &got); err != nil {
		t.Fatal(err)
	}
	ops := got[0].Ops
	if len(ops) != 2 || ops[0]["op"] != "create_environment" || ops[0]["environment"] != "dev" || len(ops[0]["config_id"].(string)) != 32 ||
		ops[1]["op"] != "add_grant" || ops[1]["config"] != "dev" || ops[1]["machine"] != "alices-macbook" || len(ops[1]["fingerprint"].(string)) != 64 {
		t.Errorf("ops = %v", ops)
	}
}
