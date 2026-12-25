package codex

import (
	"path"
	"regexp"
	"strings"
)

// DefaultDeny are the shell commands a codex drone is refused outright, a seatbelt under the
// brief's boundaries: pushing, editing pull requests and the destructive git commands (the same
// list as opencode's). Patterns are globs ('*' is any text); HIVE_CODEX_DENY adds more (comma
// list). The PreToolUse hook (hc-hive hook drone-deny) applies them; it fires in YOLO mode too.
var DefaultDeny = []string{"git push*", "gh pr *", "gh api*", "git reset --hard*", "git clean -f*", "git checkout --*"}

// Denied is the first pattern that matches command, "" when none does. A pattern matches where a
// command starts: at the beginning, or after a separator, a quote or a parenthesis, so
// `cd x && git push` and `bash -lc 'git push'` are caught as well as `git push` itself. Each
// simple command is also matched in a normal form (see simpleCommands), so global options
// (`git -C /r push`, `gh -R o/r pr create`), a path (`/usr/bin/git push`), quotes or escapes
// (`"git" push`) and wrappers (`env X=1 git push`, `sudo git push`) do not hide it.
func Denied(command string, patterns []string) string {
	var norm []string
	for _, w := range simpleCommands(command, 0) {
		if w = normalise(w); len(w) > 0 {
			norm = append(norm, strings.Join(w, " "))
		}
	}
	for _, p := range patterns {
		if p = strings.TrimSpace(p); p == "" {
			continue
		}
		if globRE(p, false).MatchString(command) {
			return p
		}
		re := globRE(p, true)
		for _, n := range norm {
			if re.MatchString(n) {
				return p
			}
		}
	}
	return ""
}

const boundary = "\\s;&|()'\"`"

// globRE is pattern p as a regexp: anchored at the start of the text, or at any command boundary.
func globRE(p string, anchored bool) *regexp.Regexp {
	var b strings.Builder
	if anchored {
		b.WriteString(`^`)
	} else {
		b.WriteString(`(?:^|[` + boundary + `])`)
	}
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

// simpleCommands splits a shell command line into simple commands, each a list of words with the
// quotes and escapes taken out, as a shell would hand them to the program. It is a scanner, not a
// shell: it splits at ; & | ( ) newlines and backquotes, and the text inside every quoted word is
// scanned again, so `bash -c 'git push'` and `"$(git push)"` yield `git push` too.
func simpleCommands(s string, depth int) [][]string {
	var (
		out    [][]string
		words  []string
		word   strings.Builder
		inWord bool
		nested []string
	)
	flushWord := func() {
		if inWord {
			words = append(words, word.String())
		}
		word.Reset()
		inWord = false
	}
	flushCmd := func() {
		flushWord()
		if len(words) > 0 {
			out = append(out, words)
		}
		words = nil
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '\\' && i+1 < len(s):
			i++
			if s[i] != '\n' {
				word.WriteByte(s[i])
				inWord = true
			}
		case c == '\'':
			j := strings.IndexByte(s[i+1:], '\'')
			if j < 0 {
				j = len(s) - i - 1
			}
			body := s[i+1 : i+1+j]
			word.WriteString(body)
			nested = append(nested, body)
			inWord = true
			i += j + 1
		case c == '"':
			var body strings.Builder
			j := i + 1
			for ; j < len(s) && s[j] != '"'; j++ {
				if s[j] == '\\' && j+1 < len(s) && strings.IndexByte("\"\\$`\n", s[j+1]) >= 0 {
					j++
					if s[j] == '\n' {
						continue
					}
				}
				body.WriteByte(s[j])
			}
			word.WriteString(body.String())
			nested = append(nested, body.String())
			inWord = true
			i = j
		case c == '$' && i+1 < len(s) && s[i+1] == '(':
			flushCmd()
		case strings.IndexByte(";&|()`\n", c) >= 0:
			flushCmd()
		case c == ' ' || c == '\t' || c == '\r':
			flushWord()
		default:
			word.WriteByte(c)
			inWord = true
		}
	}
	flushCmd()
	if depth < 4 {
		for _, n := range nested {
			out = append(out, simpleCommands(n, depth+1)...)
		}
	}
	return out
}

// Options that take the next word as their argument, per program; any other word that starts
// with '-' is an option without one.
var (
	gitArgOpts  = set("-C", "-c", "--git-dir", "--work-tree", "--namespace", "--config-env", "--super-prefix", "--exec-path", "--attr-source", "--list-cmds")
	ghArgOpts   = set("-R", "--repo")
	envArgOpts  = set("-u", "--unset", "-C", "--chdir", "-S", "--split-string")
	sudoArgOpts = set("-u", "--user", "-g", "--group", "-C", "--close-from", "-D", "--chdir", "-h", "--host", "-p", "--prompt", "-r", "--role", "-t", "--type", "-U", "--other-user", "-T", "--command-timeout", "-R", "--chroot")
	niceArgOpts = set("-n", "--adjustment")
	execArgOpts = set("-a")
	noArgOpts   = map[string]bool{}
	wrappers    = map[string]map[string]bool{
		"env": envArgOpts, "sudo": sudoArgOpts, "doas": set("-u", "-C"), "nice": niceArgOpts,
		"exec": execArgOpts, "command": noArgOpts, "builtin": noArgOpts, "nohup": noArgOpts, "time": noArgOpts,
	}
)

func set(xs ...string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

// normalise is a simple command as the deny list sees it: leading variable assignments and
// redirections dropped, wrappers (env, sudo, command, exec, nohup, nice, time, doas) and their
// options peeled off, the program's directory stripped (`/usr/bin/git` is `git`), and git's and
// gh's global options before the subcommand dropped (`git -C /r -c x=y push` is `git push`).
func normalise(w []string) []string {
	for len(w) > 0 {
		switch {
		case isAssignment(w[0]):
			w = w[1:]
			continue
		case isRedirect(w[0]):
			if strings.TrimLeft(w[0], "0123456789<>&|") == "" && len(w) > 1 {
				w = w[1:] // `> file`: the target is the next word
			}
			w = w[1:]
			continue
		}
		prog := path.Base(w[0])
		if opts, ok := wrappers[prog]; ok {
			w = skipOptions(w[1:], opts)
			continue
		}
		switch prog {
		case "git":
			return append([]string{prog}, skipOptions(w[1:], gitArgOpts)...)
		case "gh":
			return append([]string{prog}, skipOptions(w[1:], ghArgOpts)...)
		}
		return append([]string{prog}, w[1:]...)
	}
	return nil
}

// skipOptions drops the options at the front of w ('-x', '--long', '--long=v', and the argument
// of one in withArg), up to and including a '--'.
func skipOptions(w []string, withArg map[string]bool) []string {
	for len(w) > 0 && len(w[0]) > 1 && w[0][0] == '-' {
		o := w[0]
		w = w[1:]
		if o == "--" {
			break
		}
		if withArg[o] && len(w) > 0 {
			w = w[1:]
		}
	}
	return w
}

func isAssignment(w string) bool {
	i := strings.IndexByte(w, '=')
	if i <= 0 {
		return false
	}
	for j, c := range w[:i] {
		if !(c == '_' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || j > 0 && c >= '0' && c <= '9') {
			return false
		}
	}
	return true
}

func isRedirect(w string) bool {
	t := strings.TrimLeft(w, "0123456789")
	return t != "" && (t[0] == '<' || t[0] == '>')
}
