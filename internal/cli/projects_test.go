package cli_test

import (
	"encoding/json"
	"errors"
	"os"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// mustRun runs kith on b and fails the test unless it exits 0.
func (b *box) mustRun(t *testing.T, stdin string, args ...string) string {
	t.Helper()
	code, stdout, stderr := b.runIn(t, stdin, args...)
	if code != 0 {
		t.Fatalf("kith %s: exit code %d, stderr = %q", strings.Join(args, " "), code, stderr)
	}
	return stdout
}

func TestProjectsCreateOnNewMachineInitsAndAsksForFoundingMember(t *testing.T) {
	b := newBox(t, "alices-macbook")
	b.env["USER"] = "alice"
	code, stdout, stderr := b.runIn(t, "ops\n", "projects", "create", "vet45")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stderr, "Member name [alice]: ") {
		t.Errorf("stderr = %q, want a prompt for the member name defaulting to $USER", stderr)
	}
	if !strings.Contains(stderr, `machine "alices-macbook"`) {
		t.Errorf("stderr = %q, want a note that the machine was initialized", stderr)
	}
	for _, want := range []string{"project:     vet45\n", "member:      ops (admin)\n", "machine:     alices-macbook\n"} {
		if !strings.Contains(stdout, want) {
			t.Errorf("stdout = %q, want %q", stdout, want)
		}
	}
	if !regexp.MustCompile(`(?m)^id:          [0-9a-f]{32}$`).MatchString(stdout) {
		t.Errorf("stdout = %q, want a 128-bit hex id", stdout)
	}
	if _, _, stderr := b.run(t, "init"); !strings.Contains(stderr, "already initialized") {
		t.Errorf("init after create: stderr = %q, want machine already initialized", stderr)
	}
}

func TestProjectsCreateDefaultsFoundingMemberToUser(t *testing.T) {
	b := newBox(t, "alices-macbook")
	b.env["USER"] = "Alice"
	stdout := b.mustRun(t, "\n", "projects", "create", "vet45")
	if !strings.Contains(stdout, "member:      alice (admin)\n") {
		t.Errorf("stdout = %q, want member alice", stdout)
	}
}

func TestProjectsCreateRejectsBadMemberName(t *testing.T) {
	b := newBox(t, "alices-macbook")
	code, _, stderr := b.runIn(t, "Bob Smith\n", "projects", "create", "vet45")
	if code == 0 || !strings.Contains(stderr, "invalid member name") {
		t.Errorf("exit code %d, stderr = %q; want an invalid member name error", code, stderr)
	}
}

func TestProjectsCreateRejectsSlugOutsidePattern(t *testing.T) {
	for _, slug := range []string{"Vet45", "vet_45", "-vet", "vet.45"} {
		t.Run(slug, func(t *testing.T) {
			b := newBox(t, "alices-macbook")
			code, _, stderr := b.runIn(t, "alice\n", "projects", "create", "--", slug)
			if code == 0 || !strings.Contains(stderr, "[a-z0-9][a-z0-9-]*") {
				t.Errorf("exit code %d, stderr = %q; want the slug pattern", code, stderr)
			}
			if code, stdout, _ := b.run(t, "projects", "log", "-p", slug); code == 0 {
				t.Errorf("project %q exists after a rejected create: %q", slug, stdout)
			}
		})
	}
}

func TestProjectsCreateRejectsSlugTheMachineKnows(t *testing.T) {
	b := newBox(t, "alices-macbook")
	b.mustRun(t, "alice\n", "projects", "create", "vet45")
	code, _, stderr := b.runIn(t, "alice\n", "projects", "create", "vet45")
	if code == 0 || !strings.Contains(stderr, `"vet45" already exists`) {
		t.Errorf("exit code %d, stderr = %q; want a duplicate slug error", code, stderr)
	}
}

