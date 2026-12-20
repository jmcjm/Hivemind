package hooks

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/alert"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/pyjson"
)

// coordSettingsEnv are variables coord-settings.json puts into the coordinator's environment. A
// session missing either was not started by `hive coord-start`, so it runs without
// auto-compaction at the coordinator's window and without the context guard.
var coordSettingsEnv = []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW", "HIVE_COORD_WARN_TOKENS"}

// startAlarm is the SessionStart hook coord-start-alarm. herdr restores a pane after a reboot as
// a bare `claude --resume <id>` in the pane's directory, without coord-start's --settings: such a
// coordinator grows until every turn fails with "Prompt is too long" while its mail piles up.
// This tells the human (systemMessage and a desktop notification) and the model (context asking
// it to repeat the warning) how to restart it properly. Silent for drones, subagents, unrelated
// sessions and a coordinator that has its settings.
func startAlarm(ctx context.Context, e *Env, _ []string) int {
	if e.env("HIVE_DRONE") != "" {
		return 0
	}
	p := readPayload(e.Stdin)
	if p.subagent() {
		return 0
	}
	missing := []string{}
	for _, k := range coordSettingsEnv {
		if e.env(k) == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) == 0 {
		return 0
	}
	sid := p.field("session_id")
	front, ok := e.coordinatorByCwd(p.field("cwd"))
	if !ok {
		if front, ok = e.coordinatorSession(ctx, sid); !ok {
			return 0
		}
	}
	label := paths.Label(paths.Normalize(front))
	restart := "hive --front " + label + " coord-start -- --continue"
	if sid != "" && sid != "-" {
		restart = "hive --front " + label + " coord-start -- --resume " + sid
	}
	user := fmt.Sprintf("HIVE: this coordinator session (front %s) started WITHOUT the coordinator settings "+
		"(%s missing): no auto-compaction, no context guard. Type /exit and run in this pane: %s",
		label, strings.Join(missing, ", "), restart)
	model := user + "\n\nBegin your next answer with this warning, the command included, before anything else: " +
		"the human must restart this session that way, or it will grow until every turn fails with \"Prompt is too long\"."

	inner := pyjson.NewObject()
	inner.Set("hookEventName", pyjson.NewString("SessionStart"))
	inner.Set("additionalContext", pyjson.NewString(model))
	v := pyjson.NewObject()
	v.Set("systemMessage", pyjson.NewString(user))
	v.Set("hookSpecificOutput", inner)
	fmt.Fprintf(e.Stdout, "%s\n", pyjson.PythonLine(v, true))
	nctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	alert.Human(nctx, e.Herdr, "Coordinator "+label+" started without its settings", "/exit, then: "+restart)
	return 0
}

// coordinatorByCwd returns the front whose coordinator home dir is: HIVE_COORD_DIR for the default
// front, HIVE_COORD_DIR/<front> for an existing named front. The pane registration cannot decide
// this after a reboot, when herdr renumbers the panes it restores; the directory it restores them
// in stays. dir empty: the hook's own working directory. A front coordinated from another machine
// (coord.remote) has no coordinator here.
func (e *Env) coordinatorByCwd(dir string) (string, bool) {
	if dir == "" {
		dir, _ = os.Getwd()
	}
	if dir == "" {
		return "", false
	}
	real := func(p string) string {
		if r, err := filepath.EvalSymlinks(p); err == nil {
			return r
		}
		return filepath.Clean(p)
	}
	dir = real(dir)
	home := real(e.machine().CoordHome)
	front := ""
	switch {
	case dir == home:
		front = defaultFront
	case filepath.Dir(dir) == home:
		front = filepath.Base(dir)
		if fi, err := os.Stat(filepath.Join(e.Cfg.Dir, "fronts", front)); err != nil || !fi.IsDir() {
			return "", false
		}
	default:
		return "", false
	}
	if nonEmpty(e.frontDir(front) + "/coord.remote") {
		return "", false
	}
	return front, true
}
