// Package tui is kith's terminal UI, opened by `kith` without arguments
// (PRD 15): a header naming the Project and the Config in view, the
// Secrets and Machines tabs, a panel on the right for what is opened from
// them, and the Activity strip above the key bar.
//
// The model knows nothing of logs, keys or the store: it reads and writes
// through a Backend, which `internal/cli` provides on top of the same code
// its commands use. Everything the TUI writes is a Change the matching CLI
// command would write.
package tui

import (
	"context"
	"time"

	tea "charm.land/bubbletea/v2"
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

	// Conflict returns the Conflict on key as the Config reads it: its own,
	// or its root's for a key a Branch config inherits.
	Conflict(ConfigRef, string) (Conflict, error)
	// Resolve settles the Conflict on the key of e in the Config whose log
	// holds it, writing e as `kith secrets resolve` does.
	Resolve(ConfigRef, Edit) (notes []string, err error)
	// History returns what Changes did to a key, newest first, as `kith
	// secrets history`: a Branch config's timeline holds its root's.
	History(ConfigRef, string) ([]Change, error)
	// Log returns the Changes of a Config's log with the Project's
	// milestones about it, newest first, as `kith configs log`.
	Log(ConfigRef) ([]Change, error)
	// Rollback plans giving key the value it had as of a Change of the
	// Config's log, as `kith secrets rollback --to`; every key when key is
	// "", as `kith configs rollback --to`.
	Rollback(ref ConfigRef, change, key string) (Plan, error)
	// Reapply plans writing again a rejected Change, as `kith secrets
	// reapply`.
	Reapply(ref ConfigRef, change string) (Plan, error)

	// Grant plans giving the Machine with fingerprint machine a Grant on
	// the Config, as `kith grants add`: what follows, to confirm before
	// writing, so a key pressed by mistake grants nothing.
	Grant(ref ConfigRef, machine string) (Confirm, error)
	// Revoke plans taking the Machine's Grant on the Config away, as `kith
	// grants revoke`: what follows, to confirm before writing.
	Revoke(ref ConfigRef, machine string) (Confirm, error)
	// Approve lets a join request into the Project, as `kith machines
	// approve --yes`.
	Approve(project string, a Approval) (notes []string, err error)
	// Deny turns down the join request of the computer with fingerprint, as
	// `kith machines deny`.
	Deny(project, fingerprint string) (notes []string, err error)

	// Invite issues an Invite to the Project valid for ttl, as `kith invite
	// --ttl`; it does so with the Agent down too, which a note then says.
	Invite(project string, ttl time.Duration) (Invite, []string, error)
	// RevokeInvites ends every live Invite this Machine made for the
	// Project, as `kith invite --revoke`, and says how many there were.
	RevokeInvites(project string) (int, []string, error)
	// Join is one try of `kith join` with the Invite code: it files the
	// join request, or asks how it stands, making this computer a Machine
	// first if it is none. An error ends the join: a damaged or expired
	// code, a request turned down, the Admin's machine out of reach on the
	// first try. JoinState.Retry is a later try that failed, worth another.
	Join(ctx context.Context, code string) (JoinState, error)
	// InstallAgent installs the Agent as a service, as `kith agent install`.
	InstallAgent() ([]string, error)
	// Copy puts text on the system clipboard; the TUI also sends it to the
	// terminal (OSC 52), so an error here may still have copied it.
	Copy(text string) error

	// Commands returns the Named commands of the Project's kith.yaml as the
	// TUI runs them: with the Config `kith run` would use, named config,
	// each with why it cannot run with it, if it cannot.
	Commands(project string) (config string, cmds []Command, err error)
	// Start runs a Named command of the Project as `kith run <name>` does,
	// Mount, Secret files and their cleanup included, in a terminal width
	// cells wide and height lines high. Notes are what `kith run` would have
	// printed on stderr before the command started.
	Start(project, name string, width, height int) (s Session, notes []string, err error)
}

// Session is a Named command running in a terminal of its own (PRD 7.8).
// Its methods may be called while the command runs, from the TUI's
// goroutine.
type Session interface {
	// Render draws the terminal: its lines, styled with ANSI sequences.
	Render() string
	// Cursor is where the terminal's cursor is; ok is false when it is
	// hidden.
	Cursor() (x, y int, ok bool)
	// Key types a key into the command; Paste pastes text into it.
	Key(tea.KeyPressMsg)
	Paste(text string)
	// Resize changes the size of the terminal.
	Resize(width, height int)
	// Changed receives when the screen may have changed; Done is closed
	// once the command has ended and its cleanup has run.
	Changed() <-chan struct{}
	Done() <-chan struct{}
	// Exit says how the command ended ("exit 0", "stopped"); ok is false
	// while it runs.
	Exit() (status string, ok bool)
	// Stop ends the command and returns once it has ended and its cleanup
	// has run. It does nothing on a command that has ended.
	Stop()
}

