package main

import (
	"bytes"
	"context"
	"os"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/hc/hive"
	"github.com/jmcjm/Hivemind/internal/install"
)

// installCmd is `hc-hive install`. See install.RunHC.
func installCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "install",
		Short: "install this hc-hive on the machine (binary, completion, app panel, systemd timers)",
		Long: "Installs this binary as ~/.local/bin/hc-hive, keeping the one it replaces as hc-hive.prev, with bash\n" +
			"and zsh completion and, where the Herdr app is set up, its hive panel. A panel file you edited is\n" +
			"left as it is. A systemd user timer runs hc-hive clean once a day (HIVE_CLEAN_TIMER in hive.conf), and\n" +
			"the jobs of the plugins in hive.conf (HIVE_PLUGINS) get timers too, all named hc-hive-*;\n" +
			"run install again after a change there. No Claude Code settings and no CLAUDE.md are touched: hc-hive\n" +
			"passes its hooks to the sessions it starts. Running it again changes nothing that is already in place.",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			e, err := hive.LoadReadOnly(os.Getenv, c.OutOrStdout(), c.ErrOrStderr())
			if err != nil {
				return err
			}
			var bashC, zshC bytes.Buffer
			if err := c.Root().GenBashCompletionV2(&bashC, true); err != nil {
				return err
			}
			if err := c.Root().GenZshCompletion(&zshC); err != nil {
				return err
			}
			err = install.RunHC(context.Background(), install.Options{
				Home:       e.Machine.Home,
				HiveDir:    e.Shared.Dir,
				HCDir:      e.Machine.Dir,
				Plugins:    e.Plugins(),
				Exe:        e.Exe,
				Completion: map[string][]byte{"bash": bashC.Bytes(), "zsh": zshC.Bytes()},
				Out:        c.OutOrStdout(),
				Err:        c.ErrOrStderr(),
			})
			if err != nil {
				return hive.Die("install: %v", err)
			}
			return nil
		},
	}
}
