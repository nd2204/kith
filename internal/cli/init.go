package cli

import (
	"fmt"
	"io"

	"github.com/spf13/cobra"

	"github.com/nd2204/kith/internal/machine"
)

func newInitCmd(env Env) *cobra.Command {
	var name string
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Make this computer a kith Machine",
		Long: "Generate this computer's key pair and give it a Machine name.\n" +
			"Running it again only prints the fingerprint.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			dir, err := env.dataDir()
			if err != nil {
				return err
			}
			host, _ := env.Hostname() // no hostname: Slugify falls back to "machine"
			res, err := machine.Init(dir, env.Keyring, machine.InitOptions{Name: name, Hostname: host})
			if err != nil {
				return err
			}
			if !res.Created {
				fmt.Fprintf(cmd.ErrOrStderr(), "Machine %q already initialized.\n", res.Machine.Name)
				_, err = fmt.Fprintf(cmd.OutOrStdout(), "fingerprint: %s\n", res.Machine.Fingerprint)
				return err
			}
			warnKeyFile(cmd.ErrOrStderr(), res)
			if _, err := fmt.Fprintf(cmd.OutOrStdout(), "name:        %s\nfingerprint: %s\n",
				res.Machine.Name, res.Machine.Fingerprint); err != nil {
				return err
			}
			env.offerAgent()
			return nil
		},
	}
	cmd.Flags().StringVar(&name, "name", "", "Machine name (default: this computer's hostname as a slug)")
	return cmd
}

// warnKeyFile tells the user when Init had to keep the private key in a file.
func warnKeyFile(w io.Writer, res machine.InitResult) {
	if f := res.KeyFile; f != nil {
		fmt.Fprintf(w, "warning: OS keyring unavailable (%v); private key stored in %s, readable only by you\n",
			f.Reason, f.Path)
	}
}
