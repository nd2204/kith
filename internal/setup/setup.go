// Package setup reads kith.yaml, the Setup file committed in each app
// directory (PRD 6): which Project and Config the directory uses, the keys
// it requires and its Named commands.
//
// A Setup never changes keys: no filtering, renaming or defaults.
package setup

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/nd2204/kith/internal/config"
	"github.com/nd2204/kith/internal/kvfile"
	"github.com/nd2204/kith/internal/project"
)

// FileName is the name of a Setup file.
const FileName = "kith.yaml"

// Version is the only schema version this kith reads.
const Version = 1

// ErrNotFound means no kith.yaml lies between a directory and its git root.
var ErrNotFound = errors.New("no " + FileName + " found here or above, up to the git root; create one with `kith setup`")

// Setup is one parsed kith.yaml.
type Setup struct {
	// Path is the file's absolute path; Dir the directory holding it.
	Path, Dir string
	// Root is the git root the file lives under, or "" outside a work tree.
	Root     string
	Project  string
	Config   string
	Requires []string
	Commands map[string]Command
	// Warnings name fields this kith does not know; they are ignored.
	Warnings []string

	order []string
}

// Command is a Named command.
type Command struct {
	Name        string
	Run         string
	Description string
	// Dir is the absolute directory the command runs in.
	Dir string
	// Environments allowed; empty means any.
	Environments []string
	// Mount is the format of the Mount `run` writes; empty means none.
	Mount kvfile.Format
	// Files are the Secret files `run` writes, in file order.
	Files []File
}

// File is one Secret file of a Named command (PRD 7.4): the value of Key,
// written at Path while the command runs.
type File struct {
	// Path is absolute: relative paths start at the command's dir, `~/` at
	// the user's home.
	Path string
	Key  string
	// Base64 means the value is base64 to decode; else it is written as is.
	Base64 bool
}

// Names lists the Named commands in file order.
func (s *Setup) Names() []string { return slices.Clone(s.order) }

// Find reads the nearest kith.yaml walking up from dir, stopping at the git
// root (a directory holding .git, a directory or a worktree's file). Outside
// a git work tree it walks up to the filesystem root. It returns ErrNotFound
// when there is none.
func Find(dir string) (*Setup, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	root := GitRoot(dir)
	for d := dir; ; {
		p := filepath.Join(d, FileName)
		data, err := os.ReadFile(p)
		if err == nil {
			return parse(p, root, data)
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		up := filepath.Dir(d)
		if d == root || up == d {
			return nil, ErrNotFound
		}
		d = up
	}
}

// GitRoot is the root of the git work tree holding dir, or "" when there is
// none.
func GitRoot(dir string) string {
	for d := dir; ; {
		if _, err := os.Lstat(filepath.Join(d, ".git")); err == nil {
			return d
		}
		up := filepath.Dir(d)
		if up == d {
			return ""
		}
		d = up
	}
}

// Scan lists every kith.yaml under the git root holding dir (dir itself
// outside a work tree), sorted. It skips hidden directories and
// node_modules.
func Scan(dir string) ([]string, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, err
	}
	root := GitRoot(dir)
	if root == "" {
		root = dir
	}
	var out []string
	err = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != root && (strings.HasPrefix(d.Name(), ".") || d.Name() == "node_modules") {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Name() == FileName {
			out = append(out, p)
		}
		return nil
	})
	slices.Sort(out)
	return out, err
}

// Read parses the kith.yaml at path.
func Read(path string) (*Setup, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return parse(path, GitRoot(filepath.Dir(path)), data)
}

var commandRE = regexp.MustCompile(`^[a-z0-9][a-z0-9:_-]*$`)

// ValidateCommandName checks a Named command's name.
func ValidateCommandName(name string) error {
	if !commandRE.MatchString(name) {
		return fmt.Errorf("invalid command name %q: use lowercase letters, digits, ':', '_' and '-', starting with a letter or digit", name)
	}
	return nil
}

// ValidateConfigName checks the name of a root or Branch config.
func ValidateConfigName(name string) error {
	if project.ValidateEnvironment(name) == nil {
		return nil
	}
	if _, err := project.ValidateBranch(name); err == nil {
		return nil
	}
	return fmt.Errorf("invalid config name %q: a root config is an environment slug, a Branch config is <env>_<suffix>", name)
}

