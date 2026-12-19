package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/engine/opencode"
)

// WP-O3 through the hive commands: the typing guard, herdr's TUI plugin, status, sweep and
// unblock for opencode drones, against the stand-in herdr and real opencode screens
// (internal/engine/opencode/testdata/screens, read off herdr 0.9.5 with --format ansi).

const ocScreens = "../engine/opencode/testdata/screens"

// opencodeBeta makes drone beta (pane w1:p5) an opencode drone and has the stand-in herdr show
// screen file in its pane; it returns the screens directory.
func opencodeBeta(t *testing.T, d, screen string) string {
	t.Helper()
	os.WriteFile(filepath.Join(d, "drones/beta/meta.json"),
		[]byte(`{"name":"beta","pane_id":"w1:p5","engine":"opencode","model":"a/b","session_id":"ses_0123456789abcdef0123456789abcdef"}`), 0o644)
	dir := t.TempDir()
	t.Setenv("FAKE_SCREENS", dir)
	showScreen(t, dir, screen)
	return dir
}

func showScreen(t *testing.T, dir, screen string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(ocScreens, screen))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(dir, "w1:p5"), b, 0o644)
}

// plainScreen is a screen without its colours, as `herdr pane read` without --format ansi gives it.
func plainScreen(t *testing.T, dir, screen string) {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(ocScreens, screen))
	if err != nil {
		t.Fatal(err)
	}
	var out strings.Builder
	for _, l := range engine.ScreenLines(string(b)) {
		out.WriteString(engine.Text(l) + "\n")
	}
	os.WriteFile(filepath.Join(dir, "w1:p5"), []byte(out.String()), 0o644)
}

// say, the mail wake-up and _pending read opencode's input box, not Claude Code's ❯ line: a
// human's half-typed words stop them, the placeholder and an empty box do not.
func TestOpencodeTypingGuard(t *testing.T) {
	d := swarm(t)
	screens := opencodeBeta(t, d, "herdr-sess-typed.ans")

	code, out, errs := run(t, "say", "beta", "hello")
	if code != 1 || !strings.Contains(errs, `drone beta has unsent text in its prompt: "half typed in a session"`) {
		t.Errorf("say over typed text: exit %d\n%s%s", code, out, errs)
	}
	if _, out, _ := run(t, "_pending", "w1:p5"); out != "half typed in a session\n" {
		t.Errorf("_pending: %q", out)
	}
	if code, out, errs := run(t, "send", "beta", "news", "--body", "x"); code != 0 {
		t.Fatalf("send: exit %d\n%s%s", code, out, errs)
	}
	if calls := callsOf(t, "agent", "prompt"); len(calls) != 0 {
		t.Fatalf("typed into a human's text: %q", calls)
	}

	showScreen(t, screens, "herdr-home-empty.ans")
	if code, out, errs := run(t, "send", "beta", "news", "--body", "x"); code != 0 {
		t.Fatalf("send: exit %d\n%s%s", code, out, errs)
	}
	if calls := callsOf(t, "agent", "prompt"); len(calls) != 1 {
		t.Errorf("the mail wake-up did not reach a drone on its placeholder: %q", calls)
	}
	showScreen(t, screens, "herdr-sess-empty.ans")
	if code, out, errs := run(t, "say", "beta", "hello"); code != 0 {
		t.Errorf("say refused an empty input: exit %d\n%s%s", code, out, errs)
	}

	// clear empties the box line by line; a single ctrl+u leaves every line but the last.
	showScreen(t, screens, "herdr-sess-multiline.ans")
	b, _ := os.ReadFile(filepath.Join(ocScreens, "herdr-sess-empty.ans"))
	os.WriteFile(filepath.Join(screens, "w1:p5.next"), b, 0o644)
	code, out, errs = run(t, "clear", "beta")
	if code != 0 || !strings.Contains(out, `clear: beta — removing from the prompt: "line one line two"`) || !strings.Contains(out, "clear: beta — clean") {
		t.Errorf("clear: exit %d\n%s%s", code, out, errs)
	}
	var keys []string
	for _, c := range callsOf(t, "pane", "send-keys", "w1:p5") {
		keys = append(keys, c[3])
	}
	if strings.Join(keys, " ") != "ctrl+e ctrl+u backspace" {
		t.Errorf("clear keys: %q", keys)
	}
}

