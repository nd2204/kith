package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/config"
	"github.com/nd2204/kith/internal/kvfile"
	"github.com/nd2204/kith/internal/private"
	"github.com/nd2204/kith/internal/resolve"
)

func newSecretsDownloadCmd(env Env) *cobra.Command {
	var flags secretsFlags
	var format, out string
	var raw bool
	cmd := &cobra.Command{
		Use:   "download",
		Short: "Print every key of a Config as an env or json file",
		Long: "Print every key of a Config once, references expanded, as `run` injects\n" +
			"them: --format env gives KEY=\"value\" lines, --format json a flat object\n" +
			"of strings. The format defaults to json when --out ends in .json, else env.\n" +
			"--raw keeps references as ${...}, to move keys to another Config with\n" +
			"`secrets upload`. --out writes a file readable only by you instead of\n" +
			"stdout, and warns when it sits in a git work tree without being ignored.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			f := kvfile.FormatOf(out)
			if format != "" {
				var err error
				if f, err = kvfile.ParseFormat(format); err != nil {
					return err
				}
			}
			w, cfg, err := flags.open(env)
			if err != nil {
				return err
			}
			if err := w.usable(cfg); err != nil {
				return err
			}
			var values map[string]string
			if raw {
				view, err := w.view(w.proj, cfg)
				if err != nil {
					return err
				}
				values = make(map[string]string, len(view.values))
				for k, v := range view.values {
					values[k] = v.raw
				}
			} else if values, err = resolve.All(&source{w: w}, w.proj.Slug, cfg.Name); err != nil {
				return err
			}
			if out == "" {
				return kvfile.Write(cmd.OutOrStdout(), f, values)
			}
			path := env.path(out)
			if err := writePrivate(path, func(fw io.Writer) error { return kvfile.Write(fw, f, values) }); err != nil {
				return err
			}
			if unignored(path) {
				fmt.Fprintf(env.Stderr, "kith: warning: %s holds secrets and is not ignored by git; add it to .gitignore\n", out)
			}
			return nil
		},
	}
	flags.addRead(cmd)
	cmd.Flags().StringVar(&format, "format", "", "env or json (default: json if --out ends in .json, else env)")
	cmd.Flags().StringVar(&out, "out", "", "write to this file (mode 0600) instead of stdout")
	cmd.Flags().BoolVar(&raw, "raw", false, "keep references as ${...} instead of expanding them")
	return cmd
}

func newSecretsUploadCmd(env Env) *cobra.Command {
	var flags secretsFlags
	var format string
	cmd := &cobra.Command{
		Use:   "upload <file|->",
		Short: "Set every key of an env or json file in one change",
		Long: "Set every key of a file in the Config, in one Change; keys the file does not\n" +
			"name are kept. `-` reads stdin. The format defaults to json when the file\n" +
			"ends in .json, else env. A file kith cannot read for sure is refused and\n" +
			"nothing is written.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := args[0]
			f := kvfile.FormatOf(name)
			if format != "" {
				var err error
				if f, err = kvfile.ParseFormat(format); err != nil {
					return err
				}
			}
			var r io.Reader = env.Stdin
			if name != "-" {
				file, err := os.Open(env.path(name))
				if err != nil {
					return err
				}
				defer file.Close()
				r = file
			}
			values, err := kvfile.Read(r, f)
			if err != nil {
				return fmt.Errorf("%s: %w", name, err)
			}
			if len(values) == 0 {
				fmt.Fprintf(env.Stderr, "nothing to upload: %s has no keys\n", name)
				return nil
			}
			keys := make([]string, 0, len(values))
			for k := range values {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			ops := make([]config.Op, 0, len(keys))
			for _, k := range keys {
				if err := config.ValidateKey(k); err != nil {
					return fmt.Errorf("%s: %w", name, err)
				}
				if err := config.ValidateValue(values[k]); err != nil {
					return fmt.Errorf("%s: %s: %w", name, k, err)
				}
				ops = append(ops, config.Set{Key: k, Value: values[k]})
			}
			cfg, err := writeSecrets(env, flags, ops...)
			if err != nil {
				return err
			}
			fmt.Fprintf(env.Stderr, "uploaded %d keys to config %q\n", len(ops), cfg)
			return nil
		},
	}
	flags.add(cmd)
	cmd.Flags().StringVar(&format, "format", "", "env or json (default: json if the file ends in .json, else env)")
	return cmd
}

// path resolves p against the working directory kith runs in.
func (env Env) path(p string) string {
	if filepath.IsAbs(p) || env.Dir == "" {
		return p
	}
	return filepath.Join(env.Dir, p)
}

// writePrivate replaces the file at path with what write produces, readable
// only by its owner. The file appears whole or not at all.
func writePrivate(path string, write func(io.Writer) error) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".kith-*")
	if err != nil {
		return err
	}
	// The rename keeps what private.File sets: 0600, or the ACL on Windows.
	defer os.Remove(tmp.Name())
	if err := private.File(tmp.Name()); err != nil {
		tmp.Close()
		return err
	}
	if err := write(tmp); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// unignored reports whether path sits in a git work tree and git would
// track it: `git check-ignore` exits 1. Outside a work tree, or without
// git, it reports false.
func unignored(path string) bool {
	cmd := exec.Command("git", "check-ignore", "-q", "--", filepath.Base(path))
	cmd.Dir = filepath.Dir(path)
	var exit *exec.ExitError
	return errors.As(cmd.Run(), &exit) && exit.ExitCode() == 1
}
