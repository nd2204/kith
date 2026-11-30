package project_test

import (
	"crypto/rand"
	"testing"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/project"
)

func newConfigID(t *testing.T) change.ConfigID {
	t.Helper()
	var id change.ConfigID
	rand.Read(id[:])
	return id
}

func TestAdminCreatesEnvironmentWithRootConfigAndGrant(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "alices-macbook")
	id := genesis.Header().Project
	dev := newConfigID(t)
	c := a.write(t, id, []project.Op{
		project.CreateEnvironment{Config: dev, Slug: "dev"},
		project.AddGrant{Config: dev, Machine: a.public()},
	}, genesis)

	st := replay(t, genesis, c)
	if s := statusOf(t, st, c); s != project.Valid {
		t.Fatalf("status = %v (%s), want valid", s, st.Log[1].Reason)
	}
	if len(st.Configs) != 1 {
		t.Fatalf("Configs = %+v, want one", st.Configs)
	}
	cfg := st.Configs[0]
	if cfg.ID != dev || cfg.Name != "dev" || cfg.Environment != "dev" {
		t.Errorf("Config = %+v, want root config dev of environment dev", cfg)
	}
	if !cfg.Creator.Equal(a.public()) {
		t.Errorf("Creator = %x, want the signing machine", cfg.Creator)
	}
	if !st.HasGrant(dev, a.public()) {
		t.Errorf("machine has no Grant on dev")
	}
	if got, ok := st.ConfigByName("dev"); !ok || got.ID != dev {
		t.Errorf("ConfigByName(dev) = %+v, %v", got, ok)
	}
}

func TestGenesisMayCreateEnvironments(t *testing.T) {
	a := newBox(t)
	c, err := project.Create(project.Founding{
		Slug: "vet45", Member: "alice", MachineName: "alices-macbook", Recipient: a.recipient, Now: noon,
		Environments: []string{"dev", "prod"},
	}, a.key)
	if err != nil {
		t.Fatal(err)
	}
	st := replay(t, c)
	if len(st.Configs) != 2 || st.Configs[0].Name != "dev" || st.Configs[1].Name != "prod" {
		t.Fatalf("Configs = %+v, want dev and prod", st.Configs)
	}
	for _, cfg := range st.Configs {
		if !st.HasGrant(cfg.ID, a.public()) {
			t.Errorf("founder has no Grant on %s", cfg.Name)
		}
	}
}

func TestEnvironmentChangesAreRejectedWhenBroken(t *testing.T) {
	a := newBox(t)
	stranger := newBox(t)
	genesis := a.create(t, "vet45", "alices-macbook")
	id := genesis.Header().Project
	dev := newConfigID(t)
	first := a.write(t, id, []project.Op{project.CreateEnvironment{Config: dev, Slug: "dev"}}, genesis)

	cases := map[string][]project.Op{
		"slug with underscore":  {project.CreateEnvironment{Config: newConfigID(t), Slug: "dev_x"}},
		"name already in use":   {project.CreateEnvironment{Config: newConfigID(t), Slug: "dev"}},
		"config id in use":      {project.CreateEnvironment{Config: dev, Slug: "prod"}},
		"zero config id":        {project.CreateEnvironment{Slug: "prod"}},
		"grant unknown config":  {project.AddGrant{Config: newConfigID(t), Machine: a.public()}},
		"grant unknown machine": {project.AddGrant{Config: dev, Machine: stranger.public()}},
		"grant twice": {
			project.AddGrant{Config: dev, Machine: a.public()},
			project.AddGrant{Config: dev, Machine: a.public()},
		},
	}
	for name, ops := range cases {
		t.Run(name, func(t *testing.T) {
			c := a.write(t, id, ops, first)
			st := replay(t, genesis, first, c)
			if s := statusOf(t, st, c); s != project.Rejected {
				t.Errorf("status = %v, want rejected", s)
			}
			if len(st.Configs) != 1 {
				t.Errorf("Configs = %+v, want only dev", st.Configs)
			}
		})
	}
}

func TestPayloadRoundTripsEnvironmentOps(t *testing.T) {
	a := newBox(t)
	genesis := a.create(t, "vet45", "alices-macbook")
	dev := newConfigID(t)
	ops := []project.Op{
		project.CreateEnvironment{Config: dev, Slug: "dev"},
		project.AddGrant{Config: dev, Machine: a.public()},
	}
	c := a.write(t, genesis.Header().Project, ops, genesis)
	decoded, err := change.Decode(c.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	st := replay(t, genesis, decoded)
	got := st.Log[1].Ops
	if len(got) != 2 {
		t.Fatalf("ops = %+v", got)
	}
	if env, ok := got[0].(project.CreateEnvironment); !ok || env != ops[0] {
		t.Errorf("op 0 = %#v, want %#v", got[0], ops[0])
	}
	if g, ok := got[1].(project.AddGrant); !ok || g.Config != dev || !g.Machine.Equal(a.public()) {
		t.Errorf("op 1 = %#v", got[1])
	}
}
