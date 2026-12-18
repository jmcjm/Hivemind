// Package usage measures the limits of a Claude Code account: it starts a throwaway `claude` in a
// tmux session, types /usage, captures the panel and kills the session.
//
// Every tmux target is exact ("=name" for a session, "=name:" for its pane): tmux matches a bare
// target by prefix, so "-t hive-usage-1-ab" would hit the session of account "abc".
package usage

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Target is the account a measurement runs on.
type Target struct {
	Label     string // the account as the human reads it, part of the session name
	ConfigDir string // its CLAUDE_CONFIG_DIR; "" for the default account
}

// Result is what one measurement produced.
type Result struct {
	Panel string   // the captured panel, newline-terminated; empty on failure
	Code  int      // 0 measured; 1 failed; 3 the account cannot run Claude Code
	Errs  []string // what a measurement says on stderr, in order
}

// Sessions are the throwaway tmux sessions this process has open. Each is killed when its
// measurement ends; KillAll kills what is left, for a process that is being terminated.
type Sessions struct {
	mu    sync.Mutex
	names map[string]bool
}

func (s *Sessions) add(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.names == nil {
		s.names = map[string]bool{}
	}
	s.names[name] = true
}

func (s *Sessions) done(name string) {
	kill(name)
	s.mu.Lock()
	delete(s.names, name)
	s.mu.Unlock()
}

// KillAll kills every session still open.
func (s *Sessions) KillAll() {
	s.mu.Lock()
	names := make([]string, 0, len(s.names))
	for n := range s.names {
		names = append(names, n)
	}
	s.names = nil
	s.mu.Unlock()
	var wg sync.WaitGroup
	for _, n := range names {
		wg.Go(func() { kill(n) })
	}
	wg.Wait()
}

// OnSignal makes TERM, INT and HUP kill the open sessions, run cleanup (may be nil) and end the
// process with 128+signal, as the bash hive's EXIT traps did. Sessions orphaned by SIGKILL are
// collected by Sweep at the next measurement. The returned function stops the handling.
func (s *Sessions) OnSignal(cleanup func()) (stop func()) {
	ch := make(chan os.Signal, 1)
	signal.Notify(ch, syscall.SIGTERM, syscall.SIGINT, syscall.SIGHUP)
	quit := make(chan struct{})
	go func() {
		select {
		case sig := <-ch:
			s.KillAll()
			if cleanup != nil {
				cleanup()
			}
			os.Exit(128 + int(sig.(syscall.Signal)))
		case <-quit:
		}
	}()
	return func() {
		signal.Stop(ch)
		close(quit)
	}
}

func kill(name string) {
	_ = exec.Command("tmux", "kill-session", "-t", "="+name).Run()
}

// SessionName is the tmux session of a measurement: the pid of the measuring process says whose it
// is, the account tells apart the measurements one process runs in parallel.
func SessionName(pid int, label string) string {
	return "hive-usage-" + strconv.Itoa(pid) + "-" + label
}

// Options tune Capture. The zero value is what hive uses.
type Options struct {
	Poll   time.Duration // between two looks at the screen; default 1 s
	Settle time.Duration // after the prompt shows, before /usage is typed; default 2 s
}