// A drone's opencode loads herdr's TUI plugin from hive's own copy, staged once per herdr
// version; the user's opencode config is not touched. A user who installed the integration
// keeps theirs and gets no second copy; when herdr cannot stage it the drone starts with a
// warning.
func TestOpencodeHerdrTUIPlugin(t *testing.T) {
	d := swarm(t)
	fakeOpencode(t, true)
	t.Setenv("XDG_CONFIG_HOME", "")
	home := os.Getenv("HOME")
	cwd := t.TempDir()
	spawn := func(name string) (string, map[string]string) {
		t.Helper()
		code, out, errs := run(t, "spawn", name, "--engine", "opencode", "--model", "a/b", "--cwd", cwd)
		if code != 0 {
			t.Fatalf("spawn %s: exit %d\n%s%s", name, code, out, errs)
		}
		creates := callsOf(t, "tab", "create")
		return errs, envOf(creates[len(creates)-1])
	}

	plugin := opencode.TUIPlugin(d)
	errs, env := spawn("g1")
	if got, want := env["OPENCODE_CLI_CONFIG_CONTENT"], `{"plugins":["`+plugin+`"]}`; got != want || strings.Contains(errs, "integration") {
		t.Errorf("OPENCODE_CLI_CONFIG_CONTENT %q, want %q\n%s", got, want, errs)
	}
	if _, err := os.Stat(filepath.Join(plugin, "tui.js")); err != nil {
		t.Error(err)
	}
	if _, err := os.Stat(filepath.Join(home, ".config/opencode")); err == nil {
		t.Error("the user's opencode config directory was written")
	}
	spawn("g2")
	t.Setenv("FAKE_HERDR_VERSION", "0.9.6")
	spawn("g3")
	if n := len(callsOf(t, "integration", "install", "opencode")); n != 2 {
		t.Errorf("staged %d times, want once for each herdr version (2)", n)
	}

	// The user's own integration.
	os.MkdirAll(filepath.Join(home, ".config/opencode/herdr-opencode"), 0o755)
	os.WriteFile(filepath.Join(home, ".config/opencode/herdr-opencode/tui.js"), nil, 0o644)
	if errs, env := spawn("g4"); env["OPENCODE_CLI_CONFIG_CONTENT"] != "" || strings.Contains(errs, "integration") {
		t.Errorf("a second copy beside the user's integration: %v\n%s", env, errs)
	}

	// herdr cannot stage it.
	os.RemoveAll(filepath.Join(home, ".config"))
	os.RemoveAll(filepath.Join(d, opencode.HerdrDir))
	t.Setenv("FAKE_INTEGRATION_FAIL", "1")
	errs, env = spawn("g5")
	if env["OPENCODE_CLI_CONFIG_CONTENT"] != "" || !strings.Contains(errs, "spawn: herdr's opencode integration is unavailable") {
		t.Errorf("without the plugin: %v\n%s", env, errs)
	}
}

// status names the engine where an opencode drone has no account; sweep does not scan /proc for
// Claude Code's shells of an opencode drone, and tells a question from a dialog Enter answers;
// unblock leaves the question to the coordinator.
func TestOpencodeStatusSweepUnblock(t *testing.T) {
	d := swarm(t)
	screens := opencodeBeta(t, d, "herdr-sess-empty.ans")
	os.WriteFile(filepath.Join(d, "drones/beta/brief.md"), []byte("# Brief: beta\n"), 0o644)

	_, out, _ := run(t, "status", "beta")
	if !strings.Contains(out, "beta             w1:p5    opencode   idle") {
		t.Errorf("status:\n%s", out)
	}

	t.Setenv("HIVE_SWEEP_NOSCAN", "1")
	run(t, "sweep")
	letter := coordMail(t, d)
	if !strings.Contains(letter, "SWEEP: drone beta sits idle without a report") || !strings.Contains(letter, "Background shells: n/a (opencode drone)") {
		t.Errorf("idle alert:\n%s", letter)
	}
	if _, err := os.Stat(filepath.Join(d, "drones/beta/.sweep-bgunknown")); err == nil {
		t.Error("an opencode drone counted as a failed /proc scan")
	}

	plainScreen(t, screens, "herdr-sess-question.ans")
	t.Setenv("FAKE_AGENT_STATUS", "blocked")
	run(t, "sweep")
	if letter := coordMail(t, d); !strings.Contains(letter, "SWEEP: drone beta waits on a question") || strings.Contains(letter, "send-keys beta enter") {
		t.Errorf("question alert:\n%s", letter)
	}
	code, out, errs := run(t, "unblock", "beta")
	if code != 1 || !strings.Contains(errs, "unblock: beta waits on a QUESTION from its agent") {
		t.Errorf("unblock: exit %d\n%s%s", code, out, errs)
	}
	if calls := callsOf(t, "agent", "send-keys"); len(calls) != 0 {
		t.Errorf("unblock answered the question: %q", calls)
	}
}

// coordMail is every letter in the coordinator's mailbox, concatenated.
func coordMail(t *testing.T, d string) string {
	t.Helper()
	files, _ := filepath.Glob(filepath.Join(d, "mail/coord/*.json"))
	var b strings.Builder
	for _, f := range files {
		data, _ := os.ReadFile(f)
		b.Write(data)
	}
	return b.String()
}
