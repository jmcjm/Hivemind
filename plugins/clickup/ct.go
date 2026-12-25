package clickup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"
)

// exitError ends a ct command with an exit status; its message, when there is one, has been printed.
type exitError struct{ code int }

func (e exitError) Error() string { return fmt.Sprintf("exit status %d", e.code) }

// ctEnv is what a ct subcommand works with.
type ctEnv struct {
	p     *Plugin
	ctx   context.Context
	cfg   *Config
	c     *Client
	out   io.Writer
	err   io.Writer
	front string // the caller's front: HIVE_FRONT, "default" without one
	drone string // the caller: HIVE_DRONE
}

// die prints "clickup: <message>" and ends the command with exit status 1.
func (e *ctEnv) die(format string, a ...any) error {
	say(e.err, format, a...)
	return exitError{1}
}

// say prints a "clickup: " line on stderr.
func (e *ctEnv) say(format string, a ...any) { say(e.err, format, a...) }

// need reads the token, or ends the command: ClickUp unreachable.
func (e *ctEnv) need() error {
	if err := e.c.Ready(); err != nil {
		e.say("%v", err)
		return e.die("ClickUp unreachable")
	}
	return nil
}

// frontTag is the tag of the caller's front.
func (e *ctEnv) frontTag() (string, error) {
	t, err := e.cfg.FrontTag(e.front)
	if err != nil {
		return "", e.die("%v", err)
	}
	return t, nil
}

// Command runs `hc-hive ct …`: args are hive-clickup's arguments, "ct" first.
func (p *Plugin) Command(ctx context.Context, args []string) int {
	if len(args) == 0 || args[0] != "ct" {
		fmt.Fprintln(p.Stderr, "usage: hc-hive ct <command> … (hc-hive ct help)")
		return 2
	}
	args = args[1:]
	sub := ""
	if len(args) > 0 {
		sub, args = args[0], args[1:]
	}
	switch sub {
	case "", "help", "-h", "--help":
	default:
		if _, known := ctCommands[sub]; known {
			cfg, err := LoadConfig(p.HiveDir)
			if err != nil {
				say(p.Stderr, "%v", err)
				return 1
			}
			e := &ctEnv{p: p, ctx: ctx, cfg: cfg, c: p.client(cfg), out: p.Stdout, err: p.Stderr,
				front: p.Getenv("HIVE_FRONT"), drone: p.Getenv("HIVE_DRONE")}
			if e.front == "" {
				e.front = "default"
			}
			err = ctCommands[sub](e, args)
			var x exitError
			switch {
			case err == nil:
				return 0
			case errors.As(err, &x):
				return x.code
			default:
				say(p.Stderr, "%v", err)
				return 1
			}
		}
	}
	tpl := defaultDescSections
	if cfg, err := LoadConfig(p.HiveDir); err == nil {
		tpl = strings.ReplaceAll(cfg.DescTemplate(), "\n", " / ")
	} else {
		tpl = "## " + strings.ReplaceAll(tpl, "|", " / ## ")
	}
	fmt.Fprintf(p.Stdout, ctHelp, filepath.Join(p.HiveDir, "clickup"), tpl)
	if sub == "" || sub == "help" || sub == "-h" || sub == "--help" {
		return 0
	}
	return 1
}

// ctCommands are the ct subcommands; each gets its arguments after the subcommand's name.
var ctCommands = map[string]func(e *ctEnv, args []string) error{}

const ctHelp = `hc-hive ct — the swarm's ClickUp tasks (configured in config and taxonomy.tsv in %s).
Every task has one front, one area and at least one module.
  hc-hive ct find <words> [--module M] [--area A] [--front F] [--closed]   candidates by name
  hc-hive ct new --area A --module M[,M] --name "..." --desc FILE|--desc-text TEXT [--type T] [--parent ID]
              [--status S] [--not-dup ID,...]   create in the caller's front; refuses while similar
                                      tasks exist and without a description, written in sections:
                                      %s
  hc-hive ct show <id>                   status, tags, parent, subtasks, PRs, description, latest comments
  hc-hive ct set <id> [--status S] [--comment TEXT|@FILE] [--desc FILE|--desc-text TEXT] [--area A]
              [--module +M,-M] [--type T|none] [--parent ID] [--front F]   --desc replaces the
                                      description; --front hands the task to another front
  hc-hive ct check --module M[,M] [--impact M[,M]] [--task ID]   collisions with tasks in progress
  hc-hive ct apply <file.tsv> [--yes]    bulk changes (id, front, area, modules, parent, current status,
                                      new status, comment); a dry run unless --yes
  hc-hive ct stale [--yes]               tasks left lying in testing or on hold (rules in the config);
                                      a dry run unless --yes, a person's task only listed
  hc-hive ct todo <id> "<item>" [--checklist NAME]   an item on the task's checklist (created if missing)
  hc-hive ct sync                       refresh the cache, create the taxonomy's missing tags
  hc-hive ct sync --dry-run             every write clickup-sync would make now (ClickUp requests,
                                      letters, state file lines), printed; nothing is written
  hc-hive ct ack <drone> --manual "<reason>"   a report clickup-sync could not apply, settled by hand
  hc-hive ct decision new --name "<question>" [--task ID] [--desc FILE] [--front F]
                                      a decision the owner is asked for, on the decision list,
                                      numbered D-<n> by hc-hive
  hc-hive ct decision answer <D-n|id> --comment TEXT|@FILE   the answer, noted on the linked task too
                                      (from waiting or info)
  hc-hive ct decision info <D-n|id> [--add TEXT|@FILE] [--desc FILE]   what the owner asked to add to a
                                      decision in info, appended to its description as a section
                                      (--comment: the old name of --add); --desc replaces the
                                      description; one line of a comment; back to waiting
  hc-hive ct decision list [--front F|--all] [--open|--info]   the caller's front's decisions, oldest first;
                                      --open waiting and info, --info only those the owner wants more on
  hc-hive ct decision number [--yes]     numbers the decisions without a number; a dry run unless --yes
`
