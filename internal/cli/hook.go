package cli

import (
	"context"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/hooks"
	"github.com/jmcjm/Hivemind/internal/paths"
)

// hookCmd is `hive hook <name> [args]`: the Claude Code hooks of the swarm. Settings files and the
// shims that replace the bash hook scripts run it; the payload comes on stdin.
//
// It runs without the root's setup: herdr need not be on PATH (a hook outside herdr exits 0
// quietly), and the front is not resolved and exported, because the hooks scope themselves and
// HIVE_FRONT set by the setup would narrow that scoping to one front.
func hookCmd(app *App) *cobra.Command {
	c := &cobra.Command{
		Use:   "hook <name> [args]",
		Short: "run one of the swarm's Claude Code hooks (payload on stdin)",
		Long: "Runs a Claude Code hook: " + strings.Join(hooks.Names(), ", ") + ".\n" +
			"The coordinator hooks exit 0 and print nothing outside a registered coordinator session.",
		Hidden: true,
		// Arguments are the hook's own (drone-ping done|decision), never hive flags.
		DisableFlagParsing: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) == 0 || args[0] == "" {
				return &ExitError{Code: 1, Msg: "usage: hive hook <name> [args] — hooks: " + strings.Join(hooks.Names(), ", ")}
			}
			// hc-hive sessions carry hooks of their own; the global ones are today's hive's.
			if v, _ := app.Config.Env(paths.HCHiveRoleEnv); v != "" {
				return nil
			}
			exe, _ := os.Executable()
			e := &hooks.Env{
				Cfg:      app.Config,
				Herdr:    app.Herdr,
				SkillDir: SkillDir(),
				Exe:      exe,
				ArmText:  WatchArm,
				Plugins:  app.Plugins(),
				Stdin:    cmd.InOrStdin(),
				Stdout:   cmd.OutOrStdout(),
				Stderr:   cmd.ErrOrStderr(),
			}
			if code := hooks.Run(context.Background(), e, args[0], args[1:]); code != 0 {
				return &ExitError{Code: code}
			}
			return nil
		},
		ValidArgsFunction: func(_ *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
			if len(args) > 0 {
				return nil, cobra.ShellCompDirectiveNoFileComp
			}
			return hooks.Names(), cobra.ShellCompDirectiveNoFileComp
		},
	}
	markSkipSetup(c)
	return c
}
