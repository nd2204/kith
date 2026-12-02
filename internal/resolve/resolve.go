// Package resolve expands references in values at read time (PRD 5.3):
//
//	${KEY}                 KEY of the same Config
//	${config.KEY}          KEY of another Config of the same Project
//	${project.config.KEY}  KEY of a Config of another Project
//
// "The same Config" is the Config being read, so a reference in a root
// Config's value, read through a Branch config, sees the branch's
// overrides. Following a reference into another Config makes that Config
// the one being read. Text that does not fit this grammar, such as
// `${a b}` or `$HOME`, is kept as is; there is no escape.
package resolve

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Ref names one key of one Config.
type Ref struct {
	Project, Config, Key string
}

func (r Ref) String() string { return r.Project + "." + r.Config + "." + r.Key }

// Source gives the raw values of a Config as this Machine reads it, a
// Branch config already laid over its root. It fails when the Config does
// not exist or this Machine may not read it.
type Source interface {
	Keys(project, config string) (map[string]string, error)
}

// Tracer is a Source that wants to know every key a lookup reads: the one
// asked for and each one a reference leads to.
type Tracer interface {
	Read(Ref)
}

var refRE = regexp.MustCompile(`\$\{(?:(?:([a-z0-9][a-z0-9-]*)\.)?([a-z0-9][a-z0-9_-]*)\.)?([A-Za-z_][A-Za-z0-9_]*)\}`)

// HasReference reports whether v holds a reference.
func HasReference(v string) bool { return refRE.MatchString(v) }

// Refs returns the keys the references in v, a raw value of the key at,
// name: a reference without a Project or Config is in at's.
func Refs(v string, at Ref) []Ref {
	var out []Ref
	for _, m := range refRE.FindAllStringSubmatchIndex(v, -1) {
		out = append(out, refAt(v, m, at))
	}
	return out
}

// refAt is the key the reference matched at m in raw names, read in at.
func refAt(raw string, m []int, at Ref) Ref {
	to := Ref{Project: at.Project, Config: at.Config, Key: raw[m[6]:m[7]]}
	if m[4] >= 0 {
		to.Config = raw[m[4]:m[5]]
	}
	if m[2] >= 0 {
		to.Project = raw[m[2]:m[3]]
	}
	return to
}

// Get returns the value of at with every reference in it expanded, at any
// depth. It fails on a missing key, a Config src cannot give, or a cycle.
func Get(src Source, at Ref) (string, error) {
	r := resolver{src: src, cache: map[string]map[string]string{}}
	return r.get(at, nil)
}

// All returns every key of a Config with its references expanded, as `run`
// injects them. It fails like Get on the first key that does not resolve.
func All(src Source, project, config string) (map[string]string, error) {
	r := resolver{src: src, cache: map[string]map[string]string{}}
	keys, err := r.keys(project, config)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	slices.Sort(names)
	out := make(map[string]string, len(keys))
	for _, k := range names {
		v, err := r.get(Ref{Project: project, Config: config, Key: k}, nil)
		if err != nil {
			return nil, err
		}
		out[k] = v
	}
	return out, nil
}

type resolver struct {
	src   Source
	cache map[string]map[string]string
}

func (r *resolver) get(at Ref, path []Ref) (string, error) {
	if slices.Contains(path, at) {
		var names []string
		for _, p := range append(path[slices.Index(path, at):], at) {
			names = append(names, p.String())
		}
		return "", fmt.Errorf("reference cycle: %s", strings.Join(names, " -> "))
	}
	keys, err := r.keys(at.Project, at.Config)
	if err != nil {
		return "", err
	}
	raw, ok := keys[at.Key]
	if !ok {
		return "", fmt.Errorf("key %q not found in config %q of project %q", at.Key, at.Config, at.Project)
	}
	if t, ok := r.src.(Tracer); ok {
		t.Read(at)
	}
	path = append(path, at)
	var out strings.Builder
	last := 0
	for _, m := range refRE.FindAllStringSubmatchIndex(raw, -1) {
		out.WriteString(raw[last:m[0]])
		last = m[1]
		to := refAt(raw, m, at)
		v, err := r.get(to, path)
		if err != nil {
			if len(path) == 1 {
				return "", fmt.Errorf("%s: reference %s: %w", at.Key, raw[m[0]:m[1]], err)
			}
			return "", err
		}
		out.WriteString(v)
	}
	out.WriteString(raw[last:])
	return out.String(), nil
}

func (r *resolver) keys(project, config string) (map[string]string, error) {
	id := project + "." + config
	if keys, ok := r.cache[id]; ok {
		return keys, nil
	}
	keys, err := r.src.Keys(project, config)
	if err != nil {
		return nil, fmt.Errorf("config %q of project %q: %w", config, project, err)
	}
	r.cache[id] = keys
	return keys, nil
}
