package cli

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/drone"
)

// codex drones through the hive commands, with the stand-in herdr and a stand-in codex
// (tests/fakes/codex) on PATH.

// fakeCodex builds the stand-in codex and puts it first on PATH; without install PATH holds only
// the stand-in herdr and the system directories, so the machine's own codex is never found. The
// default account (~/.codex) is logged in.
func fakeCodex(t *testing.T, install bool) {
	t.Helper()
	fakeHerdr, _ := filepath.Abs("../../tests/fake-herdr")
	path := fakeHerdr + ":/usr/bin:/bin"
	if install {
		bin := t.TempDir()
		gobin := filepath.Join(runtime.GOROOT(), "bin", "go")
		if out, err := exec.Command(gobin, "build", "-o", filepath.Join(bin, "codex"), "../../tests/fakes/codex").CombinedOutput(); err != nil {
			t.Fatalf("building the stand-in codex: %s\n%s", err, out)
		}
		path = bin + ":" + path
	}
	t.Setenv("PATH", path)
	codexAccount(t, "")
}

// codexAccount makes a logged-in codex account under HOME: ~/.codex, or ~/.codex-<name>.
func codexAccount(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(os.Getenv("HOME"), ".codex")
	if name != "" {
		dir += "-" + name
	}
	os.MkdirAll(dir, 0o700)
	os.WriteFile(filepath.Join(dir, "auth.json"), []byte("{}"), 0o600)
	return dir
}

const codexSID = "01a28bb1-7d92-78c3-adac-ca62fdb1e101"

// codexRollout records thread codexSID in an account, as codex does after the first prompt.
func codexRollout(t *testing.T, accountDir string) string {
	t.Helper()
	day := filepath.Join(accountDir, "sessions/2026/12/19")
	os.MkdirAll(day, 0o755)
	p := filepath.Join(day, "rollout-2026-12-19T01-26-34-"+codexSID+".jsonl")
	os.WriteFile(p, []byte(`{"type":"session_meta","payload":{"id":"`+codexSID+`"}}`+"\n"), 0o644)
	return p
}

var yolo = []string{"--dangerously-bypass-approvals-and-sandbox", "--dangerously-bypass-hook-trust"}

func TestCodexSpawn(t *testing.T) {
	d := swarm(t)
	fakeCodex(t, true)
	home := os.Getenv("HOME")
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	os.WriteFile(filepath.Join(home, ".claude/CLAUDE.md"), []byte("owner rules\n"), 0o644)
	cwd := t.TempDir()
	t.Setenv("HIVE_ACCOUNT", "work") // a Claude Code account: not for codex
	t.Setenv("HIVE_CODEX_EFFORT", "high")
	t.Setenv("HIVE_CODEX_DENY", "npm publish*") // the herdr server's environment lacks it

	code, out, errs := run(t, "spawn", "kappa", "--engine", "codex", "--model", "gpt-6.3-astra", "--cwd", cwd)
	if code != 0 {
		t.Fatalf("spawn: exit %d\n%s%s", code, out, errs)
	}
	starts := callsOf(t, "agent", "start", "kappa")
	if len(starts) != 1 || starts[0][slices.Index(starts[0], "--kind")+1] != "codex" {
		t.Fatalf("agent start: %q", starts)
	}
	if got, want := afterDash(starts[0]), append(slices.Clone(yolo), "-p", "hive-kappa", "-m", "gpt-6.3-astra"); !slices.Equal(got, want) {
		t.Errorf("argv %q, want %q", got, want)
	}
	meta, _ := drone.LoadMeta(filepath.Join(d, "drones/kappa/meta.json"))
	if meta.Get("engine") != "codex" || meta.Get("model") != "gpt-6.3-astra" || meta.Get("session_id") != "" || meta.Get("account") != "" {
		t.Errorf("meta: %s", meta.JQ())
	}
	env := envOf(callsOf(t, "tab", "create")[0])
	for k, v := range map[string]string{"HIVE_DRONE": "kappa", "HIVE_DIR": d, "HIVE_FRONT": "default", "TMPDIR": meta.Get("tmp"), "HIVE_CODEX_DENY": "npm publish*"} {
		if env[k] != v {
			t.Errorf("env %s=%q, want %q", k, env[k], v)
		}
	}
	if _, ok := env["CODEX_HOME"]; ok || env["CLAUDE_CONFIG_DIR"] != "" {
		t.Errorf("the default account gets no CODEX_HOME and no Claude dir: %v", env)
	}
	prof := filepath.Join(home, ".codex/hive-kappa.config.toml")
	fi, err := os.Stat(prof)
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("profile %s: %v", prof, err)
	}
	b, _ := os.ReadFile(prof)
	for _, want := range []string{"You are drone 'kappa'", "owner rules", `model_reasoning_effort = "high"`,
		`[projects."` + cwd + `"]`, "hook drone-event turn --engine codex", "hook drone-deny --engine codex"} {
		if !strings.Contains(string(b), want) {
			t.Errorf("profile lacks %q", want)
		}
	}

	// A named account: its directory is CODEX_HOME, the profile goes there.
	work := codexAccount(t, "work")
	t.Setenv("HIVE_CODEX_ACCOUNT", "work")
	if code, out, errs := run(t, "spawn", "lambda", "--engine", "codex", "--cwd", cwd); code != 0 {
		t.Fatalf("spawn lambda: exit %d\n%s%s", code, out, errs)
	}
	starts = callsOf(t, "agent", "start", "lambda")
	if got, want := afterDash(starts[0]), append(slices.Clone(yolo), "-p", "hive-lambda"); !slices.Equal(got, want) {
		t.Errorf("argv without a model %q, want %q", got, want)
	}
	if env := envOf(callsOf(t, "tab", "create")[1]); env["CODEX_HOME"] != work {
		t.Errorf("CODEX_HOME %q, want %q", env["CODEX_HOME"], work)
	}
	if _, err := os.Stat(filepath.Join(work, "hive-lambda.config.toml")); err != nil {
		t.Errorf("profile in the named account: %v", err)
	}
	if m, _ := drone.LoadMeta(filepath.Join(d, "drones/lambda/meta.json")); m.Get("account") != "work" {
		t.Errorf("meta: %s", m.JQ())
	}
}

