package cli

import (
	"bytes"
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// The plugin API through the hive binary, with the test plugin tests/plugins/hive-echo (a shell
// script speaking exec protocol v1): the binary, because a drone hook's follow-up and a plugin's
// call back into hive both run hive as a process of its own.

// origHome is HOME before any test replaced it: the build needs the real module and build caches.
var origHome = os.Getenv("HOME")

var (
	builtHive     string
	buildHiveOnce sync.Once
	buildHiveErr  error
)

// hiveBinary builds cmd/hive once per test run.
func hiveBinary(t *testing.T) string {
	t.Helper()
	buildHiveOnce.Do(func() {
		dir, err := os.MkdirTemp("", "hive-plugin-test-")
		if err != nil {
			buildHiveErr = err
			return
		}
		builtHive = filepath.Join(dir, "hive")
		gobin := filepath.Join(runtime.GOROOT(), "bin", "go")
		cmd := exec.Command(gobin, "build", "-o", builtHive, "../../cmd/hive")
		cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "HOME="+origHome)
		if out, err := cmd.CombinedOutput(); err != nil {
			buildHiveErr = &buildError{err: err, out: string(out)}
		}
	})
	if buildHiveErr != nil {
		t.Fatalf("building hive: %v", buildHiveErr)
	}
	return builtHive
}

type buildError struct {
	err error
	out string
}

func (e *buildError) Error() string { return e.err.Error() + "\n" + e.out }

// echoSwarm is swarm() with the echo plugin installed in $HIVE_DIR/plugins/bin and enabled, a
// boundary block 'repo', and the plugin's log. It returns HIVE_DIR and the log.
func echoSwarm(t *testing.T) (d, log string) {
	t.Helper()
	d = swarm(t)
	src, _ := filepath.Abs("../../tests/plugins/hive-echo")
	installPlugin(t, src, filepath.Join(d, "plugins/bin/hive-echo"))
	os.MkdirAll(filepath.Join(d, "rules"), 0o755)
	os.WriteFile(filepath.Join(d, "rules/repo.md"), []byte("- REPO RULE\n"), 0o644)
	os.WriteFile(filepath.Join(d, "hive.conf"), []byte("HIVE_PLUGINS=echo\n"), 0o644)
	log = filepath.Join(t.TempDir(), "echo.log")
	t.Setenv("ECHO_LOG", log)
	return d, log
}

func installPlugin(t *testing.T, src, dst string) {
	t.Helper()
	b, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	os.MkdirAll(filepath.Dir(dst), 0o755)
	if err := os.WriteFile(dst, b, 0o755); err != nil {
		t.Fatal(err)
	}
}

// hiveExec runs the built hive with the test's environment.
func hiveExec(t *testing.T, stdin string, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	cmd := exec.Command(hiveBinary(t), args...)
	cmd.Stdin = strings.NewReader(stdin)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	code = 0
	if ee, ok := err.(*exec.ExitError); ok {
		code = ee.ExitCode()
	} else if err != nil {
		t.Fatal(err)
	}
	return code, out.String(), errb.String()
}

// logLines are the echo log's lines of plugin name, op op.
func logLines(t *testing.T, log, name, op string) []string {
	t.Helper()
	b, _ := os.ReadFile(log)
	var out []string
	for _, l := range strings.Split(string(b), "\n") {
		if strings.HasPrefix(l, name+" "+op+" ") {
			out = append(out, l)
		}
	}
	return out
}

func eventsSeen(t *testing.T, log, name string) []string {
	t.Helper()
	var out []string
	for _, l := range logLines(t, log, name, "event") {
		var ev hiveplugin.Event
		_, js, _ := strings.Cut(l, " event  ")
		if err := json.Unmarshal([]byte(strings.TrimSpace(js)), &ev); err != nil {
			t.Fatalf("event envelope %q: %v", js, err)
		}
		out = append(out, ev.Event)
	}
	return out
}