func TestProjectsCreateWorksWithKeyInFallbackFile(t *testing.T) {
	b := newBox(t, "headless")
	b.keyring.failure = errors.New("org.freedesktop.secrets was not provided")
	b.mustRun(t, "", "init")
	b.mustRun(t, "ci\n", "projects", "create", "vet45")
	if out := b.mustRun(t, "", "projects", "log"); !strings.Contains(out, "create project vet45") {
		t.Errorf("projects log = %q", out)
	}
}

func TestProjectsLogShowsTheInitialChange(t *testing.T) {
	b := newBox(t, "alices-macbook")
	b.mustRun(t, "alice\n", "projects", "create", "vet45")
	stdout := b.mustRun(t, "", "projects", "log")
	lines := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("stdout = %q, want one change", stdout)
	}
	want := regexp.MustCompile(`^[0-9a-f]{7}  \d{4}-\d\d-\d\d \d\d:\d\d:\d\d  alices-macbook \(alice\)  ` +
		regexp.QuoteMeta("create project vet45 (format floor 1); add member alice (admin); add machine alices-macbook to alice") + `$`)
	if !want.MatchString(lines[0]) {
		t.Errorf("log line = %q, want %v", lines[0], want)
	}
}

func TestProjectsLogJSON(t *testing.T) {
	b := newBox(t, "alices-macbook")
	b.mustRun(t, "alice\n", "projects", "create", "vet45")
	stdout := b.mustRun(t, "", "projects", "log", "--json")

	var got []struct {
		Hash    string   `json:"hash"`
		Parents []string `json:"parents"`
		Time    string   `json:"time"`
		Status  string   `json:"status"`
		Author  struct {
			Machine     string `json:"machine"`
			Fingerprint string `json:"fingerprint"`
		} `json:"author"`
		Ops []map[string]any `json:"ops"`
	}
	if err := json.Unmarshal([]byte(stdout), &got); err != nil {
		t.Fatalf("stdout is not JSON: %v\n%s", err, stdout)
	}
	if len(got) != 1 {
		t.Fatalf("got %d changes, want 1", len(got))
	}
	c := got[0]
	if len(c.Hash) != 64 || c.Parents == nil || len(c.Parents) != 0 || c.Status != "valid" || c.Time == "" {
		t.Errorf("change = %+v", c)
	}
	if c.Author.Machine != "alices-macbook" || len(c.Author.Fingerprint) != 64 {
		t.Errorf("author = %+v", c.Author)
	}
	if len(c.Ops) != 3 {
		t.Fatalf("ops = %v, want 3", c.Ops)
	}
	if c.Ops[0]["op"] != "create_project" || c.Ops[0]["slug"] != "vet45" || c.Ops[0]["format_floor"] != 1.0 {
		t.Errorf("op 0 = %v", c.Ops[0])
	}
	if c.Ops[1]["op"] != "add_member" || c.Ops[1]["member"] != "alice" || c.Ops[1]["admin"] != true {
		t.Errorf("op 1 = %v", c.Ops[1])
	}
	if c.Ops[2]["op"] != "add_machine" || c.Ops[2]["machine"] != "alices-macbook" || c.Ops[2]["member"] != "alice" ||
		c.Ops[2]["fingerprint"] != c.Author.Fingerprint {
		t.Errorf("op 2 = %v", c.Ops[2])
	}
}

