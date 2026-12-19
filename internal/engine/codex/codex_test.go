package codex

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
)

func TestTOMLEscaping(t *testing.T) {
	cases := []struct{ in, basic, multi string }{
		{`plain`, `"plain"`, "\"\"\"\nplain\"\"\""},
		{`a "q" \ b`, `"a \"q\" \\ b"`, "\"\"\"\na \\\"q\\\" \\\\ b\"\"\""},
		{"two\nlines\ttab", `"two\nlines\ttab"`, "\"\"\"\ntwo\nlines\ttab\"\"\""},
		{`"""`, `"\"\"\""`, "\"\"\"\n\\\"\\\"\\\"\"\"\""},
		{"\x01\x7f\r", `"\u0001\u007F\r"`, "\"\"\"\n\\u0001\\u007F\\r\"\"\""},
		{"\nleading", `"\nleading"`, "\"\"\"\n\nleading\"\"\""},
		{"zażółć ❯", `"zażółć ❯"`, "\"\"\"\nzażółć ❯\"\"\""},
	}
	for _, c := range cases {
		if got := tomlString(c.in); got != c.basic {
			t.Errorf("tomlString(%q) = %s, want %s", c.in, got, c.basic)
		}
		if got := tomlMultiline(c.in); got != c.multi {
			t.Errorf("tomlMultiline(%q) = %s, want %s", c.in, got, c.multi)
		}
	}
	for k, want := range map[string]string{"tui": "tui", "a-b_c9": "a-b_c9", "/home/u/r p": `"/home/u/r p"`, "": `""`} {
		if got := tomlKey(k); got != want {
			t.Errorf("tomlKey(%q) = %s, want %s", k, got, want)
		}
	}
}

// The profile a drone runs with. That codex reads it as intended (instructions, trust, hooks) is
// checked against the real codex by tests/live/codex-smoke.sh.
func TestProfile(t *testing.T) {
	home, cwd := t.TempDir(), t.TempDir()
	os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	os.WriteFile(filepath.Join(home, ".claude/CLAUDE.md"), []byte("owner \"rules\"\n"), 0o644)
	os.WriteFile(filepath.Join(cwd, "CLAUDE.local.md"), []byte("local rules\n"), 0o644)
	hive := t.TempDir()
	os.MkdirAll(filepath.Join(hive, "text"), 0o755)
	os.WriteFile(filepath.Join(hive, "text", "drone.system_prompt.codex.md"), []byte("codex note\n"), 0o644)
	s := engine.LaunchSpec{Drone: "d1", Front: "web", HiveDir: hive, Cwd: cwd, Home: home,
		SystemPrompt: "You are drone 'd1'.\nLine two.", HiveBin: "/opt/hive bin/hive",
		Conf: func(k string) (string, bool) {
			return map[string]string{"HIVE_CODEX_EFFORT": "high"}[k], k == "HIVE_CODEX_EFFORT"
		}}
	want := `# written by hive for drone d1 (front web); removed when the drone is killed
developer_instructions = """
You are drone 'd1'.
Line two.

codex note

Contents of ` + home + `/.claude/CLAUDE.md (instructions you follow, as Claude Code drones do):

owner \"rules\"

Contents of ` + cwd + `/CLAUDE.local.md (instructions you follow, as Claude Code drones do):

local rules"""
model_reasoning_effort = "high"
project_doc_fallback_filenames = ["CLAUDE.md"]
check_for_update_on_startup = false

[tui]
notifications = false

[projects."` + cwd + `"]
trust_level = "trusted"

[[hooks.SessionStart]]
[[hooks.SessionStart.hooks]]
type = "command"
command = "/opt/hive\\ bin/hive hook drone-event session-start --engine codex"
timeout = 20

[[hooks.Stop]]
[[hooks.Stop.hooks]]
type = "command"
command = "/opt/hive\\ bin/hive hook drone-event turn --engine codex"
timeout = 20

[[hooks.PermissionRequest]]
[[hooks.PermissionRequest.hooks]]
type = "command"
command = "/opt/hive\\ bin/hive hook drone-event decision --engine codex"
timeout = 20

[[hooks.PreToolUse]]
[[hooks.PreToolUse.hooks]]
type = "command"
command = "/opt/hive\\ bin/hive hook drone-deny --engine codex"
timeout = 20
`
	if got := Profile(s); got != want {
		gl, wl := strings.Split(got, "\n"), strings.Split(want, "\n")
		for i := range min(len(gl), len(wl)) {
			if gl[i] != wl[i] {
				t.Fatalf("profile line %d:\n got %q\nwant %q", i+1, gl[i], wl[i])
			}
		}
		t.Errorf("profile: %d lines, want %d", len(gl), len(wl))
	}
}