func TestCodexSpawnRefusals(t *testing.T) {
	cases := []struct {
		name    string
		install bool
		env     map[string]string
		args    []string
		stderr  string
	}{
		{"codex not on PATH", false, nil, nil, "codex is not on PATH"},
		{"codex too old", true, map[string]string{"FAKE_CODEX_VERSION": "0.178.2"}, nil, "codex 0.178.2 is too old for a drone — 0.179.0 or newer is needed"},
		{"codex newer than verified", true, map[string]string{"FAKE_CODEX_VERSION": "0.180.0"}, nil, "codex 0.180.0 is newer than the versions hive was verified on (up to 0.179.x)"},
		{"no hook-trust flag", true, map[string]string{"FAKE_CODEX_NO_HOOK_TRUST": "1"}, nil, "has no --dangerously-bypass-hook-trust"},
		{"logged out", true, nil, []string{"--account", "empty"}, "codex account 'empty' is logged out (Not logged in)"},
		{"no account directory", true, nil, []string{"--account", "nope"}, "codex account 'nope': no directory"},
		{"a Claude model", true, nil, []string{"--model", "opus"}, "has model 'opus' — a Claude model"},
		{"a subagent switch codex lacks", true, map[string]string{"HIVE_DRONE_DISALLOWED_TOOLS": "PushNotification,Agent"}, nil, "codex cannot take 'Agent' away"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			d := swarm(t)
			fakeCodex(t, c.install)
			os.MkdirAll(filepath.Join(os.Getenv("HOME"), ".codex-empty"), 0o700)
			for k, v := range c.env {
				t.Setenv(k, v)
			}
			code, out, errs := run(t, append([]string{"spawn", "kappa", "--engine", "codex"}, c.args...)...)
			if code != 1 || !strings.Contains(errs, c.stderr) {
				t.Errorf("exit %d, want 1 with %q\n%s%s", code, c.stderr, out, errs)
			}
			if calls := append(callsOf(t, "tab", "create"), callsOf(t, "agent", "start")...); len(calls) != 0 {
				t.Errorf("herdr was asked to start something: %q", calls)
			}
			if c.name != "a subagent switch codex lacks" {
				// Refused before the drone's directory exists; only Launch's refusal comes after
				// Prepare, as for every engine.
				if _, err := os.Stat(filepath.Join(d, "drones/kappa")); err == nil {
					t.Errorf("the drone's directory was created")
				}
			}
		})
	}
	t.Run("a newer codex, accepted by the owner", func(t *testing.T) {
		swarm(t)
		fakeCodex(t, true)
		t.Setenv("FAKE_CODEX_VERSION", "0.180.0")
		t.Setenv("HIVE_CODEX_VERSION_OK", "1")
		if code, out, errs := run(t, "spawn", "kappa", "--engine", "codex"); code != 0 {
			t.Errorf("exit %d\n%s%s", code, out, errs)
		}
	})
}

