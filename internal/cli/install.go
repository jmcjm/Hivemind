package cli

import (
	"bytes"
	"context"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/install"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// installCmd is `hive install [--managed]`: puts this binary, its data files, the hook shims,
// completion and the systemd units on the machine. See internal/install.
func installCmd(app *App) *cobra.Command {
	var managed bool
	var stage string
	c := &cobra.Command{
		Use:   "install [--managed]",
		Short: "install this hive on the machine (skill files, hook shims, completion, timers)",
		Long: "Installs this binary as ~/.claude/skills/hivemind/hive (linked from ~/.local/bin/hive) with its\n" +
			"data files, hook shims, bash and zsh completion and the systemd timers. Without --managed it also\n" +
			"checks herdr, runs herdr's Claude Code integration, wires the coordinator hooks into\n" +
			"~/.claude/settings.json and adds the Hivemind section to ~/.claude/CLAUDE.md. --managed is for a\n" +
			"machine whose settings and CLAUDE.md come from chezmoi: it leaves them alone. Running it again\n" +
			"changes nothing that is already in place.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			exe, err := os.Executable()
			if err != nil {
				return &ExitError{Code: 1, Msg: "install: cannot find the running binary: " + err.Error()}
			}
			if r, err := filepath.EvalSymlinks(exe); err == nil {
				exe = r
			}
			if stage != "" {
				if err := install.Stage(exe, stage); err != nil {
					return &ExitError{Code: 1, Msg: "install: " + err.Error()}
				}
				return nil
			}
			var bashC, zshC bytes.Buffer
			root := cmd.Root()
			if err := root.GenBashCompletionV2(&bashC, true); err != nil {
				return err
			}
			if err := root.GenZshCompletion(&zshC); err != nil {
				return err
			}
			m := paths.NewMachine(app.Config)
			sc, _ := app.Config.Get("HIVE_SYSTEMCTL")
			err = install.Run(context.Background(), install.Options{
				Managed:    managed,
				Home:       m.Home,
				HiveDir:    m.Dir,
				Exe:        exe,
				Completion: map[string][]byte{"bash": bashC.Bytes(), "zsh": zshC.Bytes()},
				Systemctl:  sc,
				Plugins:    app.Plugins(),
				Out:        cmd.OutOrStdout(),
				Err:        cmd.ErrOrStderr(),
			})
			if err != nil {
				return &ExitError{Code: 1, Msg: "install: " + err.Error()}
			}
			return nil
		},
	}
	c.Flags().BoolVar(&managed, "managed", false, "settings.json and CLAUDE.md belong to chezmoi: leave them, and skip the herdr checks")
	c.Flags().StringVar(&stage, "stage", "", "only write a test stage for the suites (binary, data files, hook shims) into DIR")
	_ = c.Flags().MarkHidden("stage")
	_ = c.MarkFlagDirname("stage")
	markSkipSetup(c)
	return c
}