// World is every Project this Machine knows.
type World struct {
	// Projects are ordered as the Project picker lists them.
	Projects []Project
	// Current is the ID of the Project to open on: the one a command run
	// here would use (KITH_PROJECT, the nearest kith.yaml), else "".
	Current string
	// Update is a newer kith release the Agent has seen, "" if none.
	Update string
	// AgentDown is set when this computer's Agent is not running: no new
	// computer can reach it to join.
	AgentDown bool
}

// Invite is an Invite just issued (PRD 10.2).
type Invite struct {
	Code  string
	Until time.Time
}

// LiveInvites are the Invites this Machine made for a Project that are
// still live: how many, and until when the last one is. The codes cannot
// be shown again: only a hash of each is kept.
type LiveInvites struct {
	Count int
	Until time.Time
}

// JoinState is how a join from this computer stands after a try.
type JoinState struct {
	// Admin is the host:port of the Admin's Agent the code names.
	Admin string
	// Name and Fingerprint are this Machine's.
	Name, Fingerprint string
	// Retry is why this try failed, when the join goes on: the Admin's
	// machine was out of reach for a while.
	Retry error
	// Approved is set once the Admin let this Machine in: Project is the ID
	// of the Project joined, Slug its slug, Machine and Member the names it
	// joined as.
	Approved        bool
	Project, Slug   string
	Machine, Member string
	// Agent is set when the Agent is installed already: nothing to offer.
	Agent bool
	// Notes are what `kith join` would have printed on stderr, such as
	// making this computer a Machine.
	Notes []string
}

// Project is one Project as the TUI shows it.
type Project struct {
	ID, Slug string
	// Setup is the kith.yaml naming the Project under the git root, as a
	// path relative to it; "" when there is none.
	Setup    string
	Archived bool
	// Configs are ordered as the Config picker lists them: each root
	// Config followed by its Branch configs.
	Configs []Config
	// Commands are the Named commands of the Project's kith.yaml.
	Commands []Command
	// RunConfig is the name of the Config they run with, as `kith run`
	// picks it here: KITH_CONFIG, the Active config, kith.yaml. "" when it
	// cannot tell; the Active config is assumed then.
	RunConfig string
	Machines  []Machine
	Members   []Member
	// Joins are the join requests for the Project pending with this
	// Machine's Agent, oldest first.
	Joins []JoinRequest
	// Invites are the live Invites this Machine made for the Project.
	Invites LiveInvites
	// Warnings are what needs someone in the Project as a whole: a single
	// Admin Machine, a Config held by one Machine, no Agent running.
	Warnings []string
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
	// Conflicts, Rejected and RotationPending are what needs someone in the
	// Config's own log, as `kith configs list` reports it: how many keys are
	// in Conflict, how many Changes were rejected from a revoked Machine,
	// and whether a revocation still waits for the data key to rotate.
	Conflicts       int
	Rejected        int
	RotationPending bool
	// Received is, by the name of the Machine that wrote them, how many
	// Changes of the Config's own log this Machine holds from other
	// Machines; nil when it cannot tell. The TUI says in Activity what a
	// sync or a refresh brought in.
	Received map[string]int
}

// Command is a Named command of kith.yaml.
type Command struct {
	Name, Run, Description string
	// Environments are the Environments it may run in; empty means any.
	Environments []string
	// Blocked says why it cannot run with the Config of Backend.Commands:
	// an Environment it may not run in, keys it requires that are missing.
	// Load leaves it empty.
	Blocked string
}

// Machine is a Machine of a Project.
type Machine struct {
	Name string
	// Fingerprint is the SHA-256 of its key, in hex.
	Fingerprint string
	// Member is the name of the Member it belongs to; Admin is set when
	// that Member is an Admin.
	Member string
	Admin  bool
	// Self is set on the Machine running the TUI.
	Self bool
	// Grants are the names of the Configs it has a Grant on.
	Grants []string

	// Online is set when it was heard from lately and the last sync with it
	// did not fail; Seen is when it was last heard from, zero if never.
	Online bool
	Seen   time.Time
	// Behind is how many Changes of the Project held here it lacks; -1 when
	// unknown.
	Behind int
	// Version is the kith it last said it runs, "" if unknown; Old is set
	// when that is older than this one.
	Version string
	Old     bool
	// Addr is the host:port its Agent was last reached at.
	Addr string
	// Revoked is set when every Grant it had was revoked.
	Revoked bool
	// Rotate are the Configs whose data key still has to rotate since its
	// Grant on them was revoked.
	Rotate []string
}

