// hive-slack is hc-hive's Slack watch as an external plugin (exec protocol v1): the job watch, which
// mails the coordinators about new Slack messages they wait on, the command hc-hive slack, and the
// text the coordinator needs about those letters. It is built and released apart from hc-hive and
// never linked into it. Enable it per machine with HIVE_PLUGINS=slack in $HIVE_DIR/hive.conf; the
// watch reads what $HIVE_DIR/slack-watch.conf names. docs/slack-plugin.md is the reference.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
	"github.com/jmcjm/Hivemind/plugins/slack"
)

var version = "dev"

func main() {
	slack.Version = version
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	p := slack.New()
	os.Exit(hiveplugin.ServeArgs(ctx, p.Serve(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
