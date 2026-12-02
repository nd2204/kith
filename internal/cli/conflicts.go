package cli

import (
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/nd2204/kith/internal/config"
	"github.com/nd2204/kith/internal/project"
)

// conflictJSON is one Conflict in `kith conflicts --json`; stable for kith
// 1.x.
type conflictJSON struct {
	Config string          `json:"config"`
	Key    string          `json:"key"`
	Values []contenderJSON `json:"values"`
}

// contenderJSON is one value in contention. Value is present only with
// --reveal, and never for an unset.
type contenderJSON struct {
	Change  string  `json:"change"`
	Machine string  `json:"machine"`
	Time    string  `json:"time"`
	Unset   bool    `json:"unset"`
	Value   *string `json:"value,omitempty"`
	InUse   bool    `json:"in_use"`
}

func newConflictsCmd(env Env) *cobra.Command {
	var flags secretsFlags
	var reveal, asJSON bool
	cmd := &cobra.Command{
		Use:   "conflicts",
		Short: "List the Conflicts of a Project",
		Long: "List the keys that concurrent changes left with different values, in every\n" +
			"Config this machine reads, or only in the one given with -c. Each value in\n" +
			"contention is a row, the one in use first: kith picked it by the later HLC,\n" +
			"then the larger machine key, until someone settles it with\n" +
			"`kith secrets resolve <KEY>`.",
		Args: noArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			if flags.sync {
				env.pull()
			}
			w, err := openWorkspace(env, flags.project)
			if err != nil {
				return err
			}
			var cfgs []project.Config
			if flags.config != "" {
				cfg, err := w.selectConfig(flags.config)
				if err != nil {
					return err
				}
				cfgs = []project.Config{cfg}
			} else {
				for _, cfg := range w.liveConfigs() {
					if w.proj.CanRead(cfg.ID, w.self()) {
						cfgs = append(cfgs, cfg)
					}
				}
			}
			out := []conflictJSON{}
			for _, cfg := range sortedConfigs(cfgs) {
				st, err := w.readConfig(cfg)
				if err != nil {
					if flags.config != "" {
						return err
					}
					continue // its data key has not reached this machine yet
				}
				for _, c := range st.Conflicts() {
					out = append(out, w.conflictJSON(cfg, c, reveal))
				}
			}
			if asJSON {
				return writeJSON(cmd.OutOrStdout(), out)
			}
			if len(out) == 0 {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), "No conflicts.")
				return err
			}
			tw := tabwriter.NewWriter(cmd.OutOrStdout(), 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "CONFIG\tKEY\tVALUE\tMACHINE\tTIME\tIN USE")
			for _, c := range out {
				for _, v := range c.Values {
					inUse := ""
					if v.InUse {
						inUse = "*"
					}
					fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", c.Config, c.Key, contenderValue(v), v.Machine, localTime(v.Time), inUse)
				}
			}
			return tw.Flush()
		},
	}
	flags.addRead(cmd)
	cmd.Flags().BoolVar(&reveal, "reveal", false, "show values")
	cmd.Flags().BoolVar(&asJSON, "json", false, "print as JSON")
	return cmd
}