// Member is a Member of a Project.
type Member struct {
	Name  string
	Admin bool
}

// JoinRequest is a computer asking to join a Project, pending with this
// Machine's Agent (PRD 10.2).
type JoinRequest struct {
	// Name is the Machine name it asked for.
	Name        string
	Fingerprint string
	// WhoIs is who the tailnet says it is; Addr where it called from.
	WhoIs, Addr string
	Version     string
	Filed       time.Time
}

// Approval is how to let a join request in.
type Approval struct {
	// Fingerprint names the request.
	Fingerprint string
	// Member is the Member it joins, created when it does not exist.
	Member string
	// SameAs is the fingerprint of a Machine whose Grants it gets too; ""
	// for none.
	SameAs string
}

// Confirm is a write to show and confirm before it happens.
type Confirm struct {
	Title string
	// Lines say what follows.
	Lines []string
	// Done is what Activity says once it is written.
	Done string
	// Write writes it and nudges the Agent.
	Write func() (notes []string, err error)
}

// ConfigRef names a Config: the IDs of its Project and itself.
type ConfigRef struct{ Project, Config string }

// Secrets are the keys of a Config, sorted, with what needs someone in it.
type Secrets struct {
	Keys  []Secret
	Notes []string
	// Rejected are the Changes of the Config's log, and its root's, rejected
	// because their Machine wrote them after its Grant was revoked.
	Rejected []Rejected
	// Missing are the keys the Project's kith.yaml requires that the
	// Config lacks.
	Missing []string
	// Frozen is how many Changes a newer kith wrote: the Config is used as
	// it was before them.
	Frozen int
}

// Rejected is the Changes of one log rejected from one revoked Machine.
type Rejected struct {
	Machine string
	Count   int
	// In is the Config whose log holds them.
	In ConfigRef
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
	// Conflict is set on a key in Conflict; Rotate on a key flagged as
	// needing rotation at its source.
	Conflict, Rotate bool
}

// Edit is one change to a key: a new value, or Unset.
type Edit struct {
	Key, Value string
	Unset      bool
}

// Conflict is a key that concurrent Changes left with different values.
type Conflict struct {
	Key string
	// In names the Config whose log holds the Conflict: the root of a
	// Branch config that inherits the key.
	In     ConfigRef
	InName string
	// Values are the values in contention, the one in use first.
	Values []Contender
}

// Contender is one value in contention.
type Contender struct {
	Value   string
	Unset   bool
	Machine string
	Time    time.Time
}

// Change is one row of a key's history or of a Config's log.
type Change struct {
	Hash, Short string
	// In is the Config whose log holds the Change; Project is set instead
	// on a milestone of the Project's log.
	In      ConfigRef
	Project bool
	// Source is "↳ <root>" on a row of a Branch config's timeline that
	// comes from its root.
	Source string
	// Time is zero for a Change this kith cannot read.
	Time    time.Time
	Machine string
	// Op is what the Change did to the key of a history; Value is the value
	// it wrote, Unset set when it removed the key, and Writes when it gave
	// the key a value or removed it.
	Op     string
	Value  string
	Unset  bool
	Writes bool
	// Text says what a Change of a log did.
	Text string
	// Status is valid, rejected, unreadable or unverified.
	Status string
	// Notes are extra marks: conflict, rolled back to …, key rotation.
	Notes []string
	// Keys are the keys the Change touched, never their values.
	Keys []KeyOp
}

// KeyOp is one key a Change touched and what it did to it.
type KeyOp struct{ Op, Key string }

// Plan is a rollback or a reapply, ready to show and write.
type Plan struct {
	// Title says what it does: "Roll back K in config "dev" to 1a2b3c4".
	Title    string
	Restores []Restore
	// Done is what Activity says once it is written.
	Done string
	// Write writes the plan as one Change and nudges the Agent.
	Write func() (notes []string, err error)
}

// Restore is what a Plan does to one key.
type Restore struct {
	Key string
	// From is the value in use now, To the one written; FromUnset and
	// ToUnset when there is none.
	From, To           string
	FromUnset, ToUnset bool
	// Inherit names the root whose value a Branch config inherits once the
	// key is unset in it.
	Inherit string
	// Conflict is set when the write settles a Conflict on the key; Flagged
	// when it restores a value once flagged for rotation, which is flagged
	// again.
	Conflict, Flagged bool
}