// waitFor polls cond for up to 15 s.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for i := 0; i < 150; i++ {
		if cond() {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func writeBrief(t *testing.T, d, text string) string {
	t.Helper()
	p := filepath.Join(d, "brief-in.md")
	os.WriteFile(p, []byte(text), 0o644)
	return p
}

// The brief gate: pass installs the brief with the plugin's report section, footer and meta;
// warn installs it with a warning; refuse, a hung gate and an unreadable answer keep the old
// brief; gate_failure "warn" lets a broken check through; a plugin that does not load refuses
// until HIVE_SKIP_GATES names it.
func TestPluginGate(t *testing.T) {
	rows := []struct {
		name, brief string
		env         map[string]string
		conf        string
		code        int
		stderr      string // substring
		installed   bool
	}{
		{name: "pass", brief: "# Job\nRules: repo\nDo it.\n", installed: true},
		{name: "warn", brief: "# Job\nRules: repo\necho: warn\n", stderr: "task: warning — echo warns about this brief\n", installed: true},
		{name: "refuse", brief: "# Job\nRules: repo\necho: refuse\n", code: 1, stderr: "hive: brief refused: echo refuses this brief\n"},
		{name: "hung gate runs out of its budget", brief: "# Job\nRules: repo\necho: hang\n", env: map[string]string{"ECHO_GATE_TIMEOUT": "1s"},
			code: 1, stderr: "hive: brief refused: plugin echo could not check the brief: echo brief-check: no answer in time (HIVE_SKIP_GATES=echo tasks without it)\n"},
		{name: "a gate cannot set hive's own meta keys", brief: "# Job\nRules: repo\nContext: 900k\necho: hijack\n",
			stderr: "task: warning — plugin echo: meta key ctx_limit belongs to hive — ignored\n", installed: true},
		{name: "unreadable answer", brief: "# Job\nRules: repo\necho: garbage\n", code: 1, stderr: "plugin echo could not check the brief: echo brief-check: unreadable reply"},
		{name: "gate_failure warn", brief: "# Job\nRules: repo\necho: garbage\n", env: map[string]string{"ECHO_GATE_FAILURE": "warn"},
			stderr: "task: warning — plugin echo did not check the brief: echo brief-check: unreadable reply", installed: true},
		{name: "a plugin that does not load", brief: "# Job\nRules: repo\n", conf: "HIVE_PLUGINS=echo,nope\n", code: 1,
			stderr: "hive: brief refused: plugin nope did not load, and it may be a brief gate: no compiled-in plugin and no executable hive-nope"},
		{name: "skipped while broken", brief: "# Job\nRules: repo\n", conf: "HIVE_PLUGINS=echo,nope\nHIVE_SKIP_GATES=nope\n", installed: true},
		{name: "another protocol", brief: "# Job\nRules: repo\n", env: map[string]string{"ECHO_PROTOCOL": "2"}, code: 1,
			stderr: "plugin echo did not load, and it may be a brief gate: echo speaks plugin protocol 2, this hive speaks 1"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			d, log := echoSwarm(t)
			for k, v := range r.env {
				t.Setenv(k, v)
			}
			if r.conf != "" {
				os.WriteFile(filepath.Join(d, "hive.conf"), []byte(r.conf), 0o644)
			}
			old := "# the previous task\n"
			os.WriteFile(filepath.Join(d, "drones/beta/brief.md"), []byte(old), 0o644)
			t.Setenv("FAKE_AGENT_STATUS", "working") // queued: no polling for delivery
			hiveBinary(t)                            // built before the clock starts
			start := time.Now()
			code, out, errs := hiveExec(t, "", "task", "beta", writeBrief(t, d, r.brief))
			if code != r.code || !strings.Contains(errs, r.stderr) {
				t.Fatalf("task: exit %d, want %d\nstdout: %s\nstderr: %q, want %q", code, r.code, out, errs, r.stderr)
			}
			if took := time.Since(start); took > 10*time.Second {
				t.Errorf("task took %s", took)
			}
			b, _ := os.ReadFile(filepath.Join(d, "drones/beta/brief.md"))
			meta, _ := os.ReadFile(filepath.Join(d, "drones/beta/meta.json"))
			if !r.installed {
				if string(b) != old {
					t.Errorf("a refused brief replaced the drone's brief:\n%s", b)
				}
				if len(eventsSeen(t, log, "echo")) != 0 {
					t.Errorf("events after a refusal: %v", eventsSeen(t, log, "echo"))
				}
				return
			}
			for _, want := range []string{"- REPO RULE", "describe what you need.\n\nECHO TEXT brief.footer\n",
				"<what went wrong, what you need, or \"none\">\n\nECHO TEXT brief.report_protocol\n"} {
				if !strings.Contains(string(b), want) {
					t.Errorf("brief lacks %q:\n%s", want, b)
				}
			}
			if r.name == "a gate cannot set hive's own meta keys" {
				for _, want := range []string{`"name": "beta"`, `"pane_id": "w1:p5"`, `"ctx_limit": "900000"`, `"echo_task": "T-2"`} {
					if !strings.Contains(string(meta), want) {
						t.Errorf("meta.json lacks %s:\n%s", want, meta)
					}
				}
			}
			if r.name == "pass" {
				report := filepath.Join(d, "drones/beta/report.md")
				for _, want := range []string{"\n## Echo\nWrite an echo section into " + report + ".\n"} {
					if !strings.Contains(string(b), want) {
						t.Errorf("brief lacks the gate's report section %q:\n%s", want, b)
					}
				}
				if !strings.Contains(string(meta), `"echo_task": "T-1"`) || !strings.Contains(string(meta), `"echo_rules": "[\"repo\"]"`) {
					t.Errorf("meta.json lacks the gate's keys:\n%s", meta)
				}
				checks := logLines(t, log, "echo", "brief-check")
				if len(checks) != 1 || !strings.Contains(checks[0], `"drone":"beta"`) || !strings.Contains(checks[0], `"brief":"# Job\nRules: repo\n`) {
					t.Errorf("brief-check request: %q", checks)
				}
			}
			if ev := eventsSeen(t, log, "echo"); len(ev) != 1 || ev[0] != hiveplugin.EventTaskAssigned {
				t.Errorf("events %v, want task.assigned", ev)
			}
		})
	}
}

