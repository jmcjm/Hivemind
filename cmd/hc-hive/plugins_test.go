package main

import (
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// The plugin protocol through hc-hive, with the test plugin tests/plugins/hive-echo, where a plugin fails or
// answers what it must not. Real plugins that work are in tests/hc-hive.

// echo is a HIVE_DIR with the echo plugin enabled and a drone beta that has reported.
type echo struct {
	t   *testing.T
	dir string
	env []string
}

func newEcho(t *testing.T) *echo {
	t.Helper()
	home := t.TempDir()
	e := &echo{t: t, dir: filepath.Join(home, ".hc-hive")}
	e.env = []string{"HC_HIVE_TEST_MAIN=1", "HOME=" + home, "PATH=/usr/bin:/bin", "HC_SOCKET=" + filepath.Join(home, "no-core.sock"),
		"ECHO_LOG=" + filepath.Join(home, "echo.log")}
	plugin, err := os.ReadFile("../../tests/plugins/hive-echo")
	if err != nil {
		t.Fatal(err)
	}
	e.put("plugins/bin/hive-echo", string(plugin), 0o755)
	e.put("hive.conf", "HIVE_PLUGINS=echo\n", 0o644)
	e.put("rules/repo.md", "- REPO RULE\n", 0o644)
	e.put("fronts/web/description", "the web shop\n", 0o644)
	e.put("drones/beta/meta.json", `{"name":"beta","role":"drone","terminal":"t9","core_id":"c","session_id":"s"}`, 0o644)
	e.put("drones/beta/brief.md", "# The beta task\n", 0o644)
	old := time.Now().Add(-time.Minute)
	os.Chtimes(filepath.Join(e.dir, "drones/beta/brief.md"), old, old)
	e.put("drones/beta/report.md", "STATUS: BLOCKED\n", 0o644)
	return e
}

func (e *echo) put(name, text string, mode os.FileMode) {
	e.t.Helper()
	p := filepath.Join(e.dir, name)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(text), mode); err != nil {
		e.t.Fatal(err)
	}
}

func (e *echo) run(env string, args ...string) (code int, stdout, stderr string) {
	cmd := exec.Command(os.Args[0], args...)
	cmd.Env = append(append([]string{}, e.env...), strings.Split(env, "|")...)
	var out, errb strings.Builder
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader("{}"), &out, &errb
	cmd.Run()
	return cmd.ProcessState.ExitCode(), out.String(), errb.String()
}

// letters are the coordinator's, as "from: subject".
func (e *echo) letters() (out []string) {
	files, _ := filepath.Glob(filepath.Join(e.dir, "mail/coord/*.json"))
	for _, f := range files {
		var l struct {
			From    string `json:"from"`
			Subject string `json:"subject"`
		}
		b, _ := os.ReadFile(f)
		json.Unmarshal(b, &l)
		out = append(out, l.From+": "+l.Subject)
	}
	return out
}

// A brief that a plugin refuses, or cannot check, changes nothing; gate_failure "warn" lets a broken check
// through, and HIVE_SKIP_GATES a plugin that does not load. A brief that passes ends here at the missing
// coordinator.
func TestPluginGate(t *testing.T) {
	const passed = "no coordinator: start one with hc-hive coord-start"
	for _, c := range []struct{ name, line, env, conf, says string }{
		{"pass", "", "", "", passed},
		{"warn", "echo: warn", "", "", "task: warning — echo warns about this brief\nhc-hive: " + passed},
		{"refuse", "echo: refuse", "", "", "hc-hive: brief refused: echo refuses this brief\n"},
		{"a hung gate runs out of its time", "echo: hang", "ECHO_GATE_TIMEOUT=1s", "",
			"brief refused: plugin echo could not check the brief: echo brief-check: no answer in time (HIVE_SKIP_GATES=echo tasks without it)\n"},
		{"a gate cannot set hc-hive's own meta keys", "echo: hijack", "", "", "meta key name belongs to hc-hive — ignored"},
		{"an unreadable answer", "echo: garbage", "", "", "brief refused: plugin echo could not check the brief: echo brief-check: unreadable reply"},
		{"gate_failure warn", "echo: garbage", "ECHO_GATE_FAILURE=warn", "", "task: warning — plugin echo did not check the brief: echo brief-check: unreadable reply"},
		{"a plugin that does not load", "", "", "HIVE_PLUGINS=echo,nope", "brief refused: plugin nope did not load, and it may be a brief gate: "},
		{"skipped while broken", "", "", "HIVE_PLUGINS=echo,nope\nHIVE_SKIP_GATES=nope", passed},
		{"another protocol", "", "ECHO_PROTOCOL=2", "", "brief refused: plugin echo did not load, and it may be a brief gate: echo speaks plugin protocol 2, "},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			e := newEcho(t)
			if c.conf != "" {
				e.put("hive.conf", c.conf+"\n", 0o644)
			}
			start := time.Now()
			code, _, errs := e.run(c.env, "task", "beta", "# Job\nRules: repo\n"+c.line+"\n")
			if code != 1 || !strings.Contains(errs, c.says) || strings.Contains(c.says, "refused") == strings.Contains(errs, passed) {
				t.Errorf("exit %d, %q; want %q", code, errs, c.says)
			}
			if took := time.Since(start); took > 10*time.Second {
				t.Errorf("it took %s", took)
			}
			if b, _ := os.ReadFile(filepath.Join(e.dir, "drones/beta/brief.md")); string(b) != "# The beta task\n" {
				t.Errorf("the drone's brief was replaced:\n%s", b)
			}
		})
	}
}

