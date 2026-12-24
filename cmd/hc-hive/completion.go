package main

import (
	"io"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/hc/hive"
	"github.com/jmcjm/Hivemind/internal/plugin"
)

// Shell completion: 'hc-hive completion bash|zsh|fish' prints a script that asks 'hc-hive
// __complete' on every Tab, so it never goes stale. Candidates come from the files only (see
// internal/hc/hive/complete.go); the core and the plugins are never asked.

const noFiles = cobra.ShellCompDirectiveNoFileComp

// candidates are the words one position takes, for the front the command line acts on.
type candidates func(e *hive.Env) []string

func words(ws ...string) candidates { return func(*hive.Env) []string { return ws } }

// offer answers a Tab with g's words.
func offer(c *cobra.Command, g candidates) ([]cobra.Completion, cobra.ShellCompDirective) {
	e, err := hive.LoadReadOnly(os.Getenv, io.Discard, io.Discard)
	if err != nil {
		return nil, noFiles
	}
	f := c.Flag("front")
	e.CompleteFront(f.Value.String(), f.Changed)
	return g(e), noFiles
}

// positions completes argument i with gens[i]; a nil entry is a file name, and a position past
// the end takes nothing.
func positions(gens ...candidates) cobra.CompletionFunc {
	return func(c *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
		switch {
		case len(args) >= len(gens):
			return nil, noFiles
		case gens[len(args)] == nil:
			return nil, cobra.ShellCompDirectiveDefault
		}
		return offer(c, gens[len(args)])
	}
}

// gateWords completes gate, whose first words pick what it does.
func gateWords(c *cobra.Command, args []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
	line := strings.Join(args, " ")
	switch {
	case line == "":
		return offer(c, words("enter", "release", "status", "queue", "force-release"))
	case line == "queue":
		return offer(c, words("list", "set", "pop", "clear"))
	case line == "force-release", line == "queue set", strings.HasPrefix(line, "queue set "):
		return offer(c, (*hive.Env).DroneNames)
	}
	return nil, noFiles
}

// completions adds the completion command and gives every command and flag its candidates.
// A flag left out here would complete file names.
func completions(root *cobra.Command) {
	root.InitDefaultCompletionCmd()
	flag := func(c *cobra.Command, name string, g candidates) {
		_ = c.RegisterFlagCompletionFunc(name, func(c *cobra.Command, _ []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
			if g == nil {
				return nil, noFiles
			}
			return offer(c, g)
		})
	}
	flag(root, "front", (*hive.Env).FrontNames)
	var walk func(c *cobra.Command, path string)
	walk = func(c *cobra.Command, path string) {
		switch path {
		case "task":
			c.ValidArgsFunction = positions((*hive.Env).DroneNames, nil)
			flag(c, "account", (*hive.Env).AccountNames)
			flag(c, "engine", words(hive.Engines...))
			flag(c, "on", (*hive.Env).MachineNames)
			_ = c.MarkFlagDirname("cwd")
		case "send":
			c.ValidArgsFunction = positions((*hive.Env).SendTargets)
		case "move":
			c.ValidArgsFunction = positions((*hive.Env).DroneNames, (*hive.Env).FrontNames)
		case "rename":
			c.ValidArgsFunction = positions((*hive.Env).DroneNames)
		case "adopt":
			c.ValidArgsFunction = cobra.NoFileCompletions
		case "accounts":
			c.ValidArgsFunction = func(c *cobra.Command, _ []string, _ string) ([]cobra.Completion, cobra.ShellCompDirective) {
				if !c.Flags().Changed("refresh") {
					return nil, noFiles
				}
				return offer(c, (*hive.Env).AccountNames)
			}
		case "gate":
			c.ValidArgsFunction = gateWords
		case "hook":
			c.ValidArgsFunction = positions(words("coord-ear", "coord-session", "drone-ear", "drone-stop", "drone-event", "drone-deny", "resume"))
		case "drone-run":
			c.ValidArgsFunction = positions((*hive.Env).DroneNames)
		case "plugin run":
			c.ValidArgsFunction = positions(func(e *hive.Env) []string { return plugin.Names(e.Cfg) })
		case "coord-start":
			c.ValidArgsFunction = cobra.NoFileCompletions
			flag(c, "engine", words(hive.CoordEngines...))
		case "inbox", "guide", "install", "version", "state", "plugin", "outpost":
			c.ValidArgsFunction = cobra.NoFileCompletions
		}
		for _, name := range []string{"model", "remote-control", "body", "kind"} {
			if c.Flags().Lookup(name) != nil {
				flag(c, name, nil)
			}
		}
		for _, s := range c.Commands() {
			if s.Name() != "completion" && s.Name() != "help" {
				walk(s, strings.TrimSpace(path+" "+s.Name()))
			}
		}
	}
	walk(root, "")
}
