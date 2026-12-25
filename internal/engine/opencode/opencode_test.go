package opencode

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/engine"
)

func TestValidModel(t *testing.T) {
	for m, want := range map[string]bool{
		"groq/openai/gpt-oss-20b": true, "openrouter/anthropic/claude-x#high": true, "my-prov.v2/m": true,
		"gpt-4": false, "/gpt-4": false, "a/": false, "a/b c": false, "": false,
	} {
		if ValidModel(m) != want {
			t.Errorf("%q: %v", m, !want)
		}
	}
}

// What an opencode drone's config takes from the settings: the owner's rules in their order, without a file that is
// not there, and the tools it runs without, by opencode's names.
func TestLaunchConfig(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"a.md", "b.md", "CLAUDE.md"} {
		os.WriteFile(filepath.Join(dir, f), []byte(f), 0o644)
	}
	conf := map[string]string{"HIVE_OPENCODE_RULES": dir + "/b.md, " + dir + "/gone.md," + dir + "/a.md", "HIVE_OPENCODE_DENY": "npm publish*"}
	l, err := Engine{}.Launch(engine.LaunchSpec{Drone: "d1", HiveDir: dir, DroneDir: "/d1", Cwd: dir, Home: "/nosuch", Model: "p/m",
		DisallowedTools: []string{"Agent", "Task", "WebFetch", "PushNotification"},
		Conf:            func(k string) (string, bool) { v, ok := conf[k]; return v, ok }})
	if err != nil {
		t.Fatal(err)
	}
	got := strings.ReplaceAll(l.Env["OPENCODE_CONFIG_CONTENT"], dir, "DIR")
	for _, want := range []string{`"instructions":["/d1/protocol.md","DIR/b.md","DIR/a.md","DIR/CLAUDE.md"]`,
		`"npm publish*":"deny"`, `},"question":"deny","task":"deny","webfetch":"deny"}`} {
		if !strings.Contains(got, want) {
			t.Errorf("no %s in\n%s", want, got)
		}
	}
}

// opencodeGlob is opencode 2.5.1's permission glob (the GP function of its bundle): backslashes
// read as '/', '*' is any text, '?' one character, a trailing " *" also matches nothing, and the
// glob must match the whole text.
func opencodeGlob(text, glob string) bool {
	text = strings.ReplaceAll(text, "\\", "/")
	g := regexp.QuoteMeta(strings.ReplaceAll(glob, "\\", "/"))
	g = strings.ReplaceAll(strings.ReplaceAll(g, `\*`, ".*"), `\?`, ".")
	if strings.HasSuffix(g, " .*") {
		g = strings.TrimSuffix(g, " .*") + "( .*)?"
	}
	return regexp.MustCompile("(?s)^" + g + "$").MatchString(text)
}

// opencode checks a shell command by the text of each simple command in it, as written: what its
// scanner yields for `cd x && sudo git -C /r push` is "cd x" and "sudo git -C /r push" (checked
// against the 2.5.1 scanner). Each row is one such text.
func TestDenyGlobs(t *testing.T) {
	globs := DenyGlobs(DefaultDeny)
	cases := []struct {
		text string
		deny bool
	}{
		{"git push origin HEAD:main", true},
		{"git reset --hard HEAD~1", true},
		{"gh pr create --fill", true},
		{"gh api repos/o/r/pulls -X POST", true},
		{"git clean -fdx", true},
		{"git checkout -- file.go", true},
		// Global options before the subcommand.
		{"git -C /repo push origin HEAD:main", true},
		{"git -c credential.helper= push", true},
		{"git --no-pager push", true},
		{"git -P push", true},
		{"git --git-dir=/r/.git --work-tree /r push", true},
		{"git -C . reset --hard HEAD~1", true},
		{"git -C /r clean -fdx", true},
		{"git -C /r checkout -- f.go", true},
		{"gh -R o/r pr create", true},
		{"gh --repo=o/r api repos/o/r/pulls", true},
		// A path, a wrapper or an assignment before the program, and a shell started with -c.
		{"/usr/bin/git push", true},
		{"\\git push", true},
		{"env FOO=1 git push", true},
		{"FOO=1 git push", true},
		{"command git push", true},
		{"sudo git push", true},
		{"sudo -u jmc /usr/bin/git -C /r push", true},
		{"nohup gh pr merge 1", true},
		{"bash -lc 'git push'", true},
		{"sh -c \"git -C /r push\"", true},
		{"bash -lc 'cd /r && git push'", true},
		// Allowed.
		{"git status", false},
		{"git -C /repo status", false},
		{"git -C /repo log --oneline", false},
		{"gh -R o/r issue list", false},
		{"env FOO=1 make", false},
		{"mygit push", false},
		{"/usr/bin/legit push", false},
	}
	for _, c := range cases {
		hit := ""
		for _, g := range globs {
			if opencodeGlob(c.text, g) {
				hit = g
				break
			}
		}
		if (hit != "") != c.deny {
			t.Errorf("%q: denied by %q, want denied=%v", c.text, hit, c.deny)
		}
	}
	// An extra pattern gets the prefixes too; only git and gh get the option form.
	if g := DenyGlobs([]string{"npm publish*"}); !slices.Equal(g, []string{"npm publish*", "* npm publish*", "*/npm publish*", "*'npm publish*", `*"npm publish*`}) {
		t.Errorf("extra pattern: %q", g)
	}
}
