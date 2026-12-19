package cli

import (
	"encoding/json/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine/opencode"
)

// opencode drones through the hive commands, with the stand-in herdr and a stand-in opencode
// (tests/fakes/opencode) on PATH.

// fakeOpencode builds the stand-in opencode, puts it first on PATH and installs the hive-drone
// plugin into HIVE_DIR, as hive install does. Without it PATH is cut down to the stand-in herdr
// and the system directories, so the opencode of the machine running the tests is never found.
func fakeOpencode(t *testing.T, install bool) {
	t.Helper()
	fakeHerdr, _ := filepath.Abs("../../tests/fake-herdr")
	path := fakeHerdr + ":/usr/bin:/bin"
	if install {
		bin := t.TempDir()
		gobin := filepath.Join(runtime.GOROOT(), "bin", "go")
		if out, err := exec.Command(gobin, "build", "-o", filepath.Join(bin, "opencode"), "../../tests/fakes/opencode").CombinedOutput(); err != nil {
			t.Fatalf("building the stand-in opencode: %s\n%s", err, out)
		}
		path = bin + ":" + path
		if _, err := opencode.InstallPlugin(os.Getenv("HIVE_DIR")); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", path)
}

// herdrCalls are the stand-in herdr's calls, each argument whole.
func herdrCalls(t *testing.T) [][]string {
	t.Helper()
	data, _ := os.ReadFile(os.Getenv("FAKE_HERDR_LOG") + ".jsonl")
	var out [][]string
	for _, l := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if l == "" {
			continue
		}
		var c []string
		if err := json.Unmarshal([]byte(l), &c); err != nil {
			t.Fatalf("herdr log line %q: %s", l, err)
		}
		out = append(out, c[1:]) // without the program name
	}
	return out
}

// callsOf are the calls that start with the given words.
func callsOf(t *testing.T, words ...string) [][]string {
	var out [][]string
	for _, c := range herdrCalls(t) {
		if len(c) >= len(words) && slices.Equal(c[:len(words)], words) {
			out = append(out, c)
		}
	}
	return out
}

// envOf is the --env of a tab or workspace create call.
func envOf(call []string) map[string]string {
	env := map[string]string{}
	for i := 0; i+1 < len(call); i++ {
		if call[i] == "--env" {
			k, v, _ := strings.Cut(call[i+1], "=")
			env[k] = v
		}
	}
	return env
}

// afterDash is what follows `--` in an agent start call.
func afterDash(call []string) []string {
	i := slices.Index(call, "--")
	return call[i+1:]
}

