package cli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/release"
	"github.com/nd2204/kith/internal/update"
)

func newSelfUpdateCmd(info BuildInfo, env Env) *cobra.Command {
	var version string
	cmd := &cobra.Command{
		Use:   "self-update",
		Short: "Upgrade kith to the latest release, or to --version",
		Long: "Download a kith release, check its signature against the keys this kith\n" +
			"pins and its SHA-256, replace this binary in place, and restart the Agent.\n" +
			"Only a kith that install.sh or install.ps1 installed can update itself;\n" +
			"upgrade any other the way you installed it.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if version != "" && !strings.HasPrefix(version, "v") {
				version = "v" + version
			}
			exe, err := env.installedExe()
			if err != nil {
				return err
			}
			ctx, stop := env.context()
			defer stop()
			return env.selfUpdate(ctx, info, exe, version)
		},
	}
	cmd.Flags().StringVar(&version, "version", "", "release to install, such as v1.2.3 (default the latest)")
	return cmd
}

func (env Env) selfUpdate(ctx context.Context, info BuildInfo, exe, version string) error {
	rel, err := env.releases().Get(ctx, version)
	if err != nil {
		return err
	}
	switch {
	case rel.Tag == info.Version:
		fmt.Fprintf(env.Stderr, "kith %s is already installed.\n", rel.Tag)
		return nil
	case version == "" && update.Newer(info.Version, rel.Tag):
		fmt.Fprintf(env.Stderr, "The latest release, kith %s, is older than this kith %s; pass --version %s to install it anyway.\n",
			rel.Tag, info.Version, rel.Tag)
		return nil
	}
	bin, err := rel.Binary(ctx, release.Target{OS: runtime.GOOS, Arch: runtime.GOARCH})
	if err != nil {
		return err
	}
	if err := update.Replace(exe, bin); err != nil {
		return fmt.Errorf("replacing %s: %w", exe, err)
	}
	fmt.Fprintf(env.Stderr, "Updated kith %s to %s at %s.\n", info.Version, rel.Tag, exe)
	env.restartAgent(exe)
	return nil
}

// restartAgent restarts the Agent, if installed, on the new binary. The
// binary is in place already, so a failure is only reported.
func (env Env) restartAgent(exe string) {
	m, err := env.service()
	if err != nil {
		fmt.Fprintf(env.Stderr, "kith: warning: %v; restart the Agent with `kith agent install`.\n", err)
		return
	}
	if ok, err := m.Installed(); err != nil || !ok {
		return
	}
	if err := m.Install(exe); err != nil {
		fmt.Fprintf(env.Stderr, "kith: warning: restarting the Agent: %v; run `kith agent install`.\n", err)
		return
	}
	fmt.Fprintln(env.Stderr, "Restarted the Agent.")
}

// releases is where kith releases come from: KITH_RELEASES_URL, or GitHub.
func (env Env) releases() update.Source {
	src := update.Source{URL: update.DefaultURL, Keys: release.Pinned}
	if u := env.Getenv("KITH_RELEASES_URL"); u != "" {
		src.URL = u
	}
	if env.ReleaseKeys != nil {
		src.Keys = *env.ReleaseKeys
	}
	return src
}

// installedExe is the path of this kith binary, provided install.sh or
// install.ps1 put it there: kith replaces only what it installed itself.
func (env Env) installedExe() (string, error) {
	exe, err := env.Executable()
	if err != nil {
		return "", err
	}
	exe = realPath(exe)
	dir, err := env.installDir()
	if err != nil {
		return "", err
	}
	if samePath(filepath.Dir(exe), realPath(dir)) {
		return exe, nil
	}
	return "", fmt.Errorf("%s was not installed by install.sh, which installs to %s; "+
		"upgrade it the way you installed it: `go install github.com/nd2204/kith/cmd/kith@latest` "+
		"for go install, or run self-update with KITH_INSTALL_DIR set to the directory install.sh used",
		exe, dir)
}

// installDir is where install.sh and install.ps1 install kith:
// KITH_INSTALL_DIR, else ~/.local/bin, or %LOCALAPPDATA%\Programs\kith on
// Windows.
func (env Env) installDir() (string, error) {
	if d := env.Getenv("KITH_INSTALL_DIR"); d != "" {
		return filepath.Abs(d)
	}
	if runtime.GOOS == "windows" {
		if d := os.Getenv("LOCALAPPDATA"); d != "" {
			return filepath.Join(d, "Programs", "kith"), nil
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", errors.New("cannot tell where install.sh installs kith: no home directory")
	}
	if runtime.GOOS == "windows" {
		return filepath.Join(home, "AppData", "Local", "Programs", "kith"), nil
	}
	return filepath.Join(home, ".local", "bin"), nil
}

// samePath compares paths as the file system does: case-blind on Windows.
func samePath(a, b string) bool {
	if runtime.GOOS == "windows" {
		return strings.EqualFold(a, b)
	}
	return a == b
}

// realPath resolves symlinks in path, as far as it exists.
func realPath(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	return filepath.Clean(path)
}