// drone.turn_ended runs detached from the drone's Stop hook; its note goes into the subject of the
// turn letter, for every engine's hook. A decision's letter goes out at once and the plugin hears
// of it afterwards. A muted drone sends nothing and tells no plugin.
func TestPluginTurnNote(t *testing.T) {
	rows := []struct {
		name, args, payload string
		mute                bool
		subject, event      string
	}{
		{name: "drone-ping (claude Stop)", args: "drone-ping done", payload: `{}`,
			subject: "finished a turn (report: DONE, echo saw drone.turn_ended)", event: hiveplugin.EventTurnEnded},
		{name: "drone-event (another engine)", args: "drone-event turn --engine opencode", payload: `{"message":""}`,
			subject: "finished a turn (report: DONE, echo saw drone.turn_ended)", event: hiveplugin.EventTurnEnded},
		{name: "decision", args: "drone-event decision --engine opencode", payload: `{"message":"Allow x?"}`,
			subject: "needs a decision", event: hiveplugin.EventDroneDecision},
		{name: "muted", args: "drone-ping done", payload: `{}`, mute: true},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			d, log := echoSwarm(t)
			dd := filepath.Join(d, "drones/beta")
			os.WriteFile(filepath.Join(dd, "brief.md"), []byte("# task\n"), 0o644)
			time.Sleep(10 * time.Millisecond)
			os.WriteFile(filepath.Join(dd, "report.md"), []byte("STATUS: DONE\n"), 0o644)
			if r.mute {
				os.WriteFile(filepath.Join(dd, ".mute"), nil, 0o644)
			}
			t.Setenv("HIVE_DRONE", "beta")
			code, out, _ := hiveExec(t, r.payload, append([]string{"hook"}, strings.Fields(r.args)...)...)
			if code != 0 || out != "" {
				t.Fatalf("hook: exit %d, stdout %q", code, out)
			}
			if r.mute {
				time.Sleep(time.Second)
				if l := eventLetters(t, d); len(l) != 0 || len(eventsSeen(t, log, "echo")) != 0 {
					t.Fatalf("a muted drone mailed %v and told the plugin %v", l, eventsSeen(t, log, "echo"))
				}
				return
			}
			waitFor(t, "the event", func() bool { return len(eventsSeen(t, log, "echo")) == 1 })
			waitFor(t, "the letter", func() bool { return len(eventLetters(t, d)) == 1 })
			if l := eventLetters(t, d)[0]; l["subject"] != r.subject || l["from"] != "beta" {
				t.Errorf("letter %v, want subject %q", l, r.subject)
			}
			if ev := eventsSeen(t, log, "echo"); ev[0] != r.event {
				t.Errorf("event %v, want %s", ev, r.event)
			}
			var env hiveplugin.Event
			_, js, _ := strings.Cut(logLines(t, log, "echo", "event")[0], " event  ")
			json.Unmarshal([]byte(strings.TrimSpace(js)), &env)
			if env.Drone == nil || env.Drone.Name != "beta" || env.Report == nil || !env.Report.Written || env.Report.Status != "DONE" || env.Front != "default" {
				t.Errorf("envelope %s", js)
			}
		})
	}
}