// Capture measures one account in cwd, an absolute directory that exists, with at most timeout
// polls for Claude Code to start and as many for the panel to load. The checks of the account
// and the directory are the caller's; Capture only drives tmux.
func Capture(sessions *Sessions, t Target, timeout int, cwd string, o Options) Result {
	if o.Poll == 0 {
		o.Poll = time.Second
	}
	if o.Settle == 0 {
		o.Settle = 2 * time.Second
	}
	var res Result
	failf := func(code int, format string, a ...any) Result {
		res.Code = code
		res.Errs = append(res.Errs, fmt.Sprintf(format, a...))
		return res
	}
	ses := SessionName(os.Getpid(), t.Label)
	kill(ses)
	sessions.add(ses)
	defer sessions.done(ses)
	// The measured account is set explicitly both ways: the caller's CLAUDE_CONFIG_DIR (a
	// coordinator on a second account exports it) must not decide which account's limits get
	// printed.
	accEnv := "-u CLAUDE_CONFIG_DIR"
	if t.ConfigDir != "" {
		accEnv = "CLAUDE_CONFIG_DIR=" + shellQuote(t.ConfigDir)
	}
	// 120 rows: the limit sections sit under the plugin list, and a longer list must not push them
	// off the captured screen.
	if errs, err := run("new-session", "-d", "-s", ses, "-x", "200", "-y", "120", "-c", cwd,
		"env -u CLAUDECODE -u HIVE_DRONE -u HERDR_HIVE_ROLE -u HERDR_PANE_ID "+accEnv+" claude"); err != nil {
		res.Errs = append(res.Errs, errs...)
		res.Code = 1
		return res
	}
	target := "=" + ses + ":"
	i := 0
	for ; i < timeout; i++ {
		out := capture(target)
		switch {
		case strings.Contains(out, "Yes, I trust this folder"):
			return failf(1, "hive: usage: %s is not a trusted folder for account '%s' — leave --cwd out to measure in hive's own directory", cwd, t.Label)
		case strings.Contains(out, "Select login method"):
			// A credentials file with a dead token: Claude Code opens on the login selector, whose
			// cursor is the same ❯ as the prompt. Typing /usage into it would start a login.
			env := ""
			if t.ConfigDir != "" {
				env = "CLAUDE_CONFIG_DIR=" + t.ConfigDir + " "
			}
			return failf(3, "hive: account '%s' is logged out (Claude Code opens on the login screen) — run: %sclaude   (then /login)", t.Label, env)
		}
		if strings.Contains(out, "❯") {
			break
		}
		time.Sleep(o.Poll)
	}
	if i >= timeout {
		return failf(1, "hive: usage: claude did not start in %ds", timeout)
	}
	time.Sleep(o.Settle)
	errs, _ := run("send-keys", "-t", target, "/usage")
	res.Errs = append(res.Errs, errs...)
	time.Sleep(o.Poll)
	errs, _ = run("send-keys", "-t", target, "Enter")
	res.Errs = append(res.Errs, errs...)
	// The panel is complete once the weekly section carries its percentage. A panel without a
	// weekly section never gets there, so three polls of a panel that shows any percentage settle
	// it too.
	seen, out := 0, ""
	for i = 0; i < timeout; i++ {
		out = capture(target)
		if week := strings.Index(out, "Current week"); week >= 0 && strings.Contains(out[week:], "% used") {
			break
		}
		if strings.Contains(out, "% used") {
			if seen++; seen >= 3 {
				break
			}
		}
		time.Sleep(o.Poll)
	}
	if i >= timeout {
		return failf(1, "hive: usage: no /usage panel in %ds", timeout)
	}
	res.Panel = out + "\n"
	return res
}

// capture is the visible screen of a pane, without its trailing newlines (as $(...) gives it).
func capture(target string) string {
	out, _ := exec.Command("tmux", "capture-pane", "-t", target, "-p").Output()
	return strings.TrimRight(string(out), "\n")
}

// run runs tmux; what it says on stderr is returned as lines.
func run(args ...string) ([]string, error) {
	var errb bytes.Buffer
	cmd := exec.Command("tmux", args...)
	cmd.Stderr = &errb
	err := cmd.Run()
	var lines []string
	for _, l := range strings.Split(errb.String(), "\n") {
		if l != "" {
			lines = append(lines, l)
		}
	}
	return lines, err
}

var sweepRE = regexp.MustCompile(`^hive-usage-([0-9]+)(-[a-z0-9_-]+)?$`)

// Sweep kills the measurement sessions of hive processes that no longer exist. A hive killed by
// SIGKILL runs no clean-up, and its throwaway Claude Code sessions would sit in tmux for good. The
// pid in the session name says whose it is; the session of a live process is a measurement in
// progress. A name without an account is what `hive usage` named its session before accounts
// existed.
func Sweep() {
	out, err := exec.Command("tmux", "list-sessions", "-F", "#{session_name}").Output()
	if err != nil {
		return
	}
	for _, ses := range strings.Split(string(out), "\n") {
		m := sweepRE.FindStringSubmatch(ses)
		if m == nil {
			continue
		}
		if pid, err := strconv.Atoi(m[1]); err == nil && syscall.Kill(pid, 0) == nil {
			continue
		}
		kill(ses)
	}
}

var barRE = regexp.MustCompile(`[█▌▏▎▍▋▊▉ ]{3,}`)
var keepRE = regexp.MustCompile(`Current session|Current week|% used|Resets|promo`)

// Compact is the panel as `hive usage` prints it: the section labels, their percentages and reset
// times, bars squeezed out, adjacent repeats dropped.
func Compact(panel string) string {
	var b strings.Builder
	prev, first := "", true
	for _, l := range strings.Split(strings.TrimSuffix(panel, "\n"), "\n") {
		l = barRE.ReplaceAllString(l, " ")
		if !keepRE.MatchString(l) {
			continue
		}
		l = strings.TrimLeft(l, " ")
		if !first && l == prev {
			continue
		}
		b.WriteString(l + "\n")
		prev, first = l, false
	}
	return b.String()
}

// shellQuote quotes s for the sh -c that tmux runs the session command in.
func shellQuote(s string) string {
	safe := s != ""
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("@%+=:,./-_", r)) {
			safe = false
			break
		}
	}
	if safe {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