func TestOpencodeSpawn(t *testing.T) {
	d := swarm(t)
	fakeOpencode(t, true)
	home := os.Getenv("HOME")
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	os.WriteFile(filepath.Join(home, ".claude/CLAUDE.md"), []byte("owner rules\n"), 0o644)
	cwd := t.TempDir()
	os.WriteFile(filepath.Join(cwd, "CLAUDE.md"), []byte("project rules\n"), 0o644)

	code, out, errs := run(t, "spawn", "gamma", "--engine", "opencode", "--model", "groq/openai/gpt-oss-20b", "--cwd", cwd, "--account", "work")
	if code != 0 {
		t.Fatalf("spawn: exit %d\n%s%s", code, out, errs)
	}
	// No account is picked or checked, and the one named is said to be ignored.
	if !strings.Contains(errs, "spawn: account work ignored — opencode drones run without hive accounts") || strings.Contains(out, "spawn: account ") {
		t.Errorf("account handling:\n%s%s", out, errs)
	}
	meta, err := drone.LoadMeta(filepath.Join(d, "drones/gamma/meta.json"))
	if err != nil {
		t.Fatal(err)
	}
	// opencode makes the session at the first prompt: hive records none yet.
	if meta.Get("engine") != "opencode" || meta.Get("model") != "groq/openai/gpt-oss-20b" || meta.Get("account") != "" || meta.Get("session_id") != "" {
		t.Errorf("meta: %s", meta.JQ())
	}
	if !strings.Contains(out, "model=groq/openai/gpt-oss-20b account=opencode") {
		t.Errorf("spawn lines:\n%s", out)
	}

	starts := callsOf(t, "agent", "start", "gamma")
	if len(starts) != 1 || !slices.Contains(starts[0], "opencode") || starts[0][slices.Index(starts[0], "--kind")+1] != "opencode" {
		t.Fatalf("agent start: %q", starts)
	}
	if got, want := afterDash(starts[0]), []string{"--standalone", "--auto"}; !slices.Equal(got, want) {
		t.Errorf("argv %q, want %q", got, want)
	}
	creates := callsOf(t, "tab", "create")
	if len(creates) != 1 {
		t.Fatalf("tab create: %q", creates)
	}
	env := envOf(creates[0])
	protocol := filepath.Join(d, "drones/gamma", opencode.ProtocolFile)
	wantCfg := `{"plugins":["` + filepath.Join(d, opencode.PluginDir) + `"],"instructions":["` + protocol + `","` + filepath.Join(home, ".claude/CLAUDE.md") + `","` + filepath.Join(cwd, "CLAUDE.md") + `"],` +
		`"model":"groq/openai/gpt-oss-20b",` +
		`"permission":{"bash":{"*":"allow",` + denyJSON(opencode.DenyGlobs(opencode.DefaultDeny)) + `},"question":"deny"},` +
		`"compaction":{"auto":false},"autoupdate":false}`
	if env["OPENCODE_CONFIG_CONTENT"] != wantCfg {
		t.Errorf("OPENCODE_CONFIG_CONTENT\n got %s\nwant %s", env["OPENCODE_CONFIG_CONTENT"], wantCfg)
	}
	for k, v := range map[string]string{"HIVE_DRONE": "gamma", "HIVE_DIR": d, "HIVE_FRONT": "default",
		"OPENCODE_DISABLE_CLAUDE_CODE_PROMPT": "1", "OPENCODE_DISABLE_AUTOUPDATE": "1", "TMPDIR": meta.Get("tmp")} {
		if env[k] != v {
			t.Errorf("env %s=%q, want %q", k, env[k], v)
		}
	}
	if env["HIVE_BIN"] == "" || env["CLAUDE_CONFIG_DIR"] != "" || env["CLAUDE_CODE_TMPDIR"] != "" {
		t.Errorf("env: %v", env)
	}
	if p, _ := os.ReadFile(protocol); !strings.Contains(string(p), "You are drone 'gamma' in a swarm") {
		t.Errorf("protocol.md: %q", p)
	}
}

func TestOpencodeSpawnTakesTheMachineKnobs(t *testing.T) {
	d := swarm(t)
	fakeOpencode(t, true)
	rules := filepath.Join(t.TempDir(), "rules.md")
	os.WriteFile(rules, []byte("rules\n"), 0o644)
	os.WriteFile(filepath.Join(d, "hive.conf"), []byte("HIVE_ENGINE=opencode\nHIVE_OPENCODE_MODEL=anthropic/claude-x\n"+
		"HIVE_DRONE_DISALLOWED_TOOLS=Agent,Task,PushNotification,WebFetch\nHIVE_OPENCODE_DENY=npm publish*\nHIVE_OPENCODE_RULES="+rules+"\n"), 0o644)
	cwd := t.TempDir()
	code, out, errs := run(t, "spawn", "gamma", "--cwd", cwd)
	if code != 0 {
		t.Fatalf("spawn: exit %d\n%s%s", code, out, errs)
	}
	cfg := envOf(callsOf(t, "tab", "create")[0])["OPENCODE_CONFIG_CONTENT"]
	for _, want := range []string{
		`{"plugins":["` + filepath.Join(d, opencode.PluginDir) + `"],"instructions":["` + filepath.Join(d, "drones/gamma/protocol.md") + `","` + rules + `"],"model":"anthropic/claude-x",`,
		`"*\"git -* checkout --*":"deny","npm publish*":"deny","* npm publish*":"deny","*/npm publish*":"deny","*'npm publish*":"deny","*\"npm publish*":"deny"},"question":"deny","task":"deny","webfetch":"deny"},`,
	} {
		if !strings.Contains(cfg, want) {
			t.Errorf("config lacks %s:\n%s", want, cfg)
		}
	}
}

