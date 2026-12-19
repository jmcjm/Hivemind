package codex

import (
	"regexp"
	"strings"
)

// DefaultDeny are the shell commands a codex drone is refused outright, a seatbelt under the
// brief's boundaries: pushing, editing pull requests and the destructive git commands (the same
// list as opencode's). Patterns are globs ('*' is any text); HIVE_CODEX_DENY adds more (comma
// list). The PreToolUse hook (hive hook drone-deny) applies them; it fires in YOLO mode too.
var DefaultDeny = []string{"git push*", "gh pr *", "gh api*", "git reset --hard*", "git clean -f*", "git checkout --*"}

// Denied is the first pattern that matches command, "" when none does. A pattern matches where a
// command starts: at the beginning, or after a separator, a quote or a parenthesis, so
// `cd x && git push` and `bash -lc 'git push'` are caught as well as `git push` itself.
func Denied(command string, patterns []string) string {
	for _, p := range patterns {
		if p = strings.TrimSpace(p); p != "" && denyRE(p).MatchString(command) {
			return p
		}
	}
	return ""
}

const boundary = "\\s;&|()'\"`"

func denyRE(p string) *regexp.Regexp {
	var b strings.Builder
	b.WriteString(`(?:^|[` + boundary + `])`)
	for i, part := range strings.Split(p, "*") {
		if i > 0 {
			b.WriteString(`.*`)
		}
		b.WriteString(regexp.QuoteMeta(part))
	}
	if !strings.HasSuffix(p, "*") {
		b.WriteString(`(?:$|[` + boundary + `])`)
	}
	return regexp.MustCompile(`(?s)` + b.String())
}