func parse(path, root string, data []byte) (*Setup, error) {
	s := &Setup{Path: path, Dir: filepath.Dir(path), Root: root, Commands: map[string]Command{}}
	if err := s.decode(data); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

func (s *Setup) decode(data []byte) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return err
	}
	if len(doc.Content) == 0 {
		return errors.New("empty file; it needs at least `version: 1`")
	}
	top := doc.Content[0]
	if top.Kind != yaml.MappingNode {
		return errors.New("the file must be a mapping of fields")
	}
	var version *yaml.Node
	for k, v := range pairs(top) {
		switch k {
		case "version":
			version = v
		case "project":
			if err := scalar(v, k, &s.Project); err != nil {
				return err
			}
		case "config":
			if err := scalar(v, k, &s.Config); err != nil {
				return err
			}
		case "requires":
			if err := v.Decode(&s.Requires); err != nil {
				return fmt.Errorf("requires: want a list of key names: %w", err)
			}
		case "commands":
			if err := s.decodeCommands(v); err != nil {
				return err
			}
		default:
			s.Warnings = append(s.Warnings, fmt.Sprintf("unknown field %q in %s is ignored", k, s.Path))
		}
	}
	if version == nil {
		return fmt.Errorf("missing `version: %d`", Version)
	}
	if version.Value != fmt.Sprint(Version) {
		return fmt.Errorf("version %s is not supported by this kith (it reads version %d); upgrade kith", version.Value, Version)
	}
	if s.Project != "" {
		if err := project.ValidateSlug(s.Project); err != nil {
			return err
		}
	}
	if s.Config != "" {
		if err := ValidateConfigName(s.Config); err != nil {
			return err
		}
	}
	for _, k := range s.Requires {
		if err := config.ValidateKey(k); err != nil {
			return fmt.Errorf("requires: %w", err)
		}
	}
	return nil
}

func (s *Setup) decodeCommands(n *yaml.Node) error {
	if n.Kind != yaml.MappingNode {
		return errors.New("commands: want a mapping of command names")
	}
	for name, v := range pairs(n) {
		if err := ValidateCommandName(name); err != nil {
			return fmt.Errorf("commands: %w", err)
		}
		c := Command{Name: name, Dir: s.Dir}
		if v.Kind == yaml.ScalarNode {
			c.Run = v.Value
		} else if v.Kind == yaml.MappingNode {
			var dir string
			var files *yaml.Node
			for k, f := range pairs(v) {
				var err error
				switch k {
				case "run":
					err = scalar(f, "commands."+name+".run", &c.Run)
				case "description":
					err = scalar(f, "commands."+name+".description", &c.Description)
				case "dir":
					err = scalar(f, "commands."+name+".dir", &dir)
				case "mount":
					var format string
					if err = scalar(f, "commands."+name+".mount", &format); err != nil {
						break
					}
					if format == "" {
						err = fmt.Errorf("commands.%s.mount: give a format, json or env; there is no default", name)
					} else if c.Mount, err = kvfile.ParseFormat(format); err != nil {
						err = fmt.Errorf("commands.%s.mount: %w", name, err)
					}
				case "files":
					files = f
				case "environments":
					if err = f.Decode(&c.Environments); err != nil {
						err = fmt.Errorf("commands.%s.environments: want a list of environment slugs: %w", name, err)
					}
				default:
					s.Warnings = append(s.Warnings, fmt.Sprintf("unknown field %q in %s is ignored", "commands."+name+"."+k, s.Path))
				}
				if err != nil {
					return err
				}
			}
			if dir != "" {
				d, err := s.commandDir(dir)
				if err != nil {
					return fmt.Errorf("commands.%s.dir: %w", name, err)
				}
				c.Dir = d
			}
			if files != nil {
				var err error
				if c.Files, err = decodeFiles(files, c.Dir); err != nil {
					return fmt.Errorf("commands.%s.files: %w", name, err)
				}
			}
		} else {
			return fmt.Errorf("commands.%s: want a shell line or a mapping", name)
		}
		if strings.TrimSpace(c.Run) == "" {
			return fmt.Errorf("commands.%s: `run` is empty", name)
		}
		for _, e := range c.Environments {
			if err := project.ValidateEnvironment(e); err != nil {
				return fmt.Errorf("commands.%s.environments: %w", name, err)
			}
		}
		s.Commands[name] = c
		s.order = append(s.order, name)
	}
	return nil
}