// An opencode past the verified line still runs a drone, and spawn says it was not verified.
func TestOpencodeNewerThanVerified(t *testing.T) {
	swarm(t)
	fakeOpencode(t, true)
	t.Setenv("FAKE_OPENCODE_VERSION", "2.6.0")
	code, out, errs := run(t, "spawn", "gamma", "--engine", "opencode", "--model", "a/b", "--cwd", t.TempDir())
	if code != 0 || !strings.Contains(errs, "spawn: opencode 2.6.0 is newer than the 2.5 line hive was verified on") {
		t.Errorf("exit %d\n%s%s", code, out, errs)
	}
}

// A rules file the setting names but that is not there is said at spawn: the drone would start
// without the owner's boundaries.
func TestOpencodeSpawnSaysTheOwnersRulesAreMissing(t *testing.T) {
	swarm(t)
	fakeOpencode(t, true)
	missing := filepath.Join(t.TempDir(), "CLAUDE.md")
	t.Setenv("HIVE_OPENCODE_RULES", missing)
	code, out, errs := run(t, "spawn", "gamma", "--engine", "opencode", "--model", "a/b", "--cwd", t.TempDir())
	if code != 0 || !strings.Contains(errs, "spawn: the owner's rules file "+missing+" is not there — gamma starts without it") {
		t.Errorf("exit %d\n%s%s", code, out, errs)
	}
}

// Every refusal comes before anything is opened in herdr or written for the drone.
func TestOpencodeSpawnRefusals(t *testing.T) {
	cases := []struct {
		name    string
		install bool
		plugin  string // "missing": no plugin installed; "stale": another version's
		env     map[string]string
		args    []string
		stderr  string
	}{
		{"opencode not on PATH", false, "", nil, []string{"--engine", "opencode", "--model", "a/b"}, "opencode is not on PATH"},
		{"opencode too old", true, "", map[string]string{"FAKE_OPENCODE_VERSION": "2.5.0"}, []string{"--engine", "opencode", "--model", "a/b"}, "opencode 2.5.0 is too old for a drone — 2.5.1 or newer is needed"},
		{"no model", true, "", nil, []string{"--engine", "opencode"}, "an opencode drone needs --model <provider>/<model> (or HIVE_OPENCODE_MODEL)"},
		{"malformed model", true, "", nil, []string{"--engine", "opencode", "--model", "gpt-4"}, "has model 'gpt-4' — opencode takes <provider>/<model>"},
		{"--model on claude", true, "", nil, []string{"--model", "a/b"}, "--model is for drones of other engines; claude drones run HIVE_MODEL (opus)"},
		{"unknown engine", true, "", nil, []string{"--engine", "nope"}, "spawn: unknown engine 'nope' (known: "},
		{"plugin not installed", true, "missing", nil, []string{"--engine", "opencode", "--model", "a/b"}, "the hive-drone plugin is not installed in "},
		{"plugin of another version", true, "stale", nil, []string{"--engine", "opencode", "--model", "a/b"}, "is version 0123456789abcdef, this hive ships " + opencode.PluginVersion() + " — run 'hive install'"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := swarm(t)
			fakeOpencode(t, c.install)
			switch dir := filepath.Join(d, opencode.PluginDir); c.plugin {
			case "missing":
				os.RemoveAll(dir)
			case "stale":
				os.WriteFile(filepath.Join(dir, opencode.StampFile), []byte("0123456789abcdef\n"), 0o644)
			}
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			code, out, errs := run(t, append([]string{"spawn", "gamma"}, c.args...)...)
			if code != 1 || !strings.Contains(errs, c.stderr) {
				t.Errorf("exit %d, want 1 with %q\n%s%s", code, c.stderr, out, errs)
			}
			if calls := herdrCalls(t); len(calls) != 0 {
				t.Errorf("herdr was called: %q", calls)
			}
			if _, err := os.Stat(filepath.Join(d, "drones/gamma")); err == nil {
				t.Errorf("the drone's directory was created")
			}
		})
	}
	t.Run("a tool opencode has no name for", func(t *testing.T) {
		swarm(t)
		fakeOpencode(t, true)
		t.Setenv("HIVE_DRONE_DISALLOWED_TOOLS", "Agent,Frobnicate")
		code, _, errs := run(t, "spawn", "gamma", "--engine", "opencode", "--model", "a/b")
		if code != 1 || !strings.Contains(errs, "opencode has no tool 'Frobnicate' to take away") {
			t.Errorf("exit %d: %s", code, errs)
		}
		if c := append(callsOf(t, "tab", "create"), callsOf(t, "workspace", "create")...); len(c) != 0 {
			t.Errorf("a pane was opened: %q", c)
		}
	})
}

