package cli

import (
	"os"
	"path/filepath"
	"runtime"

	"github.com/nd2204/kith/internal/machine"
)

func (env Env) withDefaults() Env {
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
		env.Hostname = os.Hostname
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