func TestProjectSelection(t *testing.T) {
	b := newBox(t, "alices-macbook")
	b.mustRun(t, "alice\n", "projects", "create", "vet45")

	// One known Project: it is used.
	if out := b.mustRun(t, "", "projects", "log"); !strings.Contains(out, "create project vet45") {
		t.Errorf("with one project, log = %q", out)
	}

	b.mustRun(t, "alice\n", "projects", "create", "shared")
	code, stdout, stderr := b.run(t, "projects", "log")
	if code == 0 {
		t.Fatalf("with two projects and no -p, log succeeded: %q", stdout)
	}
	if !strings.Contains(stderr, "-p") || !strings.Contains(stderr, "KITH_PROJECT") ||
		!strings.Contains(stderr, "  shared\n") || !strings.Contains(stderr, "  vet45\n") {
		t.Errorf("stderr = %q, want a hint and both projects listed", stderr)
	}

	b.env["KITH_PROJECT"] = "shared"
	if out := b.mustRun(t, "", "projects", "log"); !strings.Contains(out, "create project shared") {
		t.Errorf("KITH_PROJECT=shared: log = %q", out)
	}
	if out := b.mustRun(t, "", "projects", "log", "-p", "vet45"); !strings.Contains(out, "create project vet45") {
		t.Errorf("-p beats KITH_PROJECT: log = %q", out)
	}
	if out := b.mustRun(t, "", "projects", "log", "--project", "vet45"); !strings.Contains(out, "create project vet45") {
		t.Errorf("--project: log = %q", out)
	}
	if out := b.mustRun(t, "", "projects", "log", "vet45"); !strings.Contains(out, "create project vet45") {
		t.Errorf("project as argument: log = %q", out)
	}

	code, _, stderr = b.run(t, "projects", "log", "-p", "nope")
	if code == 0 || !strings.Contains(stderr, `unknown project "nope"`) || !strings.Contains(stderr, "  vet45\n") {
		t.Errorf("unknown -p: exit %d, stderr = %q", code, stderr)
	}
}

func TestProjectsLogWithoutProjects(t *testing.T) {
	b := newBox(t, "alices-macbook")
	code, _, stderr := b.run(t, "projects", "log")
	if code == 0 || !strings.Contains(stderr, "kith projects create") {
		t.Errorf("exit %d, stderr = %q; want a pointer to kith projects create", code, stderr)
	}
}

// noTerminal is a stdin kith cannot prompt on: a pipe with nothing in it,
// as in CI or a container.
func noTerminal(t *testing.T) *os.File {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	w.Close()
	t.Cleanup(func() { r.Close() })
	return r
}

func TestProjectsCreateTakesFoundingMemberFromFlagWithoutTerminal(t *testing.T) {
	b := newBox(t, "ci-runner")
	code, stdout, stderr := b.runWith(t, noTerminal(t), "projects", "create", "app", "--member", "alice")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if !strings.Contains(stdout, "member:      alice (admin)\n") {
		t.Errorf("stdout = %q, want member alice", stdout)
	}
	if strings.Contains(stderr, "Member name") {
		t.Errorf("stderr = %q, want no prompt", stderr)
	}
}

func TestProjectsCreateMemberFlagSkipsThePrompt(t *testing.T) {
	b := newBox(t, "alices-macbook")
	b.env["USER"] = "alice"
	code, stdout, stderr := b.runIn(t, "", "projects", "create", "app", "--member", "ops")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr)
	}
	if strings.Contains(stderr, "Member name") {
		t.Errorf("stderr = %q, want no prompt", stderr)
	}
	if !strings.Contains(stdout, "member:      ops (admin)\n") {
		t.Errorf("stdout = %q, want member ops", stdout)
	}
}

func TestProjectsCreateRejectsBadMemberFlag(t *testing.T) {
	b := newBox(t, "alices-macbook")
	code, _, stderr := b.runIn(t, "", "projects", "create", "app", "--member", "Bob Smith")
	if code == 0 || !strings.Contains(stderr, "invalid member name") {
		t.Errorf("exit code %d, stderr = %q; want an invalid member name error", code, stderr)
	}
}