func sortedConfigs(cfgs []project.Config) []project.Config {
	out := slices.Clone(cfgs)
	slices.SortFunc(out, func(a, b project.Config) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func (w *workspace) conflictJSON(cfg project.Config, c config.Conflict, reveal bool) conflictJSON {
	j := conflictJSON{Config: cfg.Name, Key: c.Key}
	for i, v := range c.Values {
		cj := contenderJSON{
			Change: v.Change.String(), Machine: w.machineName(v),
			Time: v.Clock.Time().Format(time.RFC3339Nano), Unset: v.Unset, InUse: i == 0,
		}
		if reveal && !v.Unset {
			value := v.Value
			cj.Value = &value
		}
		j.Values = append(j.Values, cj)
	}
	return j
}

// machineName names the author of v, or gives its fingerprint when the
// Project no longer lists it.
func (w *workspace) machineName(v config.Contender) string {
	if m, ok := w.proj.Machine(v.Author); ok {
		return m.Name
	}
	return fingerprint(v.Author)[:16]
}

func contenderValue(v contenderJSON) string {
	switch {
	case v.Unset:
		return "(unset)"
	case v.Value == nil:
		return masked
	}
	return oneLine(*v.Value)
}

func localTime(rfc3339 string) string {
	t, err := time.Parse(time.RFC3339Nano, rfc3339)
	if err != nil {
		return rfc3339
	}
	return t.Local().Format(time.DateTime)
}

func newSecretsResolveCmd(env Env) *cobra.Command {
	var flags secretsFlags
	var pick int
	var reveal bool
	cmd := &cobra.Command{
		Use:   "resolve <KEY> [value]",
		Short: "Settle a Conflict: keep one of the values or give a new one",
		Long: "Settle the Conflict on a key by writing a change on top of every value in\n" +
			"contention. --pick <n> keeps the nth value as `kith conflicts` lists it (1 is\n" +
			"the one in use); a value argument writes that value instead. With neither,\n" +
			"kith lists the values and asks.",
		Args: rangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			key := args[0]
			picked := cmd.Flags().Changed("pick")
			if picked && len(args) == 2 {
				return errors.New("give --pick or a new value, not both")
			}
			w, cfg, err := flags.open(env)
			if err != nil {
				return err
			}
			return w.resolve(cfg, key, func(c config.Conflict) (config.Op, error) {
				switch {
				case len(args) == 2:
					return config.Set{Key: key, Value: args[1]}, nil
				case picked:
					if pick < 1 || pick > len(c.Values) {
						return nil, fmt.Errorf("--pick %d: the conflict on %s has values 1 to %d", pick, key, len(c.Values))
					}
					return keep(c.Values[pick-1]), nil
				}
				return w.askResolution(cfg, c, reveal)
			})
		},
	}
	flags.add(cmd)
	cmd.Flags().IntVar(&pick, "pick", 0, "keep the `n`th value in contention, as kith conflicts lists them")
	cmd.Flags().BoolVar(&reveal, "reveal", false, "show the values when asking")
	return cmd
}

// resolve settles the Conflict on key of cfg by writing, on top of every
// value in contention, the op choose picks.
func (w *workspace) resolve(cfg project.Config, key string, choose func(config.Conflict) (config.Op, error)) error {
	st, err := w.writable(cfg)
	if err != nil {
		return err
	}
	c, ok := findConflict(st, key)
	if !ok {
		return w.noConflict(cfg, key)
	}
	op, err := choose(c)
	if err != nil {
		return err
	}
	ch, err := st.Write([]config.Op{op}, w.env.Now(), w.keys.Signing)
	if err != nil {
		return err
	}
	return w.store.Log(w.proj.ID, cfg.ID).Put(ch)
}

func findConflict(st *config.State, key string) (config.Conflict, bool) {
	for _, c := range st.Conflicts() {
		if c.Key == key {
			return c, true
		}
	}
	return config.Conflict{}, false
}

// noConflict explains why key of cfg has nothing to resolve: no Conflict,
// or one in the root Config the Branch config inherits it from.
func (w *workspace) noConflict(cfg project.Config, key string) error {
	if root, ok := w.proj.Config(cfg.Root); ok && cfg.IsBranch() {
		if rst, err := w.readConfig(root); err == nil {
			if _, ok := findConflict(rst, key); ok {
				return fmt.Errorf("the conflict on %s is in config %q, which %q inherits it from; run `kith secrets resolve %s -c %s`",
					key, root.Name, cfg.Name, key, root.Name)
			}
		}
	}
	return fmt.Errorf("no conflict on %s in config %q", key, cfg.Name)
}

// keep is the op that writes v again.
func keep(v config.Contender) config.Op {
	if v.Unset {
		return config.Unset{Key: v.Key}
	}
	return config.Set{Key: v.Key, Value: v.Value}
}

// askResolution lists the values of c on stderr and asks which to keep, or
// for a new one. There is no default: settling a Conflict is a choice.
func (w *workspace) askResolution(cfg project.Config, c config.Conflict, reveal bool) (config.Op, error) {
	env := w.env
	hint := fmt.Errorf("choose a value with --pick <n> (see `kith conflicts -c %s`) or give a new one: `kith secrets resolve %s <value> -c %s`", cfg.Name, c.Key, cfg.Name)
	if !env.interactive() {
		return nil, fmt.Errorf("no terminal to ask on; %w", hint)
	}
	fmt.Fprintf(env.Stderr, "Conflict on %s in config %q:\n", c.Key, cfg.Name)
	for i, v := range c.Values {
		j := w.conflictJSON(cfg, config.Conflict{Values: []config.Contender{v}}, reveal).Values[0]
		inUse := ""
		if i == 0 {
			inUse = " (in use)"
		}
		fmt.Fprintf(env.Stderr, "  %d) %s from %s at %s%s\n", i+1, contenderValue(j), j.Machine, localTime(j.Time), inUse)
	}
	fmt.Fprintln(env.Stderr, "  n) enter a new value")
	fmt.Fprintf(env.Stderr, "Keep which value [1-%d/n]: ", len(c.Values))
	line, err := readLine(env.Stdin)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	answer := strings.TrimSpace(line)
	switch {
	case answer == "":
		return nil, fmt.Errorf("no choice made; %w", hint)
	case strings.EqualFold(answer, "n"):
		v, err := askNewValue(env, c.Key)
		if err != nil {
			return nil, err
		}
		return config.Set{Key: c.Key, Value: v}, nil
	}
	n, err := strconv.Atoi(answer)
	if err != nil || n < 1 || n > len(c.Values) {
		return nil, fmt.Errorf("%q is not one of 1 to %d or n", answer, len(c.Values))
	}
	return keep(c.Values[n-1]), nil
}

// askNewValue reads a new value: a hidden line on a terminal, else the next
// line of stdin.
func askNewValue(env Env, key string) (string, error) {
	if f, ok := env.Stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		return readValue(env, key)
	}
	fmt.Fprintf(env.Stderr, "Value for %s: ", key)
	line, err := readLine(env.Stdin)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return strings.TrimSuffix(line, "\r"), nil
}
