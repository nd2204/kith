package setup_test

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/nd2204/kith/internal/setup"
)

// repo makes a git work tree with the given files, relative to its root.
func repo(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

const erp = `version: 1
project: vet45-erp
config: dev
requires: [SUPABASE_URL, SUPABASE_ANON_KEY]
commands:
  debug:
    run: flutter run --flavor "$FLAVOR"
    description: Flutter run with the active flavor
    dir: ..
    environments: [development, staging]
  test: flutter test
`

func TestFindReadsTheNearestFileWalkingUp(t *testing.T) {
	root := repo(t, map[string]string{
		"kith.yaml":              "version: 1\nproject: outer\n",
		"apps/erp/kith.yaml":     erp,
		"apps/erp/lib/src/.keep": "",
	})
	s, err := setup.Find(filepath.Join(root, "apps", "erp", "lib", "src"))
	if err != nil {
		t.Fatal(err)
	}
	if s.Path != filepath.Join(root, "apps", "erp", "kith.yaml") {
		t.Errorf("Path = %q", s.Path)
	}
	if s.Project != "vet45-erp" || s.Config != "dev" {
		t.Errorf("Project, Config = %q, %q", s.Project, s.Config)
	}
	if !slices.Equal(s.Requires, []string{"SUPABASE_URL", "SUPABASE_ANON_KEY"}) {
		t.Errorf("Requires = %v", s.Requires)
	}
	debug, ok := s.Commands["debug"]
	if !ok {
		t.Fatalf("no debug command in %v", s.Commands)
	}
	if debug.Run != `flutter run --flavor "$FLAVOR"` || debug.Description != "Flutter run with the active flavor" {
		t.Errorf("debug = %+v", debug)
	}
	if debug.Dir != filepath.Join(root, "apps") {
		t.Errorf("debug.Dir = %q, want the parent of kith.yaml's directory", debug.Dir)
	}
	if !slices.Equal(debug.Environments, []string{"development", "staging"}) {
		t.Errorf("debug.Environments = %v", debug.Environments)
	}
	test := s.Commands["test"]
	if test.Run != "flutter test" || test.Dir != filepath.Join(root, "apps", "erp") {
		t.Errorf("short form test = %+v", test)
	}
	if names := s.Names(); !slices.Equal(names, []string{"debug", "test"}) {
		t.Errorf("Names() = %v, want file order", names)
	}
}

func TestFindStopsAtTheGitRoot(t *testing.T) {
	outer := t.TempDir()
	if err := os.WriteFile(filepath.Join(outer, "kith.yaml"), []byte("version: 1\nproject: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(outer, "repo")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := setup.Find(root)
	if !errors.Is(err, setup.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
	if !strings.Contains(err.Error(), "kith setup") {
		t.Errorf("err = %q, want a hint at `kith setup`", err)
	}
}

func TestFindTreatsAGitFileAsAWorktreeRoot(t *testing.T) {
	outer := repo(t, map[string]string{"kith.yaml": "version: 1\nproject: x\n"})
	wt := filepath.Join(outer, "wt")
	if err := os.MkdirAll(wt, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt, ".git"), []byte("gitdir: ../.git/worktrees/wt\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := setup.Find(wt); !errors.Is(err, setup.ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound: a worktree's .git file marks its root", err)
	}
}

func TestSchemaErrors(t *testing.T) {
	cases := map[string]struct{ body, want string }{
		"missing version":    {"project: x\n", "version"},
		"unknown version":    {"version: 2\nproject: x\n", "version 2"},
		"bad project slug":   {"version: 1\nproject: Vet_45\n", "Vet_45"},
		"bad config name":    {"version: 1\nproject: x\nconfig: Dev\n", "Dev"},
		"bad requires key":   {"version: 1\nproject: x\nrequires: [1A]\n", "1A"},
		"bad command name":   {"version: 1\nproject: x\ncommands:\n  Build: make\n", "Build"},
		"empty run":          {"version: 1\nproject: x\ncommands:\n  build:\n    description: d\n", "run"},
		"bad environment":    {"version: 1\nproject: x\ncommands:\n  b:\n    run: make\n    environments: [prod_x]\n", "prod_x"},
		"dir outside repo":   {"version: 1\nproject: x\ncommands:\n  b:\n    run: make\n    dir: ../..\n", "outside"},
		"absolute dir":       {"version: 1\nproject: x\ncommands:\n  b:\n    run: make\n    dir: /tmp\n", "relative"},
		"not yaml":           {"version: 1\n  project: [\n", "kith.yaml"},
		"commands not a map": {"version: 1\nproject: x\ncommands: [a]\n", "commands"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			root := repo(t, map[string]string{"app/kith.yaml": tc.body})
			_, err := setup.Find(filepath.Join(root, "app"))
			if err == nil {
				t.Fatalf("Find succeeded, want an error mentioning %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %q, want it to mention %q", err, tc.want)
			}
		})
	}
}

func TestUnknownFieldsAreWarningsNotErrors(t *testing.T) {
	root := repo(t, map[string]string{"kith.yaml": "version: 1\nproject: x\ncolour: blue\ncommands:\n  b:\n    run: make\n    retries: 3\n"})
	s, err := setup.Find(root)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(s.Warnings, "\n")
	for _, want := range []string{`"colour"`, `"commands.b.retries"`} {
		if !strings.Contains(joined, want) {
			t.Errorf("Warnings = %q, want one about %s", s.Warnings, want)
		}
	}
}

func TestScanListsEverySetupUnderTheGitRoot(t *testing.T) {
	root := repo(t, map[string]string{
		"apps/erp/kith.yaml":                 "version: 1\nproject: erp\n",
		"apps/pos/kith.yaml":                 "version: 1\nproject: pos\n",
		"apps/pos/node_modules/x/kith.yaml":  "version: 1\nproject: junk\n",
		".hidden/kith.yaml":                  "version: 1\nproject: junk\n",
		"apps/erp/lib/not-kith.yaml":         "",
		"tools/deploy/kith.yaml":             "version: 1\nproject: deploy\n",
		"tools/deploy/sub/README":            "",
		"apps/erp/build/generated/kith.yaml": "version: 1\nproject: erp\n",
	})
	paths, err := setup.Scan(filepath.Join(root, "apps", "erp"))
	if err != nil {
		t.Fatal(err)
	}
	var rel []string
	for _, p := range paths {
		r, _ := filepath.Rel(root, p)
		rel = append(rel, filepath.ToSlash(r))
	}
	want := []string{"apps/erp/build/generated/kith.yaml", "apps/erp/kith.yaml", "apps/pos/kith.yaml", "tools/deploy/kith.yaml"}
	if !slices.Equal(rel, want) {
		t.Errorf("Scan = %v, want %v", rel, want)
	}
}

func TestWriteDefaultsCreatesAValidFile(t *testing.T) {
	root := repo(t, nil)
	p := filepath.Join(root, "kith.yaml")
	if err := setup.WriteDefaults(p, setup.Defaults{Project: "vet45", Config: "dev", Requires: []string{"A", "B"}}); err != nil {
		t.Fatal(err)
	}
	s, err := setup.Read(p)
	if err != nil {
		t.Fatal(err)
	}
	if s.Project != "vet45" || s.Config != "dev" || !slices.Equal(s.Requires, []string{"A", "B"}) || len(s.Warnings) > 0 {
		t.Errorf("read back %+v", s)
	}
	if info, _ := os.Stat(p); info.Mode().Perm()&0o022 != 0 {
		t.Errorf("mode = %v; a committed file needs no special mode but must not be world-writable", info.Mode())
	}
}

func TestWriteDefaultsKeepsEverythingElse(t *testing.T) {
	root := repo(t, map[string]string{"kith.yaml": `# erp app
version: 1
project: old
config: staging # the usual one
requires: [X]
commands:
  # flutter
  debug:
    run: flutter run
  test: flutter test
`})
	p := filepath.Join(root, "kith.yaml")
	if err := setup.WriteDefaults(p, setup.Defaults{Project: "vet45", Config: ""}); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(p)
	s, err := setup.Read(p)
	if err != nil {
		t.Fatalf("%v\n%s", err, b)
	}
	if s.Project != "vet45" || s.Config != "" || len(s.Requires) != 0 {
		t.Errorf("read back project %q config %q requires %v\n%s", s.Project, s.Config, s.Requires, b)
	}
	if !slices.Equal(s.Names(), []string{"debug", "test"}) || s.Commands["debug"].Run != "flutter run" {
		t.Errorf("commands lost:\n%s", b)
	}
	for _, want := range []string{"# erp app", "# flutter"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("comment %q lost:\n%s", want, b)
		}
	}
}
