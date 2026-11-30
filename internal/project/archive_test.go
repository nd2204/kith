package project_test

import (
	"maps"
	"testing"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/project"
)

// archived reports, by name, which Configs of st are archived.
func archived(st *project.State) map[string]bool {
	out := map[string]bool{}
	for _, c := range st.Configs {
		out[c.Name] = c.Archived()
	}
	return out
}

func TestArchivingARootArchivesItsBranchesAndUnarchiveBringsThemBack(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "alices-macbook")
	id := genesis.Header().Project
	dev, alice, prod := newConfigID(t), newConfigID(t), newConfigID(t)
	first := a.write(t, id, []project.Op{
		project.CreateEnvironment{Config: dev, Slug: "dev"},
		project.CreateBranch{Config: alice, Root: dev, Name: "dev_alice"},
		project.CreateEnvironment{Config: prod, Slug: "prod"},
	}, genesis)
	arch := a.write(t, id, []project.Op{project.ArchiveConfig{Config: dev}}, first)

	st := replay(t, genesis, first, arch)
	if s := statusOf(t, st, arch); s != project.Valid {
		t.Fatalf("archive: status %v (%s)", s, st.Log[2].Reason)
	}
	want := map[string]bool{"dev": true, "dev_alice": true, "prod": false}
	if got := archived(st); !maps.Equal(got, want) {
		t.Errorf("archived = %v, want %v", got, want)
	}

	un := a.write(t, id, []project.Op{project.UnarchiveConfig{Config: dev}}, arch)
	st = replay(t, genesis, first, arch, un)
	if s := statusOf(t, st, un); s != project.Valid {
		t.Fatalf("unarchive: status %v (%s)", s, st.Log[3].Reason)
	}
	if got := archived(st); !maps.Equal(got, map[string]bool{"dev": false, "dev_alice": false, "prod": false}) {
		t.Errorf("after unarchive: archived = %v, want none", got)
	}
}

func TestUnarchiveBringsBackOnlyWhatThatChangeArchived(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "alices-macbook")
	id := genesis.Header().Project
	dev, alice, bob := newConfigID(t), newConfigID(t), newConfigID(t)
	first := a.write(t, id, []project.Op{
		project.CreateEnvironment{Config: dev, Slug: "dev"},
		project.CreateBranch{Config: alice, Root: dev, Name: "dev_alice"},
		project.CreateBranch{Config: bob, Root: dev, Name: "dev_bob"},
	}, genesis)
	archBob := a.write(t, id, []project.Op{project.ArchiveConfig{Config: bob}}, first)
	archDev := a.write(t, id, []project.Op{project.ArchiveConfig{Config: dev}}, archBob)
	un := a.write(t, id, []project.Op{project.UnarchiveConfig{Config: dev}}, archDev)

	st := replay(t, genesis, first, archBob, archDev, un)
	for _, c := range []change.Change{archBob, archDev, un} {
		if s := statusOf(t, st, c); s != project.Valid {
			t.Fatalf("%s: status %v", c.Hash(), s)
		}
	}
	want := map[string]bool{"dev": false, "dev_alice": false, "dev_bob": true}
	if got := archived(st); !maps.Equal(got, want) {
		t.Errorf("archived = %v, want %v: dev_bob was archived on its own", got, want)
	}
}

