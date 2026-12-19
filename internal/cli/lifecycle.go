package cli

import (
	"context"
	"errors"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/engine"
	// The engines register themselves.
	_ "github.com/jmcjm/Hivemind/internal/engine/claude"
	_ "github.com/jmcjm/Hivemind/internal/engine/codex"
	_ "github.com/jmcjm/Hivemind/internal/engine/opencode"
	"github.com/jmcjm/Hivemind/internal/spawn"
)

// lifecycle is the environment of the drone lifecycle commands.
func (app *App) lifecycle(cmd *cobra.Command) *spawn.Env {
	acc := app.Accounts()
	acc.Stderr = cmd.ErrOrStderr()
	return &spawn.Env{Cfg: app.Config, Front: app.Front, Herdr: app.Herdr, Accounts: acc,
		SkillDir: SkillDir(), Plugins: app.Plugins(), Out: cmd.OutOrStdout(), Err: cmd.ErrOrStderr()}
}

// exit maps a lifecycle error to the process exit: 1, with "hive: <msg>" when it has a message.
func exit(err error) error {
	var se *spawn.Error
	if errors.As(err, &se) {
		return &ExitError{Code: 1, Msg: se.Msg}
	}
	return err
}

func usageErr(msg string) error { return &ExitError{Code: 1, Msg: msg} }

func accountFlag(app *App, c *cobra.Command, p *string) {
	c.Flags().StringVar(p, "account", "", "the Claude Code account (~/.claude-<name>; default: the default account)")
	_ = c.RegisterFlagCompletionFunc("account", func(cmd *cobra.Command, _ []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return accountCandidates(app, cmd)
	})
}

func spawnCmd(app *App) *cobra.Command {
	var cwd, account, eng, model string
	var resume, force bool
	c := &cobra.Command{
		Use:   "spawn <name> [--cwd PATH] [--account NAME] [--force] [--engine NAME] [--model PROVIDER/MODEL]",
		Short: "new drone",
		Long: "Starts a drone: a tab in the coordinator's workspace (HIVE_DRONE_LAYOUT=workspace: a workspace of\n" +
			"its own). Without --account it lands on the account with room (accounts.conf); a named account\n" +
			"without room is refused unless --force.\n" +
			"--engine picks the agent (default HIVE_ENGINE, else claude). A drone of another engine than claude\n" +
			"needs --model (or HIVE_<ENGINE>_MODEL, e.g. HIVE_OPENCODE_MODEL); claude drones run HIVE_MODEL.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || args[0] == "" {
				return usageErr("usage: hive spawn <name> [--cwd PATH] [--account NAME]")
			}
			if len(args) > 1 {
				return usageErr("unknown argument: " + args[1])
			}
			e := app.lifecycle(cmd)
			given := cmd.Flags().Changed("account")
			if !given {
				account = app.Config.String("HIVE_ACCOUNT", "")
			}
			if !cmd.Flags().Changed("cwd") {
				cwd = app.Config.Home
			}
			stop := e.Accounts.Sessions.OnSignal(nil)
			defer stop()
			return exit(e.Spawn(context.Background(), spawn.Options{Name: args[0], Cwd: cwd, Account: account,
				AccountGiven: given, Resume: resume, Force: force, Engine: eng, Model: model}))
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}
	c.Flags().StringVar(&cwd, "cwd", "", "the drone's working directory (default $HOME)")
	_ = c.MarkFlagDirname("cwd")
	accountFlag(app, c, &account)
	c.Flags().BoolVar(&resume, "resume", false, "resume the drone's recorded session")
	_ = c.Flags().MarkHidden("resume")
	c.Flags().BoolVar(&force, "force", false, "start on a named account without room")
	c.Flags().StringVar(&eng, "engine", "", "the agent the drone runs (default HIVE_ENGINE, else claude)")
	_ = c.RegisterFlagCompletionFunc("engine", func(*cobra.Command, []string, string) ([]cobra.Completion, cobra.ShellCompDirective) {
		return engine.Names(), cobra.ShellCompDirectiveNoFileComp
	})
	c.Flags().StringVar(&model, "model", "", "the model of a drone of another engine than claude (<provider>/<model> for opencode)")
	_ = c.RegisterFlagCompletionFunc("model", cobra.NoFileCompletions)
	return c
}