// One run of a job at a time, ended after its timeout; its letter goes through hc-hive send.
func TestPluginJob(t *testing.T) {
	e := newEcho(t)
	if code, out, errs := e.run("", "plugin", "run", "echo", "tick"); code != 0 {
		t.Fatalf("exit %d\n%s%s", code, out, errs)
	}
	if l := e.letters(); len(l) != 1 || l[0] != "echo-job: ECHO: tick" {
		t.Fatalf("letters %q", l)
	}
	unlock, err := lock.Flock(filepath.Join(e.dir, "echo/.job-tick.lock"), 0)
	if err != nil {
		t.Fatal(err)
	}
	code, _, errs := e.run("", "plugin", "run", "echo", "tick")
	unlock()
	if code != 0 || errs != "plugin run: echo tick is still running — this run skipped\n" || len(e.letters()) != 1 {
		t.Errorf("a run beside another: exit %d, %q, %d letters", code, errs, len(e.letters()))
	}
	for _, c := range []struct {
		plugin, job string
		code        int
		says        string
	}{
		{"echo", "sleepy", 124, "echo sleepy ran out of its 1s and was stopped\n"},
		{"echo", "nojob", 1, "plugin echo has no job nojob\n"},
		{"stray", "tick", 1, "plugin stray is not enabled (HIVE_PLUGINS)\n"},
	} {
		if code, _, errs := e.run("", "plugin", "run", c.plugin, c.job); code != c.code || !strings.HasSuffix(errs, c.says) {
			t.Errorf("%s %s: exit %d, %q; want %d, %q", c.plugin, c.job, code, errs, c.code, c.says)
		}
	}
}

// The commands of an enabled plugin, its own name and others it declares, with --front taken out.
func TestPluginCommands(t *testing.T) {
	e := newEcho(t)
	for _, c := range []struct {
		line string
		code int
		out  string
	}{
		{"echo --front x -v", 0, "echo says: --front x -v front=default\n"},
		{"--front web echo a", 0, "echo says: a front=web\n"},
		{"--front=web echo-x a", 0, "echo says: echo-x a front=web\n"},
		{"echo fail", 7, ""},
		{"--front nope echo a", 2, ""},
	} {
		if code, out, errs := e.run("", strings.Fields(c.line)...); code != c.code || out != c.out {
			t.Errorf("%s: exit %d, %q (%s); want %d, %q", c.line, code, out, errs, c.code, c.out)
		}
	}
}

// A handler that did its work only in part says so in its reply's warning, a line each; its note goes into
// the turn's letter. The event carries the drone with its report.
func TestPluginEvent(t *testing.T) {
	e := newEcho(t)
	_, _, errs := e.run(`HIVE_DRONE=beta|HC_HIVE_ROLE=drone|ECHO_EVENT_WARNING=the start writes wait\nfor the sync`,
		"hook", "drone-turn", "turn ended (report: BLOCKED)", "")
	for _, want := range []string{"plugin echo: the start writes wait\n", "plugin echo: for the sync\n"} {
		if !strings.Contains(errs, want) {
			t.Errorf("stderr lacks %q: %q", want, errs)
		}
	}
	if l := e.letters(); len(l) != 1 || l[0] != "beta: turn ended (report: BLOCKED, echo saw drone.turn_ended)" {
		t.Errorf("letters %q", l)
	}
	log, _ := os.ReadFile(filepath.Join(e.dir, "../echo.log"))
	var ev hiveplugin.Event
	for _, l := range strings.Split(string(log), "\n") {
		if _, js, ok := strings.Cut(l, "echo event  "); ok {
			if err := json.Unmarshal([]byte(strings.TrimSpace(js)), &ev); err != nil {
				t.Fatalf("%v: %s", err, js)
			}
		}
	}
	if ev.Drone == nil || ev.Drone.Name != "beta" || ev.Front != "default" || ev.Report == nil || !ev.Report.Written || ev.Report.Status != "BLOCKED" {
		t.Errorf("event %+v", ev)
	}
}

// What a plugin reads of the swarm while no core answers: every drone is dead, and it can tell why.
func TestStateWithoutACore(t *testing.T) {
	e := newEcho(t)
	_, out, errs := e.run("", "state", "--json")
	var s hiveplugin.Swarm
	if err := json.Unmarshal([]byte(out), &s); err != nil {
		t.Fatalf("%v: %s%s", err, out, errs)
	}
	if s.HerdrReachable || len(s.Fronts) != 2 || s.Fronts[1].Description != "the web shop" || len(s.Fronts[0].Drones) != 1 {
		t.Fatalf("state: %s", out)
	}
	if d := s.Fronts[0].Drones[0]; d.Status != "dead" || d.Brief.Title != "The beta task" || d.Report.Status != "BLOCKED" || !d.Report.Written {
		t.Errorf("beta: %+v", d)
	}
}
