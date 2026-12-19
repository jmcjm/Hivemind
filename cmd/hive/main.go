// Command hive commands a swarm of Claude Code agents in herdr.
//
// This is the Go build, being written alongside the bash hive (skill/hive), which stays the
// shipped tool until the cutover.
package main

import (
	"fmt"
	"os"

	"github.com/jmcjm/Hivemind/internal/cli"
	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/herdr"

	_ "github.com/jmcjm/Hivemind/plugins/peers" // compiled-in plugin: coordinator mail between machines
)

// Set by the release build: -ldflags "-X main.version=<tag> -X main.commit=<sha>".
var (
	version string
	commit  string
)

func main() {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintf(os.Stderr, "hive: %s\n", err)
		os.Exit(1)
	}
	app := &cli.App{Config: cfg, Herdr: herdr.Exec{}, Build: cli.Build{Version: version, Commit: commit}}
	os.Exit(cli.Main(cli.NewRoot(app), os.Args[1:], os.Stderr))
}