// A plugin's job: one run at a time, ended after its timeout; its letter goes through hive send.
func TestPluginJob(t *testing.T) {
	d, _ := echoSwarm(t)
	code, out, errs := hiveExec(t, "", "plugin", "run", "echo", "tick")
	if code != 0 {
		t.Fatalf("plugin run echo tick: exit %d\n%s%s", code, out, errs)
	}
	l := eventLetters(t, d)
	if len(l) != 1 || l[0]["subject"] != "ECHO: tick" || l[0]["from"] != "echo-job" {
		t.Fatalf("letters %v, want the tick's", l)
	}
	if fi, err := os.Stat(filepath.Join(d, "echo")); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("the plugin's directory: %v %v", fi, err)
	}

	unlock, err := lock.Flock(filepath.Join(d, "echo/.job-tick.lock"), 0)
	if err != nil {
		t.Fatal(err)
	}
	code, _, errs = hiveExec(t, "", "plugin", "run", "echo", "tick")
	unlock()
	if code != 0 || errs != "plugin run: echo tick is still running — this run skipped\n" || len(eventLetters(t, d)) != 1 {
		t.Errorf("a run while the lock is held: exit %d, %q, %d letters", code, errs, len(eventLetters(t, d)))
	}

	start := time.Now()
	code, _, errs = hiveExec(t, "", "plugin", "run", "echo", "sleepy")
	if code != 124 || errs != "hive: plugin run: echo sleepy ran out of its 1s and was stopped\n" || time.Since(start) > 8*time.Second {
		t.Errorf("sleepy: exit %d after %s, %q", code, time.Since(start), errs)
	}
	for _, c := range []struct {
		args []string
		err  string
	}{
		{[]string{"plugin", "run", "echo", "nojob"}, "hive: plugin echo has no job nojob\n"},
		{[]string{"plugin", "run", "stray", "tick"}, "hive: plugin stray is not enabled (HIVE_PLUGINS)\n"},
	} {
		if code, _, errs := hiveExec(t, "", c.args...); code != 1 || errs != c.err {
			t.Errorf("%v: exit %d, %q, want %q", c.args, code, errs, c.err)
		}
	}
}

// Text slots: the drone's system prompt and deny list at spawn, the coordinator's PreCompact text;
// the brief's report protocol and footer are in TestPluginGate.
func TestPluginTextSlots(t *testing.T) {
	d, _ := echoSwarm(t)
	os.Remove(filepath.Join(d, "accounts.conf"))
	os.MkdirAll(filepath.Join(d, "text"), 0o755)
	t.Setenv("HERDR_PANE_ID", "p0")
	t.Setenv("FAKE_SESSION_ID", "S1")
	code, out, _ := hiveExec(t, `{"session_id":"S1","trigger":"auto"}`, "hook", "coord-compact-brief")
	if code != 0 || !strings.HasSuffix(out, "can be re-read with 'hive report <drone>'. Names, obligations and open questions may not.\n\nECHO TEXT coord.compact_brief\n") {
		t.Errorf("compact brief: exit %d\n%s", code, out)
	}
	os.WriteFile(filepath.Join(d, "text/coord.creed.md"), []byte("Site rule.\n"), 0o644)
	code, out, _ = hiveExec(t, `{"session_id":"S1","source":"compact"}`, "hook", "coord-creed-inject")
	if code != 0 || !strings.Contains(out, "Site rule.\n\nECHO TEXT coord.creed\n") {
		t.Errorf("creed: exit %d\n%s", code, out)
	}
	if code, out, errs := hiveExec(t, "", "spawn", "delta"); code != 0 {
		t.Fatalf("spawn: exit %d\n%s%s", code, out, errs)
	}
	log, _ := os.ReadFile(os.Getenv("FAKE_HERDR_LOG"))
	for _, want := range []string{"--disallowedTools PushNotification,EchoTool,OtherTool", "nobody watches your panel. ECHO TEXT drone.system_prompt --session-id"} {
		if !strings.Contains(string(log), want) {
			t.Errorf("the drone's launch lacks %q:\n%s", want, log)
		}
	}
}