func taskCmd(app *App) *cobra.Command {
	c := &cobra.Command{
		Use:   "task <name> <file|->",
		Short: "send a brief to a drone",
		Long: "Installs a brief (a file, or stdin for -) with the reporting protocol appended and points the\n" +
			"drone at it. The brief needs a 'Rules: <blocks>' line (blocks from ~/.herdr-hive/rules) or a\n" +
			"'## Boundaries' section; 'Context: large|off|<N>' sets the drone's context limit for the task.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || args[0] == "" {
				return usageErr("usage: hive task <name> <file|->")
			}
			if len(args) < 2 || args[1] == "" {
				return usageErr("missing brief")
			}
			return exit(app.lifecycle(cmd).Task(context.Background(), args[0], args[1], cmd.InOrStdin()))
		},
		ValidArgsFunction: Positional(app, nil, drones, files),
	}
	c.Flags().SetInterspersed(false)
	return c
}

func sayCmd(app *App) *cobra.Command {
	c := &cobra.Command{
		Use:   "say <name> <text|->",
		Short: "ad-hoc message to a drone",
		Long:  "Types the text (the rest of the line, or stdin for -) into the drone's prompt.",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || args[0] == "" {
				return usageErr("usage: hive say <name> <text|->")
			}
			return exit(app.lifecycle(cmd).Say(context.Background(), args[0], args[1:], cmd.InOrStdin()))
		},
		ValidArgsFunction: Positional(app, nil, drones),
	}
	// The text is free: "-x" or "--" in it is not a flag (Review Focus 1).
	c.Flags().SetInterspersed(false)
	return c
}

func clearCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "clear <name>",
		Short: "clear a drone's input field",
		Long:  "Clears text a human left in the drone's input field (ctrl+u).",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || args[0] == "" {
				return usageErr("usage: hive clear <name>")
			}
			return exit(app.lifecycle(cmd).Clear(context.Background(), args[0]))
		},
		ValidArgsFunction: Positional(app, nil, drones),
	}
}

func killCmd(app *App) *cobra.Command {
	var purge bool
	c := &cobra.Command{
		Use:   "kill <name> [--purge]",
		Short: "kill a drone",
		Long: "Closes a living drone's tab and keeps its directory (its report); a dead one is archived and\n" +
			"removed. --purge removes it with its mailbox and history, without an archive.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || args[0] == "" {
				return usageErr("usage: hive kill <name> [--purge]")
			}
			return exit(app.lifecycle(cmd).Kill(context.Background(), args[0], purge))
		},
		ValidArgsFunction: Positional(app, nil, drones),
	}
	c.Flags().BoolVar(&purge, "purge", false, "remove without an archive")
	return c
}

func pruneCmd(app *App) *cobra.Command {
	var purge, dry bool
	c := &cobra.Command{
		Use:   "prune [--purge] [--dry-run] [name...]",
		Short: "clear out dead drones",
		Long:  "Archives and removes the dead drones (all, or the named ones); --purge skips the archive.",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			return exit(app.lifecycle(cmd).Prune(context.Background(), args, purge, dry))
		},
		ValidArgsFunction: Positional(app, drones),
	}
	c.Flags().BoolVar(&purge, "purge", false, "remove without an archive")
	c.Flags().BoolVar(&dry, "dry-run", false, "only say what would go")
	return c
}

func renameCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "rename <old> <new>",
		Short: "rename a drone",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || args[0] == "" {
				return usageErr("usage: hive rename <old> <new>")
			}
			if len(args) < 2 || args[1] == "" {
				return usageErr("missing new name")
			}
			return exit(app.lifecycle(cmd).Rename(context.Background(), args[0], args[1]))
		},
		ValidArgsFunction: Positional(app, nil, drones),
	}
}