// revive and move resume the session on the engine and model the drone was spawned with, and a
// meta opencode could not resume from is refused before anything is closed.
func TestOpencodeReviveAndMove(t *testing.T) {
	d := swarm(t)
	fakeOpencode(t, true)
	cwd := t.TempDir()
	if code, out, errs := run(t, "spawn", "gamma", "--engine", "opencode", "--model", "a/b", "--cwd", cwd); code != 0 {
		t.Fatalf("spawn: exit %d\n%s%s", code, out, errs)
	}
	metaPath := filepath.Join(d, "drones/gamma/meta.json")

	// Before its first prompt the drone has no session to resume: refused, nothing closed.
	before := len(herdrCalls(t))
	code, _, errs := run(t, "revive", "gamma")
	if code != 1 || !strings.Contains(errs, "revive: gamma has no opencode session yet") || !strings.Contains(errs, "nothing closed") {
		t.Errorf("revive before the first prompt: exit %d %s", code, errs)
	}
	for _, c := range herdrCalls(t)[before:] {
		if c[1] == "close" {
			t.Errorf("closed before refusing: %q", c)
		}
	}
	// herdr's opencode integration saw the session: revive finds it there and records it.
	const sid = "ses_d7408609fffePR0pzXDgdtcVeM"
	t.Setenv("FAKE_SESSION_ID", sid)

	code, out, errs := run(t, "revive", "gamma", "--account", "work")
	if code != 0 || !strings.Contains(errs, "revive: --account ignored — opencode drones run without hive accounts") {
		t.Fatalf("revive: exit %d\n%s%s", code, out, errs)
	}
	starts := callsOf(t, "agent", "start", "gamma")
	if len(starts) != 2 || !slices.Equal(afterDash(starts[1]), []string{"--standalone", "--auto", "--session", sid}) {
		t.Errorf("agent starts: %q", starts)
	}
	meta, _ := drone.LoadMeta(metaPath)
	if meta.Get("engine") != "opencode" || meta.Get("model") != "a/b" || meta.Get("session_id") != sid {
		t.Errorf("meta after revive: %s", meta.JQ())
	}

	code, out, errs = run(t, "move", "gamma", "web")
	if code != 0 {
		t.Fatalf("move: exit %d\n%s%s", code, out, errs)
	}
	moved, _ := drone.LoadMeta(filepath.Join(d, "fronts/web/drones/gamma/meta.json"))
	if moved.Get("engine") != "opencode" || moved.Get("model") != "a/b" || moved.Get("session_id") != sid {
		t.Errorf("meta after move: %s", moved.JQ())
	}
	creates := callsOf(t, "tab", "create")
	if env := envOf(creates[len(creates)-1]); env["HIVE_FRONT"] != "web" ||
		!strings.Contains(env["OPENCODE_CONFIG_CONTENT"], filepath.Join(d, "fronts/web/drones/gamma/protocol.md")) {
		t.Errorf("the moved drone's env: %v", env)
	}

	os.WriteFile(filepath.Join(d, "fronts/web/drones/gamma/meta.json"), []byte(`{"name":"gamma","pane_id":"w1:p9","session_id":"0b6f-uuid","cwd":"`+cwd+`","engine":"opencode","model":"a/b"}`), 0o644)
	before = len(herdrCalls(t))
	code, _, errs = run(t, "--front", "web", "revive", "gamma")
	if code != 1 || !strings.Contains(errs, "opencode takes only ids starting with 'ses' — nothing closed") {
		t.Errorf("revive of a bad meta: exit %d %s", code, errs)
	}
	for _, c := range herdrCalls(t)[before:] {
		if c[1] == "close" {
			t.Errorf("closed before refusing: %q", c)
		}
	}

	// A hive upgraded without `hive install`: the drone keeps its pane, it is not closed for a
	// start that cannot happen.
	os.WriteFile(filepath.Join(d, "fronts/web/drones/gamma/meta.json"), []byte(`{"name":"gamma","pane_id":"w1:p9","session_id":"`+sid+`","cwd":"`+cwd+`","engine":"opencode","model":"a/b"}`), 0o644)
	os.WriteFile(filepath.Join(d, opencode.PluginDir, opencode.StampFile), []byte("0123456789abcdef\n"), 0o644)
	before = len(herdrCalls(t))
	code, _, errs = run(t, "--front", "web", "revive", "gamma")
	if code != 1 || !strings.Contains(errs, "run 'hive install'") {
		t.Errorf("revive on a stale plugin: exit %d %s", code, errs)
	}
	for _, c := range herdrCalls(t)[before:] {
		if c[1] == "close" {
			t.Errorf("closed before refusing: %q", c)
		}
	}
}

