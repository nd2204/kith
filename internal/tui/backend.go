// Package tui is kith's terminal UI, opened by `kith` without arguments
// (PRD 15): stacked panels on the left (Projects, Configs, Commands,
// Machines), the main panel and the Activity strip on the right.
//
// The model knows nothing of logs, keys or the store: it reads and writes
// through a Backend, which `internal/cli` provides on top of the same code
// its commands use. Everything the TUI writes is a Change the matching CLI
// command would write.
package tui

import (
	"context"
	"time"
)

// Backend is what the TUI reads and changes. Every method works on the
// state on disk as it is when called; the TUI calls Load again after a
// change or a sync to see the result.
//
// Notes returned by a method are things kith would have printed on stderr
// (warnings, "not synced"); the TUI shows them in Activity.
type Backend interface {
	// Load returns this Machine's Projects, archived ones included.
	Load() (World, error)
	// Secrets reads the keys of a Config as this Machine sees it: a
	// Branch config laid over its root, references unexpanded.
	Secrets(ConfigRef) (Secrets, error)
	// Write writes edits as one Change of the Config, as `kith secrets
	// set` and `unset` do.
	Write(ConfigRef, ...Edit) (notes []string, err error)
	// Use makes the Config the Active config of its Project, as `kith use`.
	Use(ConfigRef) (notes []string, err error)
	// Sync syncs once with every Machine an address is known for, as
	// `kith sync`, and describes the outcome line by line.
	Sync(context.Context) (lines []string, err error)
}

// World is every Project this Machine knows.
type World struct {
	// Projects are ordered as the panel lists them.
	Projects []Project
	// Current is the ID of the Project to open on: the one a command run
	// here would use (KITH_PROJECT, the nearest kith.yaml), else "".
	Current string
	// Update is a newer kith release the Agent has seen, "" if none.
	Update string
}

// Project is one Project as the panels show it.
type Project struct {
	ID, Slug string
	// Setup is the kith.yaml naming the Project under the git root, as a
	// path relative to it; "" when there is none.
	Setup    string
	Archived bool
	// Configs are ordered as the panel lists them: each root Config
	// followed by its Branch configs.
	Configs []Config
	// Commands are the Named commands of the Project's kith.yaml.
	Commands []Command
	Machines []Machine
}

// Config is one Config of a Project.
type Config struct {
	ID, Name string
	// Root is the name of the root Config of a Branch config, "" for a
	// root Config.
	Root string
	// Active is set on the Active config of the Project (`kith use`).
	Active bool
	// Archived is set when the Config, its root or its Project is
	// archived.
	Archived bool
	// Readable is false when this Machine may not read the Config: no
	// Grant on it.
	Readable bool
	// LastSync is when this Machine last synced with another Machine that
	// holds the Config; zero if never.
	LastSync time.Time
}

// Command is a Named command of kith.yaml.
type Command struct {
	Name, Run, Description string
	// Environments are the Environments it may run in; empty means any.
	Environments []string
}

// Machine is a Machine of a Project.
type Machine struct {
	Name, Fingerprint string
	// Self is set on the Machine running the TUI.
	Self bool
	// Grants are the names of the Configs it has a Grant on.
	Grants []string
}

// ConfigRef names a Config: the IDs of its Project and itself.
type ConfigRef struct{ Project, Config string }

// Secrets are the keys of a Config, sorted.
type Secrets struct {
	Keys  []Secret
	Notes []string
}

// Secret is one key of a Config.
type Secret struct {
	Key string
	// Value is raw: a reference is shown as written, `${...}`.
	Value string
	// Inherited is the root Config a Branch config takes the key from; ""
	// when the Config sets it.
	Inherited string
	// Override is set on a key a Branch config sets over its root.
	Override bool
}

// Edit is one change to a key: a new value, or Unset.
type Edit struct {
	Key, Value string
	Unset      bool
}