func TestArchiveChangesAreRejectedWhenTheyDoNotApply(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "alices-macbook")
	id := genesis.Header().Project
	dev, alice, prod := newConfigID(t), newConfigID(t), newConfigID(t)
	first := a.write(t, id, []project.Op{
		project.CreateEnvironment{Config: dev, Slug: "dev"},
		project.CreateBranch{Config: alice, Root: dev, Name: "dev_alice"},
		project.CreateEnvironment{Config: prod, Slug: "prod"},
	}, genesis)
	archDev := a.write(t, id, []project.Op{project.ArchiveConfig{Config: dev}}, first)

	cases := map[string]project.Op{
		"archive an archived config":             project.ArchiveConfig{Config: dev},
		"archive an unknown config":              project.ArchiveConfig{Config: newConfigID(t)},
		"unarchive a config not archived":        project.UnarchiveConfig{Config: prod},
		"unarchive a branch of an archived root": project.UnarchiveConfig{Config: alice},
	}
	for name, op := range cases {
		c := a.write(t, id, []project.Op{op}, archDev)
		st := replay(t, genesis, first, archDev, c)
		if s := statusOf(t, st, c); s != project.Rejected {
			t.Errorf("%s: status %v, want rejected", name, s)
		}
	}
}

func TestArchivingTheProjectArchivesEveryConfigAndUnarchiveKeepsEarlierOnes(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "alices-macbook")
	id := genesis.Header().Project
	dev, alice, prod := newConfigID(t), newConfigID(t), newConfigID(t)
	first := a.write(t, id, []project.Op{
		project.CreateEnvironment{Config: dev, Slug: "dev"},
		project.CreateBranch{Config: alice, Root: dev, Name: "dev_alice"},
		project.CreateEnvironment{Config: prod, Slug: "prod"},
	}, genesis)
	archProd := a.write(t, id, []project.Op{project.ArchiveConfig{Config: prod}}, first)
	archAll := a.write(t, id, []project.Op{project.ArchiveProject{}}, archProd)

	st := replay(t, genesis, first, archProd, archAll)
	if s := statusOf(t, st, archAll); s != project.Valid {
		t.Fatalf("archive project: status %v", s)
	}
	if !st.Archived() {
		t.Errorf("project not archived")
	}
	if got := archived(st); !maps.Equal(got, map[string]bool{"dev": true, "dev_alice": true, "prod": true}) {
		t.Errorf("archived = %v, want all", got)
	}

	for name, op := range map[string]project.Op{
		"archive the project twice":             project.ArchiveProject{},
		"unarchive a config of an archived one": project.UnarchiveConfig{Config: dev},
	} {
		c := a.write(t, id, []project.Op{op}, archAll)
		if s := statusOf(t, replay(t, genesis, first, archProd, archAll, c), c); s != project.Rejected {
			t.Errorf("%s: status %v, want rejected", name, s)
		}
	}

	un := a.write(t, id, []project.Op{project.UnarchiveProject{}}, archAll)
	st = replay(t, genesis, first, archProd, archAll, un)
	if s := statusOf(t, st, un); s != project.Valid || st.Archived() {
		t.Fatalf("unarchive project: status %v, archived %v", s, st.Archived())
	}
	if got := archived(st); !maps.Equal(got, map[string]bool{"dev": false, "dev_alice": false, "prod": true}) {
		t.Errorf("archived = %v, want only prod, archived before the project", got)
	}
	c := a.write(t, id, []project.Op{project.UnarchiveProject{}}, un)
	if s := statusOf(t, replay(t, genesis, first, archProd, archAll, un, c), c); s != project.Rejected {
		t.Errorf("unarchive a project not archived: status %v, want rejected", s)
	}
}

func TestGrantsStillWorkOnAnArchivedConfig(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "alices-macbook")
	id := genesis.Header().Project
	dev := newConfigID(t)
	first := a.write(t, id, []project.Op{project.CreateEnvironment{Config: dev, Slug: "dev"}}, genesis)
	arch := a.write(t, id, []project.Op{project.ArchiveProject{}}, first)
	grant := a.write(t, id, []project.Op{project.AddGrant{Config: dev, Machine: a.public()}}, arch)
	st := replay(t, genesis, first, arch, grant)
	if s := statusOf(t, st, grant); s != project.Valid || !st.HasGrant(dev, a.public()) {
		t.Errorf("grant on archived config: status %v, granted %v", s, st.HasGrant(dev, a.public()))
	}
}