func reviveCmd(app *App) *cobra.Command {
	var account string
	c := &cobra.Command{
		Use:   "revive <name> [--account NAME]",
		Short: "resurrect a drone with its history",
		Long: "Restarts a drone with --resume, its conversation history intact, on the account it ran on\n" +
			"(--account moves it; with accounts.conf it moves off an account without room).",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || args[0] == "" {
				return usageErr("usage: hive revive <name> [--account NAME]")
			}
			if len(args) > 1 {
				return usageErr("unknown argument: " + args[1])
			}
			e := app.lifecycle(cmd)
			stop := e.Accounts.Sessions.OnSignal(nil)
			defer stop()
			return exit(e.Revive(context.Background(), args[0], account, cmd.Flags().Changed("account")))
		},
		ValidArgsFunction: Positional(app, nil, drones),
	}
	accountFlag(app, c, &account)
	return c
}

func adoptCmd(app *App) *cobra.Command {
	var account string
	c := &cobra.Command{
		Use:   "adopt <name> <pane_id> [--account NAME]",
		Short: "pull an outside Claude Code into the swarm",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || args[0] == "" {
				return usageErr("usage: hive adopt <name> <pane_id> [--account NAME]")
			}
			if len(args) < 2 || args[1] == "" {
				return usageErr("missing pane_id")
			}
			if len(args) > 2 {
				return usageErr("unknown argument: " + args[2])
			}
			return exit(app.lifecycle(cmd).Adopt(context.Background(), args[0], args[1], account))
		},
		ValidArgsFunction: cobra.NoFileCompletions,
	}
	accountFlag(app, c, &account)
	return c
}

func unblockCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "unblock <name>",
		Short: "answer the dialog a drone is stuck on",
		Long:  "Answers a trust, consent or resume dialog; a permission dialog is a decision and is refused.",
		Args:  cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || args[0] == "" {
				return usageErr("usage: hive unblock <name>")
			}
			return exit(app.lifecycle(cmd).Unblock(context.Background(), args[0]))
		},
		ValidArgsFunction: Positional(app, nil, drones),
	}
}

func moveCmd(app *App) *cobra.Command {
	var force bool
	c := &cobra.Command{
		Use:   "move <drone> <front> [--force]",
		Short: "hand a drone to another front",
		Long: "Moves a drone with its directory and mailbox to another front; a living one is restarted there\n" +
			"with --resume (--force also when it is working).",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) != 2 {
				return usageErr("usage: hive move <drone> <front> [--force]")
			}
			return exit(app.lifecycle(cmd).Move(context.Background(), args[0], args[1], force))
		},
		ValidArgsFunction: Positional(app, nil, drones, fronts),
	}
	c.Flags().BoolVar(&force, "force", false, "move a working drone too")
	return c
}

func ctxCmd(app *App) *cobra.Command {
	return &cobra.Command{
		Use:   "ctx <name> [allow [<limit>|off]]",
		Short: "a drone's context and its limit",
		Long: "Shows a drone's context at its last turn end and its limit; 'allow' lets a drone held at its\n" +
			"limit go on, with the given limit (800k, 800000, off) or its context plus 200k.",
		Args: cobra.ArbitraryArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 || args[0] == "" {
				return usageErr("usage: hive ctx <name> [allow [<limit>|off]]")
			}
			allow := len(args) > 1 && args[1] != ""
			if allow && args[1] != "allow" {
				return usageErr("usage: hive ctx <name> [allow [<limit>|off]]")
			}
			value := ""
			if len(args) > 2 {
				value = args[2]
			}
			return exit(app.lifecycle(cmd).Ctx(context.Background(), args[0], allow, value))
		},
		ValidArgsFunction: Positional(app, nil, drones, static("allow")),
	}
}

func lifecycleCmds(app *App) []*cobra.Command {
	return []*cobra.Command{spawnCmd(app), taskCmd(app), sayCmd(app), clearCmd(app), killCmd(app), pruneCmd(app),
		renameCmd(app), reviveCmd(app), adoptCmd(app), unblockCmd(app), moveCmd(app), ctxCmd(app)}
}