// The hooks of a codex drone: SessionStart records the thread, Stop mails the end of a turn
// (not the Stop a Stop hook continued), PreToolUse refuses the deny list.
func TestCodexHooks(t *testing.T) {
	d := swarm(t)
	fakeCodex(t, true)
	dd := filepath.Join(d, "drones/kappa")
	os.MkdirAll(dd, 0o755)
	os.WriteFile(filepath.Join(dd, "meta.json"), []byte(`{"name":"kappa","session_id":"","engine":"codex"}`), 0o644)
	t.Setenv("HIVE_DRONE", "kappa")
	tr := "/home/u/.codex/sessions/2026/12/19/rollout-2026-12-19T01-26-34-" + codexSID + ".jsonl"

	// Payloads as codex 0.179 sent them.
	start := `{"session_id":"` + codexSID + `","transcript_path":"` + tr + `","cwd":"/home/u/repo","hook_event_name":"SessionStart","model":"gpt-6.3-astra","permission_mode":"bypassPermissions","source":"startup"}`
	if code, out, _ := runIn(t, start, "hook", "drone-event", "session-start", "--engine", "codex"); code != 0 || out != "" {
		t.Fatalf("session-start: exit %d, stdout %q", code, out)
	}
	m, _ := drone.LoadMeta(filepath.Join(dd, "meta.json"))
	if m.Get("session_id") != codexSID || m.Get("transcript_path") != tr {
		t.Errorf("meta after SessionStart: %s", m.JQ())
	}
	stop := func(active string) string {
		return `{"session_id":"` + codexSID + `","turn_id":"01a28bb1-7db7-7c71-bb3b-d94c72df1dee","transcript_path":"` + tr +
			`","cwd":"/home/u/repo","hook_event_name":"Stop","model":"gpt-6.3-astra","permission_mode":"bypassPermissions","stop_hook_active":` +
			active + `,"last_assistant_message":"` + strings.Repeat("x", 200<<10) + `"}`
	}
	if code, out, _ := runIn(t, stop("false"), "hook", "drone-event", "turn", "--engine", "codex"); code != 0 || out != "" {
		t.Fatalf("turn: exit %d, stdout %q", code, out)
	}
	if l := eventLetters(t, d); len(l) != 1 || l[0]["subject"] != "finished a turn (report: no report)" || l[0]["kind"] != "done" {
		t.Errorf("letters %v", l)
	}
	// A Stop after a held one (stop_hook_active) ends the turn the guard held: it is reported.
	runIn(t, stop("true"), "hook", "drone-event", "turn", "--engine", "codex")
	if l := eventLetters(t, d); len(l) != 2 {
		t.Fatalf("a continued Stop: letters %v", l)
	}

	pre := func(cmd string) string {
		return `{"session_id":"` + codexSID + `","hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"` + cmd + `"},"tool_use_id":"exec-1"}`
	}
	code, out, errs := runIn(t, pre("cd /x && git push origin HEAD:main"), "hook", "drone-deny", "--engine", "codex")
	if code != 2 || out != "" || !strings.Contains(errs, "'git push*' is denied to drones") {
		t.Errorf("git push: exit %d, stdout %q, stderr %q", code, out, errs)
	}
	// The extra deny list of hive.conf applies, and the environment's wins over it.
	os.WriteFile(filepath.Join(d, "hive.conf"), []byte("HIVE_CODEX_DENY=npm publish*\n"), 0o644)
	if code, _, _ := runIn(t, pre("npm publish --tag x"), "hook", "drone-deny", "--engine", "codex"); code != 2 {
		t.Errorf("HIVE_CODEX_DENY in hive.conf: exit %d", code)
	}
	t.Setenv("HIVE_CODEX_DENY", "cargo publish*")
	if code, _, _ := runIn(t, pre("cargo publish"), "hook", "drone-deny", "--engine", "codex"); code != 2 {
		t.Errorf("HIVE_CODEX_DENY: exit %d", code)
	}
	if code, out, errs := runIn(t, pre("git status"), "hook", "drone-deny", "--engine", "codex"); code != 0 || out != "" || errs != "" {
		t.Errorf("git status: exit %d %q %q", code, out, errs)
	}
}

