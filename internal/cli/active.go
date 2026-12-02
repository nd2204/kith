package cli

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/nd2204/kith/internal/change"
)

// activeFile holds this Machine's Active config of each Project (PRD 5.4),
// by Project id: per Project, not per path, so it applies to every
// worktree.
const activeFile = "active-configs.json"

// activeConfigs reads the Active configs, by Project id. A missing file
// means none.
func (env Env) activeConfigs() (map[string]string, error) {
	dir, err := env.stateDir()
	if err != nil {
		return nil, err
	}
	out := map[string]string{}
	b, err := os.ReadFile(filepath.Join(dir, activeFile))
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return nil, err
	}
	return out, nil
}

// activeConfig is the Active config of Project id, or "".
func (env Env) activeConfig(id change.ProjectID) (string, error) {
	all, err := env.activeConfigs()
	return all[id.String()], err
}

// setActiveConfigs records names as the Active configs of their Projects,
// keeping the others.
func (env Env) setActiveConfigs(names map[change.ProjectID]string) error {
	all, err := env.activeConfigs()
	if err != nil {
		return err
	}
	for id, name := range names {
		all[id.String()] = name
	}
	return env.writeActiveConfigs(all)
}

// dropActiveConfig forgets the Active config of Project id, keeping the
// others.
func (env Env) dropActiveConfig(id change.ProjectID) error {
	all, err := env.activeConfigs()
	if err != nil {
		return err
	}
	if _, ok := all[id.String()]; !ok {
		return nil
	}
	delete(all, id.String())
	return env.writeActiveConfigs(all)
}

func (env Env) writeActiveConfigs(all map[string]string) error {
	dir, err := env.stateDir()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".active-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(append(b, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), filepath.Join(dir, activeFile))
}