// Events of the lifecycle commands and of the inbox.
func TestPluginLifecycleEvents(t *testing.T) {
	d, log := echoSwarm(t)
	os.WriteFile(filepath.Join(d, "drones/beta/report.md"), []byte("STATUS: DONE\n"), 0o644)
	t.Setenv("FAKE_DEAD_PANES", "w1:p5") // beta is not running: move does not restart it
	steps := [][]string{{"rename", "beta", "gamma"}, {"move", "gamma", "web"}, {"--front", "web", "kill", "gamma"}}
	for _, s := range steps {
		if code, out, errs := hiveExec(t, "", s...); code != 0 {
			t.Fatalf("%v: exit %d\n%s%s", s, code, out, errs)
		}
	}
	want := []string{hiveplugin.EventDroneRenamed, hiveplugin.EventDroneMoved, hiveplugin.EventDroneKilled}
	if got := eventsSeen(t, log, "echo"); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Errorf("events %v, want %v", got, want)
	}
	lines := logLines(t, log, "echo", "event")
	for i, frag := range []string{`"data":{"new":"gamma","old":"beta"}`, `"data":{"from":"default","live":false,"to":"web"}`, `"data":{"purged":false,"report_archive":"","state":"dead"}`} {
		if !strings.Contains(lines[i], frag) {
			t.Errorf("event %s lacks %s:\n%s", want[i], frag, lines[i])
		}
	}

	// mail.read: only a consumed letter that asked for a receipt.
	box := filepath.Join(d, "mail/coord")
	os.MkdirAll(box, 0o755)
	os.WriteFile(filepath.Join(box, "1-peer.json"), []byte(`{"from":"ops:coord@stacja","subject":"hi","receipt":"read"}`), 0o644)
	os.WriteFile(filepath.Join(box, "2-x.json"), []byte(`{"from":"x","subject":"plain","receipt":"none"}`), 0o644)
	hiveExec(t, "", "inbox", "--keep")
	hiveExec(t, "", "inbox")
	reads := 0
	for _, l := range logLines(t, log, "echo", "event") {
		if strings.Contains(l, `"event":"mail.read"`) {
			reads++
			if !strings.Contains(l, `"subject":"hi"`) || !strings.Contains(l, `"mailbox":"coord"`) {
				t.Errorf("mail.read envelope: %s", l)
			}
		}
	}
	if reads != 1 {
		t.Errorf("%d mail.read events, want 1", reads)
	}
}

// An event reply's warning reaches the user of the command that reported the event, one
// "hive: plugin <name>:" line each: a handler that did its work only in part has no other way to
// say so (stderr of a successful op is never shown).
func TestPluginEventWarning(t *testing.T) {
	echoSwarm(t)
	t.Setenv("FAKE_DEAD_PANES", "w1:p5") // beta is not running: rename takes it
	t.Setenv("ECHO_EVENT_WARNING", `the start writes wait\nfor the sync`)
	code, out, errs := hiveExec(t, "", "rename", "beta", "gamma")
	if code != 0 {
		t.Fatalf("rename: exit %d\n%s%s", code, out, errs)
	}
	for _, want := range []string{"hive: plugin echo: the start writes wait\n", "hive: plugin echo: for the sync\n"} {
		if !strings.Contains(errs, want) {
			t.Errorf("stderr lacks %q:\n%s", want, errs)
		}
	}
}

