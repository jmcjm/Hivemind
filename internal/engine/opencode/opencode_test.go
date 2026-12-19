package opencode

import (
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/drone"
)

// What revive and move accept to resume an opencode drone from; every refusal comes before
// anything is closed, so a shape let through here is a drone lost.
func TestValidateMeta(t *testing.T) {
	cases := []struct {
		meta string
		err  string // substring; "" = accepted
	}{
		{`{"engine":"opencode","session_id":"ses_0123456789abcdef0123456789abcdef","model":"groq/openai/gpt-oss-20b"}`, ""},
		{`{"engine":"opencode","session_id":"ses_d749cbda4ffek4cAv0F5Qh08bv","model":"anthropic/claude-x"}`, ""},
		{`{"engine":"opencode","session_id":"ses_1","model":"openrouter/anthropic/claude-x#high"}`, ""},
		{`{"engine":"opencode","session_id":"ses_1","model":"my-prov.v2/m"}`, ""},
		{`{"session_id":"ses_1","model":"a/b"}`, "runs engine 'claude', not opencode"},
		{`{"engine":"codex","session_id":"ses_1","model":"a/b"}`, "runs engine 'codex', not opencode"},
		{`{"engine":"opencode","session_id":"0b6f8a3e-uuid","model":"a/b"}`, "opencode takes only ids starting with 'ses'"},
		{`{"engine":"opencode","session_id":"","model":"a/b"}`, "opencode takes only ids starting with 'ses'"},
		{`{"engine":"opencode","session_id":"ses_1; rm -rf /","model":"a/b"}`, "opencode takes only ids starting with 'ses'"},
		{`{"engine":"opencode","session_id":"ses_1"}`, "has no model"},
		{`{"engine":"opencode","session_id":"ses_1","model":"gpt-4"}`, "opencode takes <provider>/<model>"},
		{`{"engine":"opencode","session_id":"ses_1","model":"/gpt-4"}`, "opencode takes <provider>/<model>"},
		{`{"engine":"opencode","session_id":"ses_1","model":"a/"}`, "opencode takes <provider>/<model>"},
		{`{"engine":"opencode","session_id":"ses_1","model":"a/b c"}`, "opencode takes <provider>/<model>"},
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
