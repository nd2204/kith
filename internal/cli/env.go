package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/nd2204/kith/internal/change"
	"github.com/nd2204/kith/internal/machine"
)

func (env Env) withDefaults() Env {
	if env.Stdin == nil {
		env.Stdin = os.Stdin
	}
	if env.Stdout == nil {
		env.Stdout = os.Stdout
	}
	if env.Stderr == nil {
		env.Stderr = os.Stderr
	}
	if env.Keyring == nil {
		env.Keyring = machine.OSKeyring()
	}
	if env.Hostname == nil {
		env.Hostname = hostname
	}
	if env.Getenv == nil {
		env.Getenv = os.Getenv
	}
	if env.Now == nil {
		env.Now = time.Now
	}
	if env.Environ == nil {
		env.Environ = os.Environ
	}
	if env.Executable == nil {
		env.Executable = os.Executable
	}
	if env.Dir == "" {
		env.Dir, _ = os.Getwd()
	}
	if env.MaxFormat == 0 {
		env.MaxFormat = change.MaxFormat
	}
	return env
}

// DefaultDataDir is where kith keeps its local store on this OS:
//
//   - Linux and other Unix: $XDG_DATA_HOME/kith, else ~/.local/share/kith
//   - macOS: ~/Library/Application Support/kith
//   - Windows: %LOCALAPPDATA%\kith (not roaming: the Machine key is per computer)
func DefaultDataDir() (string, error) {
	switch runtime.GOOS {
	case "windows":
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "kith"), nil
		}
	case "darwin":
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "Application Support", "kith"), nil
	default:
		if d := os.Getenv("XDG_DATA_HOME"); filepath.IsAbs(d) {
			return filepath.Join(d, "kith"), nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(home, "AppData", "Local", "kith"), nil
	}
	return filepath.Join(home, ".local", "share", "kith"), nil
}

// dataDir resolves env.DataDir, falling back to DefaultDataDir.
func (env Env) dataDir() (string, error) {
	if env.DataDir != "" {
		return env.DataDir, nil
	}
	return DefaultDataDir()
}

// DefaultStateDir is where kith keeps soft state on this OS: what can be
// lost without losing data, such as the Active config of each Project.
//
//   - Linux and other Unix: $XDG_STATE_HOME/kith, else ~/.local/state/kith
//   - macOS: ~/Library/Application Support/kith/state
//   - Windows: %LOCALAPPDATA%\kith\state
func DefaultStateDir() (string, error) {
	switch runtime.GOOS {
	case "windows", "darwin":
		d, err := DefaultDataDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(d, "state"), nil
	}
	if d := os.Getenv("XDG_STATE_HOME"); filepath.IsAbs(d) {
		return filepath.Join(d, "kith"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "state", "kith"), nil
}

// stateDir resolves env.StateDir, falling back to DefaultStateDir.
func (env Env) stateDir() (string, error) {
	if env.StateDir != "" {
		return env.StateDir, nil
	}
	return DefaultStateDir()
}

// hostname is the name the user gave this computer. On macOS that is the
// ComputerName ("Alice's MacBook"): the kernel hostname is often handed out
// by DHCP or reverse DNS and can be an IP address.
func hostname() (string, error) {
	if runtime.GOOS == "darwin" {
		for _, key := range []string{"ComputerName", "LocalHostName"} {
			out, err := exec.Command("/usr/sbin/scutil", "--get", key).Output()
			if name := strings.TrimSpace(string(out)); err == nil && name != "" {
				return name, nil
			}
		}
	}
	return os.Hostname()
}

// interactive reports whether kith may prompt: stdin is a terminal, or not a
// file at all (a test feeding answers).
func (env Env) interactive() bool {
	f, ok := env.Stdin.(*os.File)
	if !ok {
		return true
	}
	info, err := f.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// ask prints question on stderr and reads one line of answer. An empty
// answer, end of input or a non-interactive stdin yields def.
func (env Env) ask(question, def string) (string, error) {
	if !env.interactive() {
		return def, nil
	}
	if def != "" {
		fmt.Fprintf(env.Stderr, "%s [%s]: ", question, def)
	} else {
		fmt.Fprintf(env.Stderr, "%s: ", question)
	}
	line, err := readLine(env.Stdin)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	if line = strings.TrimSpace(line); line != "" {
		return line, nil
	}
	return def, nil
}

// readLine reads up to and including the next newline, a byte at a time:
// a buffered reader would swallow the answers to the questions after this
// one.
func readLine(r io.Reader) (string, error) {
	var b strings.Builder
	var c [1]byte
	for {
		n, err := r.Read(c[:])
		if n == 1 {
			if c[0] == '\n' {
				return b.String(), nil
			}
			b.WriteByte(c[0])
		}
		if err != nil {
			return b.String(), err
		}
	}
}

// userName is the login name of whoever runs kith: $USER, or %USERNAME% on
// Windows.
func (env Env) userName() string {
	if u := env.Getenv("USER"); u != "" {
		return u
	}
	return env.Getenv("USERNAME")
}

// confirm asks a yes/no question on stderr; yes answers it in advance. An
// empty answer or end of input is no. Without a terminal to ask on it is an
// error naming --yes, so a script learns what it missed instead of a bare no.
func (env Env) confirm(question string, yes bool) (bool, error) {
	if yes {
		return true, nil
	}
	if !env.interactive() {
		return false, fmt.Errorf("%q needs an answer and there is no terminal to ask on; pass --yes", question)
	}
	fmt.Fprintf(env.Stderr, "%s [y/N]: ", question)
	line, err := readLine(env.Stdin)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true, nil
	}
	return false, nil
}

// confirmYes asks a yes/no question on stderr whose answer defaults to
// yes: an empty answer or end of input is yes. Non-interactive stdin is no:
// nobody agreed.
func (env Env) confirmYes(question string) (bool, error) {
	if !env.interactive() {
		return false, nil
	}
	fmt.Fprintf(env.Stderr, "%s [Y/n]: ", question)
	line, err := readLine(env.Stdin)
	if err != nil && !errors.Is(err, io.EOF) {
		return false, err
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "", "y", "yes":
		return true, nil
	}
	return false, nil
}