func TestDenied(t *testing.T) {
	cases := []struct{ cmd, want string }{
		{"git push origin HEAD:main", "git push*"},
		{"cd /x && git push", "git push*"},
		{"bash -lc 'git push -f'", "git push*"},
		{"make; git reset --hard HEAD~1", "git reset --hard*"},
		{"gh pr create --fill", "gh pr *"},
		{"gh api repos/x/y/pulls -X POST", "gh api*"},
		{"git clean -fdx", "git clean -f*"},
		{"git checkout -- file.go", "git checkout --*"},
		{"git status", ""},
		{"git pushx", "git push*"}, // a glob, as opencode's: the prefix is enough
		{"echo legit push", ""},
		{"mygit push", ""},
		{"gh prs", ""},
		{"git checkout main", ""},
		// Global options before the subcommand, a path, a quote or a wrapper before the program.
		{"git -C /repo push origin HEAD:main", "git push*"},
		{"git -c credential.helper= push", "git push*"},
		{"git -c 'user.name=a b' push", "git push*"},
		{"git --no-pager push", "git push*"},
		{"git -P push", "git push*"},
		{"git --git-dir=/r/.git --work-tree /r push", "git push*"},
		{"git --git-dir /r/.git push", "git push*"},
		{"git --namespace=x --bare --literal-pathspecs push", "git push*"},
		{"git --exec-path=/x --no-optional-locks push", "git push*"},
		{"/usr/bin/git push", "git push*"},
		{"git -C . reset --hard HEAD~1", "git reset --hard*"},
		{"cd /x && git -C /y clean -fdx", "git clean -f*"},
		{"gh -R o/r pr create", "gh pr *"},
		{"gh --repo o/r pr merge 1", "gh pr *"},
		{"gh --repo=o/r api repos/o/r/pulls -X POST", "gh api*"},
		{"env GIT_DIR=/r git push", "git push*"},
		{"env -i -u HOME git push", "git push*"},
		{"GIT_TRACE=1 git push", "git push*"},
		{"command git push", "git push*"},
		{"sudo -u jmc git push", "git push*"},
		{"sudo env X=1 /usr/bin/git -C /r push", "git push*"},
		{"nohup git push &", "git push*"},
		{"\"git\" push", "git push*"},
		{"\\git push", "git push*"},
		{"bash -c \"git -C /r push\"", "git push*"},
		{"echo $(git -C /r push)", "git push*"},
		{"git -C /repo status", ""},
		{"git -C /repo log --grep push", ""},
		{"git -c core.pager=less show", ""},
		{"gh -R o/r issue list", ""},
		{"env FOO=1 make", ""},
		{"sudo -u jmc ls", ""},
	}
	for _, c := range cases {
		if got := Denied(c.cmd, DefaultDeny); got != c.want {
			t.Errorf("Denied(%q) = %q, want %q", c.cmd, got, c.want)
		}
	}
	if got := Denied("npm publish", append(DefaultDeny, "npm publish")); got != "npm publish" {
		t.Errorf("an exact extra pattern: %q", got)
	}
	if got := Denied("npm publishing", []string{"npm publish"}); got != "" {
		t.Errorf("an exact pattern matched a longer word: %q", got)
	}
}