func TestProjectsCreateWithoutMemberNameSaysHowToGiveOne(t *testing.T) {
	for name, run := range map[string]func(b *box, t *testing.T) (int, string, string){
		"no terminal": func(b *box, t *testing.T) (int, string, string) {
			return b.runWith(t, noTerminal(t), "projects", "create", "app")
		},
		"empty answer": func(b *box, t *testing.T) (int, string, string) {
			return b.runIn(t, "\n", "projects", "create", "app")
		},
	} {
		t.Run(name, func(t *testing.T) {
			b := newBox(t, "ci-runner")
			code, _, stderr := run(b, t)
			if code == 0 {
				t.Fatalf("exit code 0, stderr = %q; want an error", stderr)
			}
			for _, want := range []string{"--member", "$USER"} {
				if !strings.Contains(stderr, want) {
					t.Errorf("stderr = %q, want a hint naming %s", stderr, want)
				}
			}
			if strings.Contains(stderr, "[a-z0-9]") {
				t.Errorf("stderr = %q, want no member name pattern error", stderr)
			}
			if code, stdout, _ := b.run(t, "projects", "log", "-p", "app"); code == 0 {
				t.Errorf("project exists after a failed create: %q", stdout)
			}
		})
	}
}

type projectJSON struct {
	Name     string   `json:"name"`
	ID       string   `json:"id"`
	Admin    bool     `json:"admin"`
	Configs  int      `json:"configs"`
	Machines int      `json:"machines"`
	Status   []string `json:"status"`
}

func listProjects(t *testing.T, b *box, args ...string) []projectJSON {
	t.Helper()
	var out []projectJSON
	if err := json.Unmarshal([]byte(b.mustRun(t, "", append([]string{"projects", "list", "--json"}, args...)...)), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestProjectsListShowsTheProjectsOnThisMachine(t *testing.T) {
	a, b := newBox(t, "alpha"), newBox(t, "bravo")
	app := create(t, a, "app", "--environments", "dev,staging")
	admit(t, a, b, "bob", false)
	b.mustRun(t, "alice\n", "projects", "create", "zeta")
	a.mustRun(t, "", "configs", "archive", "staging")
	syncStore(t, a, b)

	got := listProjects(t, b)
	want := []projectJSON{
		{Name: "app", ID: app, Admin: false, Configs: 1, Machines: 2, Status: []string{"active"}},
		{Name: "zeta", Admin: true, Configs: 0, Machines: 1, Status: []string{"active"}},
	}
	if len(got) != 2 {
		t.Fatalf("projects = %+v, want app and zeta", got)
	}
	want[1].ID = got[1].ID
	for i := range want {
		if !reflect.DeepEqual(got[i], want[i]) {
			t.Errorf("project %d = %+v, want %+v", i, got[i], want[i])
		}
	}

	out := b.mustRun(t, "", "projects", "list")
	if !hasRow(out, "NAME", "ROLE", "CONFIGS", "MACHINES", "STATUS") || !hasRow(out, "app", "-", "1", "2", "active") || !hasRow(out, "zeta", "admin", "0", "1", "active") {
		t.Errorf("projects list =\n%s", out)
	}
}

func TestProjectsListHidesArchivedProjectsUnlessAsked(t *testing.T) {
	b := newBox(t, "alpha")
	create(t, b, "app")
	create(t, b, "old")
	b.mustRun(t, "", "projects", "archive", "old")
	if got := listProjects(t, b); len(got) != 1 || got[0].Name != "app" {
		t.Errorf("projects = %+v, want only app", got)
	}
	got := listProjects(t, b, "--archived")
	if len(got) != 2 || got[1].Name != "old" || !reflect.DeepEqual(got[1].Status, []string{"archived"}) {
		t.Errorf("projects --archived = %+v, want old marked archived", got)
	}
}

func TestProjectsListWithoutProjects(t *testing.T) {
	b := newBox(t, "alpha")
	if out := b.mustRun(t, "", "projects", "list"); !strings.Contains(out, "No projects") {
		t.Errorf("stdout = %q, want a note that there are none", out)
	}
	if got := listProjects(t, b); got == nil || len(got) != 0 {
		t.Errorf("--json = %#v, want []", got)
	}
}
