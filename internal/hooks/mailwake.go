package hooks

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// mailWake is the coordinator's ear (coord-mail-wake): an asyncRewake hook that waits for swarm
// mail. Claude Code runs an asyncRewake hook in the background and, when it exits with code 2,
// wakes the session with the hook's stderr, an idle session too, without touching the prompt.
// The hook waits in `hive watch --once` and exits 2 with the HIVE-MAIL line. Every event it is
// installed for arms it when it is not armed yet, and does nothing when it is:
//   - Stop, StopFailure: the end of a woken turn, a failed one included.
//   - PostToolUse, PostToolUseFailure: right after `hive inbox`, so a long turn keeps hearing drones.
//   - UserPromptSubmit: a woken turn interrupted before its first tool call.
//   - SessionStart: a new, resumed or cleared session replaces the listener of the previous one.
//
// Only a registered coordinator session gets a listener. Drones, subagents, a Claude Code started
// from inside the coordinator and unrelated sessions get none; a session in a pane no front is
// registered in leaves before the payload is even read.
//
// The watcher runs as a child process, as it did under bash, and ends when this hook process
// ends: a hook killed with SIGKILL cannot clean up after itself, but its child sees it gone and
// takes the heartbeat along.
func mailWake(ctx context.Context, e *Env, _ []string) int {
	if e.env("HIVE_DRONE") != "" {
		return 0
	}
	dir := e.Cfg.Dir
	// PostToolUse fires after every tool call of every session on the machine: a session that is
	// not in a pane some front's coordinator is registered in leaves here.
	here := e.env("HERDR_PANE_ID")
	if here == "" {
		here = "-"
	}
	panes := coordPaneFiles(dir)
	registered := false
	for _, f := range panes {
		fh, err := os.Open(f)
		if err != nil {
			continue
		}
		fh.Close()
		pane := readLine(f)
		if here == pane {
			registered = true
			break
		}
	}
	if !registered {
		return 0
	}

	p := readPayload(e.Stdin)
	sid, event, agent := p.or("session_id", "-"), p.or("hook_event_name", "-"), p.or("agent_id", "-")
	if agent != "-" { // a subagent's tool call
		return 0
	}

	// The Claude Code process: the first ancestor that is not the shell the hook command runs in.
	// The listener ends with it. HIVE_WAKE_FOR names it instead (tests).
	owner := e.env("HIVE_WAKE_FOR")
	if owner == "" {
		o, ok := e.hookOwner()
		if !ok {
			return 0
		}
		owner = o
		// A Claude Code started from inside the coordinator (`claude -p` in a Bash call) inherits
		// its pane, and must not take its listener over. Recognised by the process a listener was
		// armed for, not by name: a wrapper script called claude is an ancestor too.
		known := map[string]bool{}
		for _, f := range watchForFiles(dir) {
			for _, w := range strings.Fields(catFile(f)) {
				known[w] = true
			}
		}
		pid, _ := strconv.Atoi(owner)
		for p := parentOf(pid); p > 1; p = parentOf(p) {
			if known[strconv.Itoa(p)] {
				return 0
			}
		}
	}

	// The process that already had this front's listener, in the pane still registered for the
	// front, is the coordinator whatever session id herdr holds for the pane by now (a nested
	// session can have replaced it), and herdr need not be asked on every tool call.
	front := ""
	if pane := e.env("HERDR_PANE_ID"); pane != "" {
		for _, f := range panes {
			d := strings.TrimSuffix(f, "/coord.pane")
			if !nonEmpty(d+"/coord.remote") && catFile(f) == pane && catFile(d+"/.watch-coord.for") == owner {
				front = defaultFront
				if d != dir {
					front = filepath.Base(d)
				}
				break
			}
		}
	}
	// At startup herdr learns the session id from a SessionStart hook of its own, running beside
	// this one: give it a few seconds before concluding the session is nobody's coordinator.
	if front == "" {
		tries := 1
		if event == "SessionStart" {
			tries = 8
		}
		for {
			f, ok := e.coordinatorSession(ctx, sid)
			if ok {
				front = f
				break
			}
			tries--
			if tries <= 0 {
				return 0
			}
			e.sleep(time.Second)
		}
	}

	args := []string{"watch", "--once", "--for", owner, "--hook", strconv.Itoa(os.Getpid())}
	if event == "SessionStart" {
		args = append(args, "--replace")
	}
	line := e.watch(front, args)
	if line == "" {
		return 0
	}
	// The moment the coordinator is about to write is the moment its style drifts: the owner's
	// one-line reminder rides along with the wake-up when there is one.
	if s, ok := e.siteLine(front, "mail-reminder.txt"); ok {
		line += " — " + s
	}
	fmt.Fprintf(e.Stderr, "%s\n", line)
	return 2
}

// watch runs `HIVE_FRONT=<front> hive watch …` and returns what it printed, without trailing
// newlines. A signal that ends this hook is passed on to the watcher.
func (e *Env) watch(front string, args []string) string {
	exe := e.Exe
	if exe == "" {
		return ""
	}
	cmd := exec.Command(exe, args...)
	cmd.Env = append(withoutKey(os.Environ(), "HIVE_FRONT"), "HIVE_FRONT="+front)
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		return ""
	}
	sig := make(chan os.Signal, 1)
	signal.Notify(sig, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	defer signal.Stop(sig)
	if waitForwarding(cmd, sig) {
		return "" // the hook was told to stop: no wake-up line, exit 0
	}
	return strings.TrimRight(out.String(), "\n")
}

// waitForwarding waits for the started cmd and passes every signal arriving on sig on to it. It
// alone calls cmd.Wait: exec.Cmd allows one Wait, and the signal side only forwards. It reports
// whether a signal arrived before the child ended.
func waitForwarding(cmd *exec.Cmd, sig <-chan os.Signal) (signalled bool) {
	done := make(chan struct{})
	got := make(chan bool, 1)
	go func() {
		any := false
		for {
			select {
			case s := <-sig:
				any = true
				cmd.Process.Signal(s)
			case <-done:
				got <- any
				return
			}
		}
	}()
	cmd.Wait()
	close(done)
	return <-got
}

func withoutKey(env []string, key string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, key+"=") {
			out = append(out, kv)
		}
	}
	return out
}

// coordPaneFiles are HIVE_DIR/coord.pane and every HIVE_DIR/fronts/*/coord.pane that exists.
func coordPaneFiles(dir string) []string {
	out := []string{}
	if _, err := os.Lstat(filepath.Join(dir, "coord.pane")); err == nil {
		out = append(out, dir+"/coord.pane")
	}
	return append(out, frontGlob(dir, "coord.pane")...)
}

func watchForFiles(dir string) []string {
	return append([]string{dir + "/.watch-coord.for"}, frontGlob(dir, ".watch-coord.for")...)
}

// frontGlob is the shell glob HIVE_DIR/fronts/*/<name>, existing matches only, sorted.
func frontGlob(dir, name string) []string {
	m, _ := filepath.Glob(filepath.Join(dir, "fronts", "*", name))
	out := m[:0]
	for _, f := range m {
		if !strings.HasPrefix(filepath.Base(filepath.Dir(f)), ".") {
			out = append(out, dir+"/fronts/"+filepath.Base(filepath.Dir(f))+"/"+name)
		}
	}
	return out
}

// readLine is `read -r line < file`: the first line with leading and trailing blanks removed.
func readLine(p string) string {
	return strings.Trim(firstLine(p), " \t\n")
}
