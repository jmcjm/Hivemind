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
			"run install again after a change there. Once nothing of the classic hive is installed any more, its data in\n" +
			"~/.herdr-hive (accounts, rules, settings, style files, plugins) is taken over into ~/.hc-hive.\n" +
			"No Claude Code settings and no CLAUDE.md are touched: hc-hive passes its hooks to the sessions it\n" +
			"starts. Running it again changes nothing that is already in place.",
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			var bashC, zshC bytes.Buffer
			if err := c.Root().GenBashCompletionV2(&bashC, true); err != nil {
				return err
			}
			if err := c.Root().GenZshCompletion(&zshC); err != nil {
				return err
			}
			err := install.RunHC(context.Background(), install.Options{
				Home:       os.Getenv("HOME"),
				HiveDir:    os.Getenv("HIVE_SHARED_DIR"),
				Exe:        hive.SelfPath(),
				Completion: map[string][]byte{"bash": bashC.Bytes(), "zsh": zshC.Bytes()},
				Out:        c.OutOrStdout(),
				Err:        c.ErrOrStderr(),
				// After the binary, so that a takeover that fails leaves the new one installed; before the rest,
				// which goes by the settings and plugins it brings along.
				AfterBinary: func(o *install.Options) error {
					if err := install.TakeOver(*o); err != nil {
						return err
					}
					e, err := hive.LoadReadOnly(os.Getenv, o.Out, o.Err)
					if err != nil {
						return err
					}
					o.HCDir, o.Plugins = e.Machine.Dir, e.Plugins()
					return nil
				},
			})
			if err != nil {
				return hive.Die("install: %v", err)
			}
			return nil
		},
	}
}