func TestOpencodeAdoptAndUnblockRefuse(t *testing.T) {
	d := swarm(t)
	t.Setenv("FAKE_PANE_AGENT", "opencode")
	code, _, errs := run(t, "adopt", "stray", "w4:p2")
	if code != 1 || !strings.Contains(errs, "pane w4:p2 hosts an agent of engine opencode — hive cannot adopt it") {
		t.Errorf("adopt: exit %d %s", code, errs)
	}
	if calls := callsOf(t, "agent", "rename"); len(calls) != 0 {
		t.Errorf("adopt renamed the agent: %q", calls)
	}

	os.WriteFile(filepath.Join(d, "drones/beta/meta.json"), []byte(`{"name":"beta","pane_id":"w1:p5","engine":"opencode","model":"a/b","session_id":"ses_1"}`), 0o644)
	code, out, _ := run(t, "unblock", "beta")
	if code != 1 || !strings.Contains(out, "unblock: beta is not stuck on a dialog hive can answer") {
		t.Errorf("unblock: exit %d %s", code, out)
	}
}

// denyJSON is globs as the deny entries of opencode's bash permission object.
func denyJSON(globs []string) string {
	var b strings.Builder
	for i, g := range globs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(strconv.Quote(g) + `:"deny"`)
	}
	return b.String()
}

// hive ctx of an opencode drone shows the context its last turn end recorded (.context, written
// by the hive-drone plugin's turn event), and ctx allow counts from it.
func TestOpencodeCtxReadsTheRecordedContext(t *testing.T) {
	d := swarm(t)
	dd := filepath.Join(d, "drones/beta")
	os.WriteFile(filepath.Join(dd, "meta.json"), []byte(`{"name": "beta", "pane_id": "w1:p5", "engine": "opencode", "ctx_limit": "600000"}`), 0o644)
	os.WriteFile(filepath.Join(dd, ".context"), []byte(`{"tokens":750000,"at":1766000000}`), 0o644)
	if code, out, errs := run(t, "ctx", "beta"); code != 0 || out != "ctx: beta — context ~750k at its last turn end, limit 600k\n" {
		t.Fatalf("ctx: exit %d\n%s%s", code, out, errs)
	}
	if code, out, errs := run(t, "ctx", "beta", "allow"); code != 0 || !strings.Contains(out, "limit 1000k") {
		t.Fatalf("ctx allow: exit %d\n%s%s", code, out, errs)
	}
}