// decodeFiles reads a command's `files`: path → key, or path → {key,
// decode}. Relative paths start at dir.
func decodeFiles(n *yaml.Node, dir string) ([]File, error) {
	if n.Kind != yaml.MappingNode {
		return nil, errors.New("want a mapping of paths to keys")
	}
	var out []File
	seen := map[string]string{}
	for p, v := range pairs(n) {
		f := File{}
		switch v.Kind {
		case yaml.ScalarNode:
			f.Key = v.Value
		case yaml.MappingNode:
			for k, fv := range pairs(v) {
				if fv.Kind != yaml.ScalarNode {
					return nil, fmt.Errorf("%s.%s: want a single value", p, k)
				}
				switch k {
				case "key":
					f.Key = fv.Value
				case "decode":
					switch fv.Value {
					case "none":
					case "base64":
						f.Base64 = true
					default:
						return nil, fmt.Errorf("%s.decode: %q is not none or base64", p, fv.Value)
					}
				default:
					return nil, fmt.Errorf("%s: unknown field %q; a file takes key and decode", p, k)
				}
			}
			if f.Key == "" {
				return nil, fmt.Errorf("%s: missing key", p)
			}
		default:
			return nil, fmt.Errorf("%s: want a key name or {key, decode}", p)
		}
		if err := config.ValidateKey(f.Key); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
		path, err := filePath(p, dir)
		if err != nil {
			return nil, err
		}
		if other, ok := seen[path]; ok {
			return nil, fmt.Errorf("%s and %s are the same file", other, p)
		}
		seen[path] = p
		f.Path = path
		out = append(out, f)
	}
	return out, nil
}

// filePath resolves the path of a Secret file: `/` works on every OS, `~/`
// is the user's home, and a relative path starts at dir. Nothing else is
// expanded.
func filePath(p, dir string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", errors.New("empty path")
	}
	if rest, ok := strings.CutPrefix(p, "~/"); ok {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("%s: %w", p, err)
		}
		return filepath.Join(home, filepath.FromSlash(rest)), nil
	}
	local := filepath.FromSlash(p)
	if filepath.IsAbs(local) {
		return filepath.Clean(local), nil
	}
	return filepath.Join(dir, local), nil
}

// commandDir resolves a command's dir: relative to kith.yaml, never outside
// the git root.
func (s *Setup) commandDir(dir string) (string, error) {
	if filepath.IsAbs(dir) || strings.HasPrefix(dir, "/") || strings.HasPrefix(dir, `\`) {
		return "", fmt.Errorf("%q must be relative to %s", dir, FileName)
	}
	d := filepath.Join(s.Dir, filepath.FromSlash(dir))
	if s.Root != "" {
		rel, err := filepath.Rel(s.Root, d)
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", fmt.Errorf("%q leads outside the git root %s", dir, s.Root)
		}
	}
	return d, nil
}

// pairs yields the key/value nodes of a mapping in order.
func pairs(n *yaml.Node) func(func(string, *yaml.Node) bool) {
	return func(yield func(string, *yaml.Node) bool) {
		for i := 0; i+1 < len(n.Content); i += 2 {
			if !yield(n.Content[i].Value, n.Content[i+1]) {
				return
			}
		}
	}
}

func scalar(n *yaml.Node, field string, out *string) error {
	if n.Kind != yaml.ScalarNode {
		return fmt.Errorf("%s: want a single value", field)
	}
	*out = n.Value
	return nil
}

// Defaults are the fields `kith setup` writes.
type Defaults struct {
	Project, Config string
	Requires        []string
}

// WriteDefaults sets project, config and requires in the kith.yaml at path,
// creating it when missing. Everything else in an existing file, comments
// included, is kept. An empty Config or Requires removes the field.
func WriteDefaults(path string, d Defaults) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		data, err = []byte(fmt.Sprintf("version: %d\n", Version)), nil
	}
	if err != nil {
		return err
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if len(doc.Content) == 0 || doc.Content[0].Kind != yaml.MappingNode {
		return fmt.Errorf("%s: the file must be a mapping of fields", path)
	}
	top := doc.Content[0]
	set(top, "project", &yaml.Node{Kind: yaml.ScalarNode, Value: d.Project})
	if d.Config != "" {
		set(top, "config", &yaml.Node{Kind: yaml.ScalarNode, Value: d.Config})
	} else {
		set(top, "config", nil)
	}
	if len(d.Requires) > 0 {
		seq := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
		for _, k := range d.Requires {
			seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: k})
		}
		set(top, "requires", seq)
	} else {
		set(top, "requires", nil)
	}
	var out strings.Builder
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	if _, err := parse(path, GitRoot(filepath.Dir(path)), []byte(out.String())); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(out.String()), 0o644)
}

// set puts value under key in mapping m, keeping the key's place and
// comments; a nil value removes the key.
func set(m *yaml.Node, key string, value *yaml.Node) {
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value != key {
			continue
		}
		if value == nil {
			m.Content = slices.Delete(m.Content, i, i+2)
			return
		}
		value.LineComment = m.Content[i+1].LineComment
		m.Content[i+1] = value
		return
	}
	if value == nil {
		return
	}
	k := &yaml.Node{Kind: yaml.ScalarNode, Value: key}
	// New fields go before commands, so the file reads top-down.
	at := len(m.Content)
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == "commands" {
			at = i
		}
	}
	m.Content = slices.Insert(m.Content, at, k, value)
}
