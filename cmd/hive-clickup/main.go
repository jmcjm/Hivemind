// hive-clickup is hc-hive's ClickUp task tracking as an external plugin (exec protocol v1): the brief
// gate on hc-hive task, the start writes (task.assigned), the report sync at the end of a drone's turn
// (drone.turn_ended) and every 15 minutes (job sync), the task's front following hc-hive move
// (drone.moved), and the command hc-hive ct. It is built and released apart from hc-hive and never linked
// into it. Enable it per machine with HIVE_PLUGINS=clickup in $HIVE_DIR/hive.conf; tracking is on
// once $HIVE_DIR/clickup/config exists.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
	"github.com/jmcjm/Hivemind/plugins/clickup"
)

var version = "dev"

func main() {
	clickup.Version = version
	// SIGHUP too: the start writes under way end, the rest go to the queue (hc-hive task's terminal
	// closing must not lose them).
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer stop()
	p := clickup.New()
	os.Exit(hiveplugin.ServeArgs(ctx, p.Serve(), os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}
