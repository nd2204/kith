package project_test

import (
	"testing"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/project"
)

func TestAdminCreatesBranchConfigOfARoot(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "alices-macbook")
	id := genesis.Header().Project
	dev, branch := newConfigID(t), newConfigID(t)
	first := a.write(t, id, []project.Op{project.CreateEnvironment{Config: dev, Slug: "dev"}}, genesis)
	c := a.write(t, id, []project.Op{
		project.CreateBranch{Config: branch, Root: dev, Name: "dev_alice"},
		project.AddGrant{Config: branch, Machine: a.public()},
	}, first)

	st := replay(t, genesis, first, c)
	if s := statusOf(t, st, c); s != project.Valid {
		t.Fatalf("status = %v (%s), want valid", s, st.Log[2].Reason)
	}
	cfg, ok := st.ConfigByName("dev_alice")
	if !ok || cfg.ID != branch || cfg.Environment != "dev" || cfg.Root != dev {
		t.Fatalf("dev_alice = %+v, %v; want a branch of dev", cfg, ok)
	}
	if root, _ := st.ConfigByName("dev"); root.Root != (change.ConfigID{}) {
		t.Errorf("root dev has Root %x, want none", root.Root)
	}
}

func TestBranchGrantIncludesReadingItsRoot(t *testing.T) {
	a := newBox(t)
	b := newBox(t)
	genesis := a.create(t, "vet45", "alices-macbook")
	id := genesis.Header().Project
	dev, branch := newConfigID(t), newConfigID(t)
	c := a.write(t, id, append(b.join(t, "bob", "bobs-laptop"),
		project.CreateEnvironment{Config: dev, Slug: "dev"},
		project.CreateBranch{Config: branch, Root: dev, Name: "dev_bob"},
		project.AddGrant{Config: branch, Machine: b.public()},
	), genesis)
	st := replay(t, genesis, c)
	if s := statusOf(t, st, c); s != project.Valid {
		t.Fatalf("status = %v (%s)", s, st.Log[1].Reason)
	}
	if !st.CanRead(dev, b.public()) || st.HasGrant(dev, b.public()) {
		t.Errorf("bob: CanRead(dev) = %v, HasGrant(dev) = %v; want read without a Grant",
			st.CanRead(dev, b.public()), st.HasGrant(dev, b.public()))
	}
	if !st.CanRead(branch, b.public()) {
		t.Errorf("bob cannot read his own branch")
	}
	if st.CanRead(dev, a.public()) {
		t.Errorf("alice reads dev without any Grant")
	}
}

func TestBranchChangesAreRejectedWhenBroken(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "alices-macbook")
	id := genesis.Header().Project
	dev, prod, branch := newConfigID(t), newConfigID(t), newConfigID(t)
	first := a.write(t, id, []project.Op{
		project.CreateEnvironment{Config: dev, Slug: "dev"},
		project.CreateEnvironment{Config: prod, Slug: "prod"},
		project.CreateBranch{Config: branch, Root: dev, Name: "dev_alice"},
	}, genesis)

	cases := map[string]project.CreateBranch{
		"name without underscore": {Config: newConfigID(t), Root: dev, Name: "devalice"},
		"name of another root":    {Config: newConfigID(t), Root: dev, Name: "prod_alice"},
		"empty suffix":            {Config: newConfigID(t), Root: dev, Name: "dev_"},
		"bad suffix":              {Config: newConfigID(t), Root: dev, Name: "dev_Alice"},
		"unknown root":            {Config: newConfigID(t), Root: newConfigID(t), Name: "dev_bob"},
		"branch of a branch":      {Config: newConfigID(t), Root: branch, Name: "dev_alice_x"},
		"name already in use":     {Config: newConfigID(t), Root: dev, Name: "dev_alice"},
		"config id in use":        {Config: prod, Root: dev, Name: "dev_bob"},
		"zero config id":          {Root: dev, Name: "dev_bob"},
	}
	for name, op := range cases {
		t.Run(name, func(t *testing.T) {
			c := a.write(t, id, []project.Op{op}, first)
			st := replay(t, genesis, first, c)
			if s := statusOf(t, st, c); s != project.Rejected {
				t.Errorf("status = %v, want rejected", s)
			}
			if len(st.Configs) != 3 {
				t.Errorf("Configs = %+v, want dev, prod and dev_alice", st.Configs)
			}
		})
	}
}

func TestPayloadRoundTripsCreateBranch(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "alices-macbook")
	dev := newConfigID(t)
	op := project.CreateBranch{Config: newConfigID(t), Root: dev, Name: "dev_alice"}
	c := a.write(t, genesis.Header().Project, []project.Op{project.CreateEnvironment{Config: dev, Slug: "dev"}, op}, genesis)
	decoded, err := change.Decode(c.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	st := replay(t, genesis, decoded)
	if got := st.Log[1].Ops; len(got) != 2 || got[1] != project.Op(op) {
		t.Errorf("ops = %#v, want %#v last", got, op)
	}
}

func TestValidateBranch(t *testing.T) {
	cases := map[string]string{"dev_alice": "dev", "staging-eu_ci_1": "staging-eu", "dev_a-b_c": "dev"}
	for name, root := range cases {
		if got, err := project.ValidateBranch(name); err != nil || got != root {
			t.Errorf("ValidateBranch(%q) = %q, %v; want root %q", name, got, err, root)
		}
	}
	for _, name := range []string{"dev", "dev_", "_alice", "Dev_alice", "dev_-x", "dev.x_a", "dev_a.b"} {
		if _, err := project.ValidateBranch(name); err == nil {
			t.Errorf("ValidateBranch(%q) accepted", name)
		}
	}
}

// join returns the ops adding b as Machine name of a new non-admin Member.
func (b box) join(t *testing.T, member, name string) []project.Op {
	t.Helper()
	var id project.MemberID
	copy(id[:], member)
	return []project.Op{
		project.AddMember{ID: id, Name: member},
		project.AddMachine{Key: b.public(), Recipient: b.recipient, Name: name, Member: id},
	}
}