// Screens of codex 0.179 under herdr 0.9.5 (tests/go-fixtures/codex, read with --format ansi).
func TestScreens(t *testing.T) {
	read := func(n string) string {
		b, err := os.ReadFile(filepath.Join("../../../tests/go-fixtures/codex", n))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if got := (Engine{}).PromptPending(read("composer-empty.ans")); got != "" {
		t.Errorf("the dim placeholder read as typed text: %q", got)
	}
	if got := (Engine{}).PromptPending(read("composer-typed.ans")); got != "half typed by a human" {
		t.Errorf("typed text: %q", got)
	}
	trust := "  Trust this folder? Codex can read, edit, and run files here\n› 1. Trust and continue\n  2. Back to Agent Command Center\n"
	login := "  Welcome to Codex, OpenAI's command-line coding agent\n> 1. Sign in with ChatGPT\n"
	for screen, want := range map[string]engine.DialogKind{trust: engine.Trust, login: engine.Permission, "› Ask Codex to do anything": engine.None,
		"• The fixture holds the line '> 1. Sign in with ChatGPT'.\n› Ask Codex to do anything": engine.None} {
		if got := (Engine{}).Dialog(screen); got.Kind != want {
			t.Errorf("Dialog(%q) = %s, want %s", screen, got.Kind, want)
		}
	}
}

func TestValidateMeta(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	sid := "01a28bb1-7d92-78c3-adac-ca62fdb1e101"
	day := filepath.Join(home, ".codex-work/sessions/2026/12/19")
	os.MkdirAll(day, 0o755)
	os.WriteFile(filepath.Join(day, "rollout-2026-12-19T01-26-34-"+sid+".jsonl"), []byte("{}\n"), 0o644)
	os.MkdirAll(filepath.Join(home, ".codex"), 0o755)
	cases := []struct{ meta, err string }{
		{`{"engine":"codex","session_id":"` + sid + `","account":"work"}`, ""},
		{`{"engine":"codex","session_id":"","model":"gpt-6.3-astra"}`, ""},
		{`{"engine":"codex","session_id":"` + sid + `"}`, "account 'default'"},
		{`{"engine":"codex","session_id":"` + sid + `","account":"gone"}`, "no directory"},
		{`{"engine":"codex","session_id":"ses_1"}`, "codex thread ids are UUIDs"},
		{`{"engine":"codex","session_id":"","model":"opus"}`, "a Claude model"},
		{`{"session_id":"` + sid + `"}`, "runs engine 'claude', not codex"},
	}
	for _, c := range cases {
		m, err := drone.ParseMeta([]byte(c.meta))
		if err != nil {
			t.Fatal(err)
		}
		err = Engine{}.ValidateMeta(m)
		switch {
		case c.err == "" && err != nil:
			t.Errorf("%s: refused: %s", c.meta, err)
		case c.err != "" && (err == nil || !strings.Contains(err.Error(), c.err)):
			t.Errorf("%s: got %v, want %q", c.meta, err, c.err)
		}
	}
}

// A profile file of the drone's name that hive did not write for it is neither replaced by a spawn
// nor removed by a kill.
func TestProfileOfSomeoneElseIsLeftAlone(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	acc := filepath.Join(home, ".codex")
	os.MkdirAll(acc, 0o700)
	mine := []byte("# the owner's own review profile\nmodel = \"x\"\n")
	p := ProfilePath(acc, "review")
	os.WriteFile(p, mine, 0o600)
	s := engine.LaunchSpec{Drone: "review", Front: "default", HiveDir: t.TempDir(), Cwd: t.TempDir(),
		Home: home, AccountDir: acc, HiveBin: "/bin/hive", Conf: func(string) (string, bool) { return "", false }}
	if err := (Engine{}).Prepare(context.Background(), s); err == nil {
		t.Error("Prepare replaced a profile hive did not write")
	}
	m := drone.NewMeta()
	m.Set("name", "review", "account", "")
	if err := (Engine{}).Cleanup(context.Background(), m); err != nil {
		t.Errorf("Cleanup: %v", err)
	}
	if got, _ := os.ReadFile(p); !bytes.Equal(got, mine) {
		t.Fatalf("the owner's profile was replaced or removed: %q", got)
	}

	os.Remove(p) // hive's own profile is written and removed as before
	if err := (Engine{}).Prepare(context.Background(), s); err != nil {
		t.Fatal(err)
	}
	if err := (Engine{}).Cleanup(context.Background(), m); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(p); !os.IsNotExist(err) {
		t.Errorf("hive's own profile stayed after Cleanup")
	}
}