// Commands: an enabled plugin's (with its own name and others it declares), and any hive-<x> on
// PATH git style, with its exit status and Tab completion. The stray one gets no events.
func TestPluginCommands(t *testing.T) {
	d, log := echoSwarm(t)
	bin := t.TempDir()
	src, _ := filepath.Abs("../../tests/plugins/hive-echo")
	installPlugin(t, src, filepath.Join(bin, "hive-stray"))
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))

	for _, c := range []struct {
		args []string
		code int
		out  string
	}{
		{[]string{"echo", "--front", "x", "-v"}, 0, "echo says: --front x -v\n"},
		{[]string{"--front", "web", "echo", "a"}, 0, "echo says: a front=web\n"},
		{[]string{"--front=web", "stray", "b"}, 0, "stray says: b front=web\n"},
		{[]string{"--front", "nope", "echo", "a"}, 1, ""},
		{[]string{"echo-x", "a"}, 0, "echo says: echo-x a\n"},
		{[]string{"stray", "hello"}, 0, "stray says: hello\n"},
		{[]string{"stray", "fail"}, 7, ""},
		{[]string{"__completeNoDesc", "echo", ""}, 0, "alpha\nbeta\n:4\n"},
	} {
		code, out, errs := hiveExec(t, "", c.args...)
		if code != c.code || !strings.HasSuffix(out, c.out) {
			t.Errorf("hive %v: exit %d, %q (%s), want %d %q", c.args, code, out, errs, c.code, c.out)
		}
	}
	_, out, _ := hiveExec(t, "", "__completeNoDesc", "st")
	if !strings.Contains(out, "stray\n") || !strings.Contains(out, "state\n") || !strings.Contains(out, "status\n") {
		t.Errorf("Tab after st: %q", out)
	}
	if code, _, errs := hiveExec(t, "", "nosuch"); code != 1 || errs != "hive: unknown command \"nosuch\" for \"hive\"\n" {
		t.Errorf("unknown command: exit %d %q", code, errs)
	}

	// The stray one is a command, not a plugin: a task and a turn reach only echo.
	t.Setenv("FAKE_AGENT_STATUS", "working")
	hiveExec(t, "", "task", "beta", writeBrief(t, d, "# J\nRules: repo\n"))
	t.Setenv("HIVE_DRONE", "beta")
	hiveExec(t, `{}`, "hook", "drone-ping", "done")
	waitFor(t, "the turn letter", func() bool { return len(eventLetters(t, d)) == 1 })
	b, _ := os.ReadFile(log)
	if strings.Contains(string(b), "stray ") {
		t.Errorf("the stray hive-stray was asked:\n%s", b)
	}
	if len(eventsSeen(t, log, "echo")) != 2 {
		t.Errorf("echo saw %v", eventsSeen(t, log, "echo"))
	}

	os.Unsetenv("HIVE_DRONE")
	code, out, _ := hiveExec(t, "", "plugin", "list")
	for _, want := range []string{"echo         exec     enabled   1.2.3      command echo,echo-x; events drone.spawned,", "stray        exec     command   -          hive stray only — not in HIVE_PLUGINS"} {
		if code != 0 || !strings.Contains(out, want) {
			t.Errorf("plugin list lacks %q:\n%s", want, out)
		}
	}
	code, out, _ = hiveExec(t, "", "plugin", "manifest", "echo")
	var m hiveplugin.Manifest
	if err := json.Unmarshal([]byte(out), &m); code != 0 || err != nil || m.Name != "echo" || len(m.Jobs) != 2 || m.MailLabels["ECHO:"] != "ECHO" {
		t.Errorf("plugin manifest: exit %d, %v\n%s", code, err, out)
	}
}

// hive state --json: what a plugin reads of the swarm (E9).
func TestStateJSON(t *testing.T) {
	d := swarm(t)
	os.WriteFile(filepath.Join(d, "drones/beta/brief.md"), []byte("# The beta task\n"), 0o644)
	time.Sleep(10 * time.Millisecond)
	os.WriteFile(filepath.Join(d, "drones/beta/report.md"), []byte("x\nSTATUS: BLOCKED\n"), 0o644)
	os.WriteFile(filepath.Join(d, "fronts/web/description"), []byte("the web shop\n"), 0o644)
	t.Setenv("FAKE_AGENT_STATUS", "working")
	code, out, errs := hiveExec(t, "", "state", "--json")
	if code != 0 {
		t.Fatalf("state: exit %d %s", code, errs)
	}
	var s hiveplugin.Swarm
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if !s.HerdrReachable || len(s.Fronts) != 3 || s.Fronts[0].Name != "default" || s.Fronts[2].Name != "web" || s.Fronts[2].Description != "the web shop" {
		t.Fatalf("state: %s", out)
	}
	beta := s.Fronts[0].Drones[0]
	if beta.Name != "beta" || beta.Status != "working" || beta.Meta["pane_id"] != "w1:p5" || beta.Brief.Title != "The beta task" ||
		!beta.Report.Exists || beta.Report.Status != "BLOCKED" || !beta.Report.Written {
		t.Errorf("beta: %+v", beta)
	}
	t.Setenv("FAKE_HERDR_DOWN", "1")
	_, out, _ = hiveExec(t, "", "state", "--json")
	json.Unmarshal([]byte(out), &s)
	if s.HerdrReachable || s.Fronts[0].Drones[0].Status != "dead" {
		t.Errorf("herdr down: %s", out)
	}
}
