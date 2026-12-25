package codex

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/jmcjm/Hivemind/internal/engine"
)

func TestTOMLEscaping(t *testing.T) {
	cases := []struct{ in, basic string }{
		{`plain`, `"plain"`},
		{`a "q" \ b`, `"a \"q\" \\ b"`},
		{"two\nlines\ttab", `"two\nlines\ttab"`},
		{`"""`, `"\"\"\""`},
		{"\x01\x7f\r", `"\u0001\u007F\r"`},
		{"\nleading", `"\nleading"`},
		{"zażółć ❯", `"zażółć ❯"`},
	}
	for _, c := range cases {
		if got := tomlString(c.in); got != c.basic {
			t.Errorf("tomlString(%q) = %s, want %s", c.in, got, c.basic)
		}
	}
}

// A drone's instructions: the protocol, the site's text for codex drones, the owner's rules, then the project's.
// That codex gets them is checked in tests/hc-hive.
func TestInstructions(t *testing.T) {
	home, cwd, hive := t.TempDir(), t.TempDir(), t.TempDir()
	for p, text := range map[string]string{
		filepath.Join(home, ".claude/CLAUDE.md"):                 "owner \"rules\"\n",
		filepath.Join(cwd, "CLAUDE.local.md"):                    "local rules\n",
		filepath.Join(hive, "text/drone.system_prompt.codex.md"): "codex note\n",
	} {
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte(text), 0o644)
	}
	s := engine.LaunchSpec{Drone: "d1", HiveDir: hive, Cwd: cwd, Home: home, SystemPrompt: "You are drone 'd1'.\nLine two."}
	want := `You are drone 'd1'.
Line two.

codex note

Contents of ` + home + `/.claude/CLAUDE.md (instructions you follow, as Claude Code drones do):

owner "rules"

Contents of ` + cwd + `/CLAUDE.local.md (instructions you follow, as Claude Code drones do):

local rules`
	if got := Instructions(s); got != want {
		t.Errorf("got\n%s\nwant\n%s", got, want)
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
