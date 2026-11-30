package resolve_test

import (
	"errors"
	"strings"
	"testing"

	"github.com/nd2204/kith/internal/resolve"
)

// configs is a Source over fixed raw values, by "project/config".
type configs map[string]map[string]string

var errNoGrant = errors.New("no Grant")

func (c configs) Keys(project, config string) (map[string]string, error) {
	if config == "secret" {
		return nil, errNoGrant
	}
	keys, ok := c[project+"/"+config]
	if !ok {
		return nil, errors.New("unknown config " + config)
	}
	return keys, nil
}

func get(t *testing.T, src configs, project, config, key string) (string, error) {
	t.Helper()
	return resolve.Get(src, resolve.Ref{Project: project, Config: config, Key: key})
}

func TestValueWithoutReferenceIsItself(t *testing.T) {
	src := configs{"app/dev": {"A": "plain $HOME ${not a ref} ${a.b.c.D} $${x"}}
	if got, err := get(t, src, "app", "dev", "A"); err != nil || got != "plain $HOME ${not a ref} ${a.b.c.D} $${x" {
		t.Errorf("Get = %q, %v", got, err)
	}
}

func TestThreeReferenceForms(t *testing.T) {
	src := configs{
		"app/dev":     {"HOST": "db", "URL": "postgres://${HOST}/${staging.NAME}?k=${shared.prod.TOKEN}"},
		"app/staging": {"NAME": "app_staging"},
		"shared/prod": {"TOKEN": "t0k"},
	}
	if got, err := get(t, src, "app", "dev", "URL"); err != nil || got != "postgres://db/app_staging?k=t0k" {
		t.Errorf("Get = %q, %v", got, err)
	}
}

func TestReferencesResolveTransitivelyInTheTargetsConfig(t *testing.T) {
	src := configs{
		"app/dev":     {"A": "${staging.B}", "C": "dev-c"},
		"app/staging": {"B": "b+${C}", "C": "staging-c"},
	}
	if got, err := get(t, src, "app", "dev", "A"); err != nil || got != "b+staging-c" {
		t.Errorf("Get = %q, %v; want staging's C", got, err)
	}
}

func TestMissingKeyAndUnreadableConfig(t *testing.T) {
	src := configs{"app/dev": {"A": "${NOPE}", "B": "${secret.X}", "C": "${gone.X}", "D": "x${A}"}}
	cases := map[string][]string{
		"A": {"NOPE", "dev"},
		"B": {`"secret"`, "no Grant"},
		"C": {"gone"},
		"D": {"NOPE"},
	}
	for key, wants := range cases {
		_, err := get(t, src, "app", "dev", key)
		if err == nil {
			t.Errorf("%s: no error", key)
			continue
		}
		for _, want := range wants {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("%s: error %q does not mention %q", key, err, want)
			}
		}
	}
	if _, err := get(t, src, "app", "dev", "B"); !errors.Is(err, errNoGrant) {
		t.Errorf("error %v does not wrap the source's error", err)
	}
}

func TestReferenceCycleIsAnError(t *testing.T) {
	src := configs{
		"app/dev":     {"SELF": "${SELF}", "A": "${staging.B}", "OK": "${C}${C}", "C": "c"},
		"app/staging": {"B": "${dev.A}"},
	}
	for _, key := range []string{"SELF", "A"} {
		_, err := get(t, src, "app", "dev", key)
		if err == nil || !strings.Contains(err.Error(), "cycle") {
			t.Errorf("%s: error %v, want a cycle", key, err)
		}
	}
	if _, err := get(t, src, "app", "dev", "A"); err == nil || !strings.Contains(err.Error(), "app.dev.A -> app.staging.B -> app.dev.A") {
		t.Errorf("cycle error %v does not show the path", err)
	}
	if got, err := get(t, src, "app", "dev", "OK"); err != nil || got != "cc" {
		t.Errorf("a key referenced twice is not a cycle: %q, %v", got, err)
	}
}

func TestHasReference(t *testing.T) {
	for v, want := range map[string]bool{"${A}": true, "x${dev.A}y": true, "${a.b.C}": true, "$A": false, "${a b}": false, "": false} {
		if got := resolve.HasReference(v); got != want {
			t.Errorf("HasReference(%q) = %v, want %v", v, got, want)
		}
	}
}

// counting counts how often each Config is read.
type counting struct {
	configs
	reads map[string]int
}

func (c *counting) Keys(project, config string) (map[string]string, error) {
	c.reads[project+"/"+config]++
	return c.configs.Keys(project, config)
}

func TestAllExpandsEveryKeyReadingEachConfigOnce(t *testing.T) {
	src := &counting{reads: map[string]int{}, configs: configs{
		"app/dev":    {"A": "${B}-${shared.C}", "B": "b", "D": "${shared.C}"},
		"app/shared": {"C": "c"},
	}}
	got, err := resolve.All(src, "app", "dev")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{"A": "b-c", "B": "b", "D": "c"}
	if len(got) != len(want) || got["A"] != "b-c" || got["B"] != "b" || got["D"] != "c" {
		t.Errorf("All = %v, want %v", got, want)
	}
	for id, n := range src.reads {
		if n != 1 {
			t.Errorf("%s read %d times, want once", id, n)
		}
	}
}

func TestAllFailsOnTheFirstBrokenKey(t *testing.T) {
	src := configs{"app/dev": {"A": "ok", "B": "${secret.X}"}}
	_, err := resolve.All(src, "app", "dev")
	if !errors.Is(err, errNoGrant) || !strings.Contains(err.Error(), `"secret"`) {
		t.Errorf("err = %v, want the no-Grant error naming config secret", err)
	}
}