func TestCodexReviveKillAndGuard(t *testing.T) {
	d := swarm(t)
	fakeCodex(t, true)
	home := os.Getenv("HOME")
	cwd := t.TempDir()
	if code, out, errs := run(t, "spawn", "kappa", "--engine", "codex", "--cwd", cwd); code != 0 {
		t.Fatalf("spawn: exit %d\n%s%s", code, out, errs)
	}
	metaPath := filepath.Join(d, "drones/kappa/meta.json")

	// Before its first prompt the drone has no thread: revive starts it afresh.
	code, out, errs := run(t, "revive", "kappa")
	if code != 0 || !strings.Contains(out, "kappa never got its first prompt") {
		t.Fatalf("fresh revive: exit %d\n%s%s", code, out, errs)
	}
	if got := afterDash(callsOf(t, "agent", "start", "kappa")[1]); slices.Contains(got, "resume") {
		t.Errorf("fresh revive resumed: %q", got)
	}

	// With a thread recorded and its rollout in the account: resumed.
	drone.SetMeta(metaPath, "session_id", codexSID)
	codexRollout(t, filepath.Join(home, ".codex"))
	if code, out, errs := run(t, "revive", "kappa"); code != 0 {
		t.Fatalf("revive: exit %d\n%s%s", code, out, errs)
	}
	starts := callsOf(t, "agent", "start", "kappa")
	if got, want := afterDash(starts[len(starts)-1]), append(slices.Clone(yolo), "-p", "hive-kappa", "resume", codexSID); !slices.Equal(got, want) {
		t.Errorf("revive argv %q, want %q", got, want)
	}

	// Refused before anything is closed: another account, a thread the account does not have.
	closes := func() int { return len(callsOf(t, "tab", "close")) + len(callsOf(t, "workspace", "close")) }
	before := closes()
	codexAccount(t, "work")
	code, _, errs = run(t, "revive", "kappa", "--account", "work")
	if code != 1 || !strings.Contains(errs, "codex drones stay on the account they ran on (default) — no account move on revive; nothing closed") {
		t.Errorf("account move: exit %d %s", code, errs)
	}
	os.RemoveAll(filepath.Join(home, ".codex/sessions"))
	code, _, errs = run(t, "revive", "kappa")
	if code != 1 || !strings.Contains(errs, "does not see session "+codexSID) {
		t.Errorf("missing rollout: exit %d %s", code, errs)
	}
	if closes() != before {
		t.Errorf("a refused revive closed the drone")
	}

	// The human-typing guard reads codex's composer (screens captured from codex 0.179 in herdr).
	screens := t.TempDir()
	t.Setenv("FAKE_SCREENS", screens)
	pane := mustMeta(t, metaPath).Get("pane_id")
	fixture := func(n string) []byte {
		b, err := os.ReadFile(filepath.Join("../../tests/go-fixtures/codex", n))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	os.WriteFile(filepath.Join(screens, pane), fixture("composer-typed.ans"), 0o644)
	code, _, errs = run(t, "say", "kappa", "hello")
	if code != 1 || !strings.Contains(errs, `drone kappa has unsent text in its prompt: "half typed by a human"`) {
		t.Errorf("say over typed text: exit %d %s", code, errs)
	}
	os.WriteFile(filepath.Join(screens, pane), fixture("composer-empty.ans"), 0o644)
	if code, out, errs := run(t, "say", "kappa", "hello"); code != 0 {
		t.Errorf("say over the placeholder: exit %d\n%s%s", code, out, errs)
	}

	// kill takes the profile out of the account.
	if code, out, errs := run(t, "kill", "kappa"); code != 0 {
		t.Fatalf("kill: exit %d\n%s%s", code, out, errs)
	}
	if _, err := os.Stat(filepath.Join(home, ".codex/hive-kappa.config.toml")); !os.IsNotExist(err) {
		t.Errorf("profile left after kill: %v", err)
	}
}

func mustMeta(t *testing.T, p string) *drone.Meta {
	t.Helper()
	m, err := drone.LoadMeta(p)
	if err != nil {
		t.Fatal(err)
	}
	return m
}
