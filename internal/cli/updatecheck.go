package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"go.yaml.in/yaml/v3"

	"github.com/nd2204/kith/internal/update"
)

// Files of the update check.
const (
	// updateNoticeFile, in the state dir, is what the Agent last learnt of
	// the latest release.
	updateNoticeFile = "update.json"
	// settingsFile, in the config dir, holds this user's preferences.
	settingsFile = "settings.yaml"
)

// settings are the preferences in settings.yaml. Every field is optional.
type settings struct {
	// UpdateCheck false stops the Agent asking for new releases.
	UpdateCheck *bool `yaml:"update_check"`
}

// DefaultConfigDir is where settings.yaml lives: kith under the OS's
// per-user config dir (~/.config, ~/Library/Application Support,
// %APPDATA%).
func DefaultConfigDir() (string, error) {
	d, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(d, "kith"), nil
}

func (env Env) settings() (settings, error) {
	var s settings
	dir := env.ConfigDir
	if dir == "" {
		d, err := DefaultConfigDir()
		if err != nil {
			return s, err
		}
		dir = d
	}
	path := filepath.Join(dir, settingsFile)
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	defer f.Close()
	dec := yaml.NewDecoder(f)
	dec.KnownFields(true)
	if err := dec.Decode(&s); err != nil && !errors.Is(err, io.EOF) {
		return s, fmt.Errorf("%s: %w", path, err)
	}
	return s, nil
}

// updateCheckOff reports why kith must not ask for new releases, if it
// must not: KITH_NO_UPDATE_CHECK, or update_check: false in settings.yaml.
// Settings kith cannot read turn the check off too: whoever wrote them
// may have meant to.
func (env Env) updateCheckOff() (why string, off bool) {
	if v := env.Getenv("KITH_NO_UPDATE_CHECK"); v != "" && v != "0" {
		return "KITH_NO_UPDATE_CHECK is set", true
	}
	s, err := env.settings()
	if err != nil {
		return err.Error(), true
	}
	if s.UpdateCheck != nil && !*s.UpdateCheck {
		return "update_check is false in " + settingsFile, true
	}
	return "", false
}

// checkForUpdates asks for the latest release at most every
// update.Every, until ctx ends. It looks again every hour, so it notices
// the check turned off, or the computer back online, without a restart.
func checkForUpdates(ctx context.Context, env Env, info BuildInfo, state string, logf func(string, ...any)) {
	path := filepath.Join(state, updateNoticeFile)
	wasOff := false
	for {
		why, off := env.updateCheckOff()
		if off && !wasOff {
			logf("not checking for new kith releases: %s", why)
		}
		wasOff = off
		if !off {
			n, asked, err := update.Refresh(ctx, env.releases(), path, env.Now())
			switch {
			case err != nil && ctx.Err() == nil:
				logf("checking for a new kith release: %v", err)
			case asked:
				if tag, ok := n.Available(info.Version); ok {
					logf("kith %s is available; run `kith self-update`", tag)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Hour):
		}
	}
}

// noticeUpdate tells, on stderr, of a newer release the Agent has seen.
// It reads only what the Agent kept: no command but the Agent and
// self-update touches the internet.
func (env Env) noticeUpdate(info BuildInfo) {
	if _, off := env.updateCheckOff(); off {
		return
	}
	state, err := env.stateDir()
	if err != nil {
		return
	}
	if tag, ok := update.Read(filepath.Join(state, updateNoticeFile)).Available(info.Version); ok {
		fmt.Fprintf(env.Stderr, "kith %s is available; run `kith self-update`.\n", tag)
	}
}
