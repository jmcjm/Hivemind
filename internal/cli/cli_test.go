package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/herdr"
)

// swarm lays out a HIVE_DIR: drone beta in the default front (coordinator pane p0), drone alpha
// in front web (coordinator pane p1), front ops empty, account "work" in accounts.conf and
// account "alt" logged in under HOME.
func swarm(t *testing.T) (hiveDir string) {
	t.Helper()
	home, d := t.TempDir(), t.TempDir()
	for _, p := range []string{"drones/beta", "fronts/web/drones/alpha", "fronts/ops"} {
		if err := os.MkdirAll(filepath.Join(d, p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		filepath.Join(d, "coord.pane"):                        "p0\n",
		filepath.Join(d, "drones/beta/meta.json"):             `{"name": "beta", "pane_id": "w1:p5"}`,
		filepath.Join(d, "fronts/web/drones/alpha/meta.json"): `{"name": "alpha", "pane_id": "w2:p5"}`,
		filepath.Join(d, "fronts/web/coord.pane"):             "p1\n",
		filepath.Join(d, "accounts.conf"):                     "max_age = 30\n# account nope\naccount work prio=1\naccount\n",
		filepath.Join(home, ".claude-alt/.credentials.json"):  "{}",
	}
	for p, s := range files {
		os.MkdirAll(filepath.Dir(p), 0o755)
		if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	os.MkdirAll(filepath.Join(home, ".claude-empty"), 0o755) // no credentials: no account
	fakeHerdr, _ := filepath.Abs("../../tests/fake-herdr")
	t.Setenv("HOME", home)
	t.Setenv("HIVE_DIR", d)
	t.Setenv("PATH", fakeHerdr+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("FAKE_HERDR_LOG", filepath.Join(t.TempDir(), "herdr.log"))
	for _, k := range []string{"HIVE_FRONT", "HIVE_DRONE", "HERDR_PANE_ID"} {
		t.Setenv(k, "")
		os.Unsetenv(k)
	}
	return d
}

func run(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	root := NewRoot(&App{Config: cfg, Herdr: herdr.Exec{}, Build: Build{Version: "v9.9.9", Commit: "abc"}})
	var out, errb bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&errb)
	code = Main(root, args, &errb)
	return code, out.String(), errb.String()
}

// candidates runs a Tab request and returns the offered words, without cobra's directive line.
func candidates(t *testing.T, line ...string) []string {
	t.Helper()
	code, out, errs := run(t, append([]string{"__completeNoDesc"}, line...)...)
	if code != 0 {
		t.Fatalf("__complete %q: exit %d, %s", line, code, errs)
	}
	var ws []string
	for _, l := range strings.Split(strings.TrimRight(out, "\n"), "\n") {
		if strings.HasPrefix(l, ":") {
			break
		}
		ws = append(ws, l)
	}
	return ws
}

func TestCommands(t *testing.T) {
	cases := []struct {
		name   string
		env    map[string]string
		args   []string
		code   int
		stdout string // substring
		stderr string // exact
	}{
		{name: "no argument: help, exit 0", args: nil, code: 0, stdout: "Available Commands:"},
		{name: "unknown command: exit 1", args: []string{"bogus"}, code: 1, stderr: "hive: unknown command \"bogus\" for \"hive\"\n"},
		{name: "version", args: []string{"version"}, code: 0, stdout: "hive v9.9.9 abc\n"},
		{name: "gate: a description with dashes is not a flag", env: map[string]string{"HIVE_DRONE": "kafka"}, args: []string{"gate", "enter", "--full suite, ~5 min", "--", "-x"}, code: 0, stdout: "gate: kafka ENTER --full suite, ~5 min -- -x\n"},
		{name: "gate: --front before the command names its coordinator", args: []string{"--front", "web", "gate", "release", "-n"}, code: 0, stdout: "gate: web:coord RELEASE -n\n"},
		{name: "gate: force-release reason with dashes", args: []string{"gate", "force-release", "kafka", "--gone", "-f"}, code: 0, stdout: "gate: coord CLOSED the window of drone kafka — --gone -f\n"},
		{name: "say: text with dashes is not a flag", args: []string{"say", "beta", "--", "fix", "--force"}, code: 0, stdout: "say: beta <- -- fix --force\n"},
		{name: "say: a leading dash word is text", args: []string{"say", "beta", "-n", "--x=1"}, code: 0, stdout: "say: beta <- -n --x=1\n"},
		{name: "say: --front before the command", args: []string{"--front", "web", "say", "alpha", "-x"}, code: 0, stdout: "say: alpha <- -x\n"},
		{name: "unknown front", args: []string{"--front", "nope", "status"}, code: 1, stderr: "hive: unknown front 'nope' — create it: hive front add nope\n"},
		{name: "empty --front", args: []string{"--front", "", "send", "coord", "x"}, code: 1, stderr: "hive: usage: hive --front <name> <command> ...\n"},
		{name: "ctx: a drone never measured", args: []string{"ctx", "beta"}, code: 0, stdout: "ctx: beta — context ? at its last turn end, limit 600k\n"},
		{name: "front given after the command", args: []string{"status", "--front", "nope"}, code: 1, stderr: "hive: unknown front 'nope' — create it: hive front add nope\n"},
		{name: "bad front from env", env: map[string]string{"HIVE_FRONT": "Web"}, args: []string{"fronts"}, code: 1, stderr: "hive: front 'Web' rejected: [a-z][a-z0-9_-]{0,15}, not 'default'\n"},
		{name: "herdr missing", env: map[string]string{"PATH": "/nonexistent"}, args: []string{"status"}, code: 1, stderr: "hive: herdr not found in PATH\n"},
		{name: "version without herdr", env: map[string]string{"PATH": "/nonexistent"}, args: []string{"version"}, code: 0, stdout: "hive v9.9.9"},
		{name: "completion script without herdr", env: map[string]string{"PATH": "/nonexistent"}, args: []string{"completion", "zsh"}, code: 0, stdout: "#compdef hive"},
		{name: "send: a subject with dashes is not a flag", args: []string{"send", "beta", "-x -- --force", "--body", "-b"}, code: 0, stdout: "send: coord -> beta: -x -- --force\n"},
		{name: "send: --front before the command", args: []string{"--front", "web", "send", "alpha", "--", "--body", "x"}, code: 0, stdout: "send: coord -> alpha: --\n"},
		{name: "send: unknown front of an address", args: []string{"send", "nope:coord", "s", "--body", ""}, code: 1, stderr: "send: unknown front 'nope' — not sent to nope:coord\n"},
		{name: "bash completion script", args: []string{"completion", "bash"}, code: 0, stdout: "__start_hive"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			swarm(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			code, out, errs := run(t, tc.args...)
			if code != tc.code || !strings.Contains(out, tc.stdout) || (tc.stderr != "" && errs != tc.stderr) {
				t.Errorf("hive %q: exit %d\nstdout: %s\nstderr: %q\nwant exit %d, stdout with %q, stderr %q",
					tc.args, code, out, errs, tc.code, tc.stdout, tc.stderr)
			}
		})
	}
}

// An hc-hive session passes hc-hive's data directory as HIVE_DIR: hive refuses it rather than act
// on hc-hive's drones and mail.
func TestHCHiveDirRefused(t *testing.T) {
	d := swarm(t)
	os.Remove(filepath.Join(d, "coord.pane")) // hc-hive's directory knows no panes
	os.RemoveAll(filepath.Join(d, "fronts"))
	os.WriteFile(filepath.Join(d, "drones/beta/meta.json"), []byte(`{"name": "beta", "terminal": "t1", "task": "pane_id"}`), 0o644)
	os.WriteFile(filepath.Join(d, ".hc-hive-dir"), nil, 0o644)
	code, out, errs := run(t, "send", "beta", "s", "--body", "b")
	if code != 1 || !strings.Contains(errs, "is hc-hive's data directory") {
		t.Fatalf("hive send in hc-hive's directory: exit %d, stdout %q, stderr %q", code, out, errs)
	}
	if letters, _ := filepath.Glob(filepath.Join(d, "mail/beta/*.json")); len(letters) != 0 {
		t.Fatalf("a letter was written into hc-hive's directory: %v", letters)
	}
}

func TestFrontExported(t *testing.T) {
	swarm(t)
	run(t, "--front", "web", "status")
	if got := os.Getenv("HIVE_FRONT"); got != "web" {
		t.Errorf("HIVE_FRONT = %q after --front web, want web", got)
	}
	t.Setenv("HERDR_PANE_ID", "p0")
	os.Unsetenv("HIVE_FRONT")
	run(t, "status")
	if v, ok := os.LookupEnv("HIVE_FRONT"); !ok || v != "" {
		t.Errorf("HIVE_FRONT = %q (set=%v) for the default front, want set and empty", v, ok)
	}
}

func TestCompletion(t *testing.T) {
	cases := []struct {
		name string
		env  map[string]string
		line []string
		want string
	}{
		{name: "commands", line: []string{"sp"}, want: "spawn"},
		{name: "drones of the default front", line: []string{"say", ""}, want: "beta"},
		{name: "--front before the command", line: []string{"--front", "web", "say", ""}, want: "alpha"},
		{name: "--front after the command", line: []string{"say", "--front", "web", ""}, want: "alpha"},
		{name: "HIVE_FRONT", env: map[string]string{"HIVE_FRONT": "web"}, line: []string{"kill", ""}, want: "alpha"},
		{name: "coordinator pane", env: map[string]string{"HERDR_PANE_ID": "p1"}, line: []string{"report", ""}, want: "alpha"},
		{name: "a drone's pane is not looked up", env: map[string]string{"HERDR_PANE_ID": "p1", "HIVE_DRONE": "x"}, line: []string{"report", ""}, want: "beta"},
		{name: "missing front has no drones", line: []string{"--front", "gone", "say", ""}, want: ""},
		{name: "only the first argument", line: []string{"say", "beta", ""}, want: ""},
		{name: "task: drone then file", line: []string{"task", ""}, want: "beta"},
		{name: "status: every argument", line: []string{"status", "beta", ""}, want: "beta"},
		{name: "fronts for --front", line: []string{"--front", ""}, want: "default ops web"},
		{name: "fronts for move", line: []string{"move", "beta", ""}, want: "default ops web"},
		{name: "send targets", line: []string{"send", ""}, want: "coord all beta ops:coord web:coord"},
		{name: "send targets in a front", line: []string{"--front", "web", "send", ""}, want: "coord all alpha default:coord ops:coord"},
		{name: "inbox boxes", line: []string{"inbox", ""}, want: "coord beta"},
		{name: "accounts", line: []string{"spawn", "--account", ""}, want: "alt default work"},
		{name: "flags", line: []string{"kill", "--"}, want: "--front --help --purge"},
		{name: "front subcommands", line: []string{"front", ""}, want: "add describe rm list"},
		{name: "front rm", line: []string{"front", "rm", ""}, want: "ops web"},
		{name: "front add takes a new name", line: []string{"front", "add", ""}, want: ""},
		{name: "gate queue", line: []string{"gate", "queue", ""}, want: "set pop clear list"},
		{name: "gate queue set", line: []string{"gate", "queue", "set", "beta", ""}, want: "beta"},
		{name: "gate force-release", line: []string{"gate", "force-release", ""}, want: "beta"},
		{name: "no ct in the core", line: []string{"c"}, want: "clean clear completion coord coord-start ctx"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			d := swarm(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}
			if got := strings.Join(candidates(t, tc.line...), " "); got != tc.want {
				t.Errorf("Tab after %q: %q, want %q", tc.line, got, tc.want)
			}
			// A Tab only reads: no drones/ or mail/ appear, not even for the default front.
			if _, err := os.Stat(filepath.Join(d, "mail")); err == nil {
				t.Error("completion created mail/")
			}
		})
	}
}
