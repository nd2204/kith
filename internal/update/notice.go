package update

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"
)

// Every is how often the Agent asks for the latest release, at most.
const Every = 24 * time.Hour

// Notice is what the Agent last learnt of the latest release. It is soft
// state: commands read it, and only the Agent asks the internet.
type Notice struct {
	// Latest is the tag of the latest release, as its signature names it.
	Latest string `json:"latest"`
	// Checked is when the Agent learnt it.
	Checked time.Time `json:"checked"`
}

// Read returns the Notice kept at path; a missing or unreadable file is a
// zero Notice, which knows of no release.
func Read(path string) Notice {
	var n Notice
	if data, err := os.ReadFile(path); err == nil {
		json.Unmarshal(data, &n)
	}
	return n
}

// Available returns the latest release when it is newer than current.
func (n Notice) Available(current string) (string, bool) {
	if Newer(n.Latest, current) {
		return n.Latest, true
	}
	return "", false
}

// Refresh asks src for the latest release unless the Notice at path is
// less than Every old, and keeps what it learns there. asked reports
// whether it asked; a failed ask keeps the old Notice.
func Refresh(ctx context.Context, src Source, path string, now time.Time) (n Notice, asked bool, err error) {
	n = Read(path)
	if age := now.Sub(n.Checked); age >= 0 && age < Every {
		return n, false, nil
	}
	rel, err := src.Get(ctx, "")
	if err != nil {
		return n, true, err
	}
	n = Notice{Latest: rel.Tag, Checked: now}
	return n, true, write(path, n)
}

func write(path string, n Notice) error {
	data, err := json.Marshal(n)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
