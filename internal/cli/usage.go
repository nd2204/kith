package cli

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
)

// misuseError is a command line cobra rejects before the command runs: the
// wrong number of arguments, an unknown flag or subcommand, a flag value of
// the wrong type. kith prints it with the usage of cmd and exits 2; every
// other error is one line and exit 1.
type misuseError struct {
	cmd *cobra.Command
	msg string
}

func (e *misuseError) Error() string { return e.msg }

// misuse is a misuseError of cmd.
func misuse(cmd *cobra.Command, format string, a ...any) error {
	return &misuseError{cmd: cmd, msg: fmt.Sprintf(format, a...)}
}

// misuseUsage is the usage printed with a misuseError: the Use line, the
// subcommands and the flags, without the Long text --help shows.
const misuseUsage = `Usage:{{if .Runnable}}
  {{.UseLine}}{{end}}{{if .HasAvailableSubCommands}}
  {{.CommandPath}} [command]
Commands:{{range .Commands}}{{if .IsAvailableCommand}}
  {{rpad .Name .NamePadding}} {{.Short}}{{end}}{{end}}{{end}}{{if .HasAvailableLocalFlags}}
Flags:
{{.LocalFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}{{if .HasAvailableInheritedFlags}}
Global Flags:
{{.InheritedFlags.FlagUsages | trimTrailingWhitespaces}}{{end}}
Run '{{.CommandPath}} --help' for more.
`

// print writes e to w the way git and gh do: the error, then how the
// command is used.
func (e *misuseError) print(w io.Writer) {
	where := strings.TrimPrefix(e.cmd.CommandPath(), e.cmd.Root().Name())
	if where = strings.TrimSpace(where); where != "" {
		where += ": "
	}
	fmt.Fprintf(w, "kith: %s%s\n", where, e.msg)
	e.cmd.SetUsageTemplate(misuseUsage)
	fmt.Fprint(w, e.cmd.UsageString())
}

// flagMisuse is the FlagErrorFunc of every command: a flag cobra could not
// parse is a misuseError, in kith's words rather than pflag's.
func flagMisuse(cmd *cobra.Command, err error) error {
	var (
		unknown  *pflag.NotExistError
		noValue  *pflag.ValueRequiredError
		badValue *pflag.InvalidValueError
		syntax   *pflag.InvalidSyntaxError
	)
	switch {
	case errors.As(err, &unknown):
		return misuse(cmd, "unknown flag %s", dashed(unknown.GetSpecifiedName(), unknown.GetSpecifiedShortnames()))
	case errors.As(err, &noValue):
		return misuse(cmd, "%s needs a value", dashed(noValue.GetSpecifiedName(), noValue.GetSpecifiedShortnames()))
	case errors.As(err, &badValue):
		f := badValue.GetFlag()
		return misuse(cmd, "invalid value %q for --%s: want %s", badValue.GetValue(), f.Name, f.Value.Type())
	case errors.As(err, &syntax):
		return misuse(cmd, "bad flag syntax %s", syntax.GetSpecifiedFlag())
	}
	return misuse(cmd, "%v", err)
}

// dashed spells a flag as it was typed: -z when it came in a group of
// shorthands such as -xz, --name otherwise.
func dashed(name, shorthands string) string {
	if shorthands != "" {
		return "-" + name
	}
	return "--" + name
}

// Positional argument validators. They stand in for cobra's so that a wrong
// count is a misuseError that names what is missing or extra.

func noArgs(cmd *cobra.Command, args []string) error { return argsBetween(0, 0)(cmd, args) }

func exactArgs(n int) cobra.PositionalArgs { return argsBetween(n, n) }

func rangeArgs(min, max int) cobra.PositionalArgs { return argsBetween(min, max) }

func maximumArgs(n int) cobra.PositionalArgs { return argsBetween(0, n) }

// argsBetween accepts min to max arguments.
func argsBetween(min, max int) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if len(args) < min {
			return misuse(cmd, "missing %s", missing(cmd, len(args), min))
		}
		if len(args) > max && cmd.HasAvailableSubCommands() {
			return unknownCommand(cmd, args[max])
		}
		if len(args) > max {
			return misuse(cmd, "unexpected argument %q", args[max])
		}
		return nil
	}
}

// unknownCommand is name given where cmd wants one of its subcommands.
func unknownCommand(cmd *cobra.Command, name string) error {
	if near := cmd.SuggestionsFor(name); len(near) > 0 {
		return misuse(cmd, "unknown command %q; did you mean %q?", name, near[0])
	}
	return misuse(cmd, "unknown command %q", name)
}

// asMisuse makes err, from checking the arguments of c, a misuseError: the
// validators cobra brings with its own commands, such as `completion bash`,
// return plain errors.
func asMisuse(c *cobra.Command, err error) error {
	var m *misuseError
	if err == nil || errors.As(err, &m) {
		return err
	}
	return misuse(c, "%v", err)
}

// guardMisuse makes every argument check of the tree under root a misuse,
// and makes a subcommand it lacks a misuse of every command that only
// groups others, such as `kith projects`. cobra shows the help of such a
// command whatever follows it, so that check runs where the help would.
func guardMisuse(root *cobra.Command, call *invocation) {
	var walk func(*cobra.Command)
	walk = func(c *cobra.Command) {
		if !c.Runnable() && c.HasSubCommands() {
			c.Args = noArgs
		}
		if check := c.Args; check != nil {
			c.Args = func(c *cobra.Command, args []string) error {
				return asMisuse(c, check(c, args))
			}
		}
		c.SuggestionsMinimumDistance = 2
		for _, sub := range c.Commands() {
			walk(sub)
		}
	}
	walk(root)
	help := root.HelpFunc()
	root.SetHelpFunc(func(c *cobra.Command, args []string) {
		asked, _ := c.Flags().GetBool("help")
		if !c.Runnable() && !asked {
			if err := c.ValidateArgs(c.Flags().Args()); err != nil {
				call.misuse = err
				return
			}
		}
		help(c, args)
	})
}

// missing names the arguments from the given-th up to the min-th, as the
// command's Use line spells them.
func missing(cmd *cobra.Command, given, min int) string {
	ops := operands(cmd.Use)
	if len(ops) < min {
		return "argument"
	}
	return strings.Join(ops[given:min], " ")
}

// operands are the positional arguments in a Use line, in order: "<KEY>"
// and "[value]" in "set <KEY> [value]". Flags, bracketed or not, are left
// out.
func operands(use string) []string {
	var out []string
	for _, w := range words(use)[1:] {
		if !strings.HasPrefix(strings.TrimLeft(w, "[("), "-") {
			out = append(out, w)
		}
	}
	return out
}

// words splits a Use line at the spaces outside brackets, so "(<a> | --b)"
// is one word.
func words(use string) []string {
	var out []string
	depth, start := 0, 0
	for i, r := range use {
		switch r {
		case '[', '(', '<':
			depth++
		case ']', ')', '>':
			depth--
		case ' ':
			if depth == 0 {
				if i > start {
					out = append(out, use[start:i])
				}
				start = i + 1
			}
		}
	}
	if start < len(use) {
		out = append(out, use[start:])
	}
	return out
}
