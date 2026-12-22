package hive

import (
	"bytes"
	"cmp"
	"encoding/json/v2"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jmcjm/Hivemind/internal/accounts"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/engine/codex"
	"github.com/jmcjm/Hivemind/internal/hooks"
)

// codexEngine is codex, on today's hive's engine for it: instructions, deny hook, turn events,
// context guard and accounts are the same. Its own here is the launcher (codexRun): codex's TUI
// runs on an app-server of the drone's own, through which letters reach the thread without a key
// typed into the prompt.
type codexEngine struct{}

// codexSettings are the hive settings a codex drone is started with, recorded like opencodeSettings;
// its deny hook gets them from the launcher. The context limit is no such setting: the hook reads it
// at each turn's end, as for a Claude Code drone.
var codexSettings = []string{"HIVE_CODEX_DENY", "HIVE_CODEX_RULES", "HIVE_CODEX_EFFORT", "HIVE_DRONE_DISALLOWED_TOOLS"}

func (codexEngine) title() string { return "codex" }

func (codexEngine) check(e *Env, name string, o *TaskOptions, running bool) error {
	if len(o.Extra) > 0 {
		return Die("task: the arguments after -- are Claude Code's; a codex drone takes none — nothing changed")
	}
	if o.RemoteControl != "" {
		fmt.Fprintf(e.Out, "task: --remote-control is ignored for %s: only Claude Code has it\n", name)
		o.RemoteControl = ""
	}
	if running {
		return nil
	}
	if o.Model == "" {
		o.Model = e.Cfg.String("HIVE_CODEX_MODEL", "")
	}
	spec := e.codexSpec(&Session{Name: name, Model: o.Model, Cwd: cwdOr(o.Cwd), Settings: codexEngine{}.settings(e)}, "")
	if err := e.codexReady(spec); err != nil {
		return Die("task: %v — nothing started", err)
	}
	for _, w := range (codex.Engine{}).Warnings(spec) {
		fmt.Fprintf(e.Err, "task: warning — %s\n", w)
	}
	return nil
}

// codexReady is what is checked before every start of codex, a revive's too, while an old terminal
// still stands: the settings and the version.
func (e *Env) codexReady(spec engine.LaunchSpec) error {
	if _, err := codexArgv(spec, "", ""); err != nil { // the model and the tools taken away
		return err
	}
	ctx, cancel := e.ctx()
	defer cancel()
	return codex.Engine{}.Check(ctx)
}

// account is today's hive's choice for a codex drone: --account, else HIVE_CODEX_ACCOUNT, else
// the codex account of accounts.conf with room, else codex's own ~/.codex.
func (codexEngine) account(e *Env, name string, o TaskOptions) (string, string, error) {
	account := cmp.Or(o.Account, e.SharedCfg.String("HIVE_CODEX_ACCOUNT", ""))
	acc := e.accountsEngine()
	if account == "" && acc.Exists() {
		if conf, err := accounts.LoadConf(acc.Conf, acc.Example); err == nil && conf.HasEngine(accounts.EngineCodex) {
			n, why, err := acc.PickFor(accounts.EngineCodex, "", "")
			if err != nil {
				if _, print := accounts.ExitCode(err); print {
					fmt.Fprintf(e.Err, "hc-hive: %s\n", err)
				}
				return "", "", Die("task: no codex account for %s — nothing started", name)
			}
			fmt.Fprintf(e.Out, "task: account %s — %s\n", n, why)
			account, o.Force = n, true
		}
	}
	return e.codexAccount("task", account, o.Force)
}

// codexAccount checks the codex account named: its room, unless forced, and its login.
func (e *Env) codexAccount(cmd, account string, force bool) (label, dir string, err error) {
	label = accounts.Label(normalAccount(account))
	acc := e.accountsEngine()
	if !force && acc.Exists() {
		// Only an account listed for codex has measurements to check.
		if conf, err := accounts.LoadConf(acc.Conf, acc.Example); err == nil {
			if a, ok := conf.Find(label); ok && a.Engine == accounts.EngineCodex {
				if err := acc.RefreshFor(false, accounts.EngineCodex); err != nil {
					fmt.Fprintln(e.Err, "hc-hive: accounts: checking on the measurements already stored")
				}
				if ok, why, err := acc.RoomFor(accounts.EngineCodex, label); err == nil && !ok {
					return "", "", Die("%s: codex account %s has no room (%s) — nothing changed. Pass --force to use it anyway", cmd, label, why)
				}
			}
		}
	}
	if dir, err = e.codexHome(label); err != nil {
		return "", "", Die("%s: %v — nothing changed", cmd, err)
	}
	ctx, cancel := e.ctx()
	defer cancel()
	if err := (codex.Engine{}).CheckAccount(ctx, normalAccount(label), dir); err != nil {
		return "", "", Die("%s: %v — nothing changed", cmd, err)
	}
	return label, dir, nil
}

// codexHome is the CODEX_HOME of a codex account. The engine finds accounts.conf through HIVE_DIR,
// and the accounts are the shared directory's.
func (e *Env) codexHome(label string) (string, error) {
	was, had := os.LookupEnv("HIVE_DIR")
	os.Setenv("HIVE_DIR", e.Shared.Dir)
	defer func() {
		if had {
			os.Setenv("HIVE_DIR", was)
		} else {
			os.Unsetenv("HIVE_DIR")
		}
	}()
	return codex.Engine{}.AccountDir(e.Machine.Home, normalAccount(label))
}

func (codexEngine) settings(e *Env) map[string]string { return e.settingsNow(codexSettings) }

func (codexEngine) start(e *Env, s *Session, o TaskOptions, _ string) (launch, error) {
	s.Engine, s.Model = EngineCodex, o.Model
	return e.codexLaunch(s), nil
}

// revive keeps the drone's account unless another is named, which must hold its thread.
func (codexEngine) revive(e *Env, s *Session, o ReviveOptions) (launch, error) {
	if o.Account != "" {
		label, dir, err := e.codexAccount("revive", o.Account, o.Force)
		if err != nil {
			return launch{}, err
		}
		if _, ok := codex.Rollout(dir, s.SessionID); !ok && s.SessionID != "" {
			return launch{}, Die("revive: codex account %s does not see session %s of %s (sessions/ not shared with account %s?) — nothing changed", label, s.SessionID, s.Name, s.Account)
		}
		s.Account = label
	}
	if err := e.codexReady(e.codexSpec(s, "")); err != nil {
		return launch{}, Die("revive: %v — nothing changed", err)
	}
	return e.codexLaunch(s), nil
}

func (e *Env) codexLaunch(s *Session) launch {
	where := "codex, account " + s.Account
	if s.Model != "" {
		where += ", " + s.Model
	}
	return e.launcher(s, where)
}

// codexSpec is what today's engine builds a drone's settings from.
func (e *Env) codexSpec(s *Session, accountDir string) engine.LaunchSpec {
	conf := e.setting(s)
	tools, _ := conf("HIVE_DRONE_DISALLOWED_TOOLS")
	return engine.LaunchSpec{
		Drone: s.Name, Front: e.Front.Label(), HiveDir: e.Machine.Dir, DroneDir: e.Front.DroneDir(s.Name),
		Cwd: s.Cwd, SessionID: s.SessionID, Resume: s.SessionID != "", Model: s.Model, Home: e.Machine.Home, HiveBin: e.Exe,
		Account: normalAccount(s.Account), AccountDir: accountDir, SystemPrompt: e.dronePrompt(s.Name),
		DisallowedTools: strings.FieldsFunc(tools, func(r rune) bool { return r == ',' || r == ' ' }),
		Conf:            conf,
	}
}

// codexArgv is the TUI's command line on the app-server at socket: today's engine's, with the
// profile's settings given as overrides, and the prompt of a new thread last.
func codexArgv(spec engine.LaunchSpec, socket, prompt string) ([]string, error) {
	l, err := codex.Engine{}.Launch(spec)
	if err != nil {
		return nil, err
	}
	argv := []string{"--remote", "unix://" + socket}
	for _, c := range codex.TUIOverrides(spec) {
		argv = append(argv, "-c", c)
	}
	// The server has the profile's settings, YOLO mode and the hooks' trust: what is left of
	// today's command line is the model and the thread.
	if i := slices.Index(l.Argv, "-p"); i >= 0 {
		argv = append(argv, l.Argv[i+2:]...)
	}
	if prompt != "" {
		argv = append(argv, prompt)
	}
	return argv, nil
}

// codexRun is the program of a codex drone's terminal. It reports itself to the core as the way
// back (OSC 7577; codex does not), runs an app-server of the drone's own and the TUI on it, and
// stays between the two (codex.ThreadSettings) and as the drone's ear: a second client of that server hands letters over and hears of failed
// turns, which no codex hook reports. The three live and die together, so what the core and the
// coordinator's watch see is one program: a TUI without its server would wait for it for ever.
func (e *Env) codexRun(s *Session) error {
	// Pdeathsig fires when the thread that started the child ends: this one lasts.
	runtime.LockOSThread()
	bin, err := exec.LookPath("codex")
	if err != nil {
		return Die("%s: codex is not on PATH", launcherCmd)
	}
	home, err := e.codexHome(s.Account)
	if err != nil {
		return Die("%s: %v", launcherCmd, err)
	}
	prompt := ""
	if _, ok := codex.Rollout(home, s.SessionID); !ok {
		// No thread on record: the brief never arrived, so it goes (again).
		s.SessionID, prompt = "", s.Prompt
	}
	dir := e.Front.DroneDir(s.Name)
	socket := filepath.Join(dir, "codex.sock")
	spec := e.codexSpec(s, home)
	line := &codexLine{e: e, name: s.Name, socket: socket, settings: codex.ThreadSettingsOf(spec)}
	tuiSocket := line.tuiSocket()
	argv, err := codexArgv(spec, tuiSocket, prompt)
	if err != nil {
		return Die("%s: %v", launcherCmd, err)
	}
	used := codexSettings
	if s.SessionID != "" {
		// A thread keeps the rules it began with, so others are not on record as used.
		used = slices.DeleteFunc(slices.Clone(used), func(k string) bool { return k == "HIVE_CODEX_RULES" })
	}
	e.recordUsed(s, used)
	env := processEnv()
	e.reportLauncher(s, env)
	// The core's environment may name another account, and settings that are not this drone's.
	delete(env, "CODEX_HOME")
	for _, k := range codexSettings {
		delete(env, k)
	}
	// Set even when it is empty: the deny hook would read hive.conf as it is by then.
	env["HIVE_CODEX_DENY"] = s.Settings["HIVE_CODEX_DENY"]
	if normalAccount(s.Account) != "" || home != filepath.Join(e.Machine.Home, ".codex") {
		env["CODEX_HOME"] = home
	}

	// From here on: a server leaves a socket and a lock file behind when it is only killed.
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGHUP)
	line.stop = stop
	run := func(overrides []string) (*exec.Cmd, <-chan struct{}, error) {
		return line.serve(bin, s.Cwd, filepath.Join(dir, "codex-server.log"), environ(env), overrides)
	}
	overrides := codex.ServerOverrides(spec)
	server, serverEnd, err := run(overrides)
	if err != nil {
		return err
	}
	// Only a server can say what it takes for a hook's hash: ask one, then start the drone's.
	trust, err := line.c.HookTrust(s.Cwd)
	line.end(server)
	<-serverEnd
	if err != nil {
		return Die("%s: %v", launcherCmd, err)
	}
	if trust != "" {
		overrides = append(overrides, trust)
	}
	if server, serverEnd, err = run(overrides); err != nil {
		return err
	}

	// Whoever may connect to it may type into the thread.
	umask := syscall.Umask(0o177)
	ln, err := net.Listen("unix", tuiSocket)
	syscall.Umask(umask)
	if err != nil {
		line.end(server)
		return Die("%s: %v", launcherCmd, err)
	}
	go line.settings.Relay(ln, socket)

	tui := exec.Command(bin, argv...)
	tui.Dir, tui.Env, tui.Stdin, tui.Stdout, tui.Stderr = s.Cwd, environ(env), os.Stdin, os.Stdout, os.Stderr
	tui.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGKILL}
	if err := tui.Start(); err != nil {
		line.end(server)
		return Die("%s: cannot run codex: %v", launcherCmd, err)
	}
	tuiEnd := waitFor(tui)
	signal.Ignore(syscall.SIGINT)
	go line.follow()
	go line.listen()

	select {
	case <-tuiEnd:
		line.end(server)
		if ws := tui.ProcessState.Sys().(syscall.WaitStatus); ws.Signaled() {
			dieBy(ws.Signal())
		}
		os.Exit(tui.ProcessState.ExitCode())
	case <-serverEnd:
		tui.Process.Kill()
		<-tuiEnd
		line.dropSocket()
		dieBy(syscall.SIGKILL)
	case sig := <-stop:
		// The core sends SIGKILL a second after this signal: the server's commands go first, since
		// nobody else would end them.
		line.end(server)
		tui.Process.Signal(sig)
		select {
		case <-tuiEnd:
		case <-time.After(400 * time.Millisecond):
			tui.Process.Kill()
		}
		dieBy(sig.(syscall.Signal))
	}
	return nil
}

// end kills the line's app-server, every process below it, and the files of its socket. SIGKILL,
// because codex told to stop waits for the running turn; it then removes nothing itself.
func (l *codexLine) end(server *exec.Cmd) {
	killTree(server.Process)
	l.dropSocket()
}

// dropSocket removes the socket, a link codex makes to /tmp/codex-daemon-<uid>/<hash of its path>,
// with the file it names and that file's lock, and the TUI's.
func (l *codexLine) dropSocket() {
	if to, err := os.Readlink(l.socket); err == nil && strings.HasPrefix(filepath.Base(filepath.Dir(to)), "codex-daemon-") {
		os.Remove(to)
		os.Remove(to + ".lock")
	}
	os.Remove(l.socket)
	os.Remove(l.tuiSocket())
}

// tuiSocket is where the launcher takes the TUI's connection, to hand it on to the server.
func (l *codexLine) tuiSocket() string { return filepath.Join(filepath.Dir(l.socket), "tui.sock") }

// killTree kills root and every process below it: codex runs each command in a session of its own,
// and only the command's shell ends with the app-server. They are all stopped before the first is
// killed, so that none starts another meanwhile. An os.Process holds on to its process (a pidfd),
// so a pid that was taken over by another program is not signalled.
func killTree(root *os.Process) {
	root.Signal(syscall.SIGSTOP)
	tree := map[int]*os.Process{root.Pid: root}
	// A tree that grows faster than it is stopped must not take the second the core allows.
	for until, grew := time.Now().Add(300*time.Millisecond), true; grew && time.Now().Before(until); {
		grew = false
		for pid, ppid := range parents() {
			if tree[pid] != nil || tree[ppid] == nil {
				continue
			}
			p, err := os.FindProcess(pid)
			if err != nil {
				continue
			}
			// Looked at again now that p is held, and with a parent that is there still.
			if parentOf(pid) != ppid || tree[ppid].Signal(syscall.Signal(0)) != nil {
				p.Release()
				continue
			}
			p.Signal(syscall.SIGSTOP)
			tree[pid], grew = p, true
		}
	}
	for _, p := range tree {
		p.Kill()
	}
}

// parents maps every process to its parent.
func parents() map[int]int {
	out := map[int]int{}
	entries, _ := os.ReadDir("/proc")
	for _, d := range entries {
		if pid, err := strconv.Atoi(d.Name()); err == nil {
			out[pid] = parentOf(pid)
		}
	}
	return out
}

// parentOf is pid's parent, -1 when pid is gone.
func parentOf(pid int) int {
	b := mustRead(fmt.Sprintf("/proc/%d/stat", pid))
	// The name, in parentheses, may hold anything; the state and the parent follow it.
	f := bytes.Fields(b[bytes.LastIndexByte(b, ')')+1:])
	if len(f) < 2 {
		return -1
	}
	ppid, err := strconv.Atoi(string(f[1]))
	if err != nil {
		return -1
	}
	return ppid
}

// waitFor closes the channel it returns when cmd has ended.
func waitFor(cmd *exec.Cmd) <-chan struct{} {
	end := make(chan struct{})
	go func() {
		cmd.Wait()
		close(end)
	}()
	return end
}

// dieBy ends this process by sig, so that the core sees how the drone's codex ended.
func dieBy(sig syscall.Signal) {
	signal.Reset(sig)
	syscall.Kill(os.Getpid(), sig)
	time.Sleep(time.Second)
	os.Exit(128 + int(sig))
}

func lastLines(path string) string {
	b := bytes.TrimSpace(mustRead(path))
	return string(b[max(0, len(b)-600):])
}

// codexLine is the launcher's own connection to the drone's app-server.
type codexLine struct {
	e            *Env
	name, socket string
	settings     codex.ThreadSettings
	stop         <-chan os.Signal

	mu sync.Mutex
	c  *codex.AppServer
	// thread is the drone's thread, once the connection follows it.
	thread string
	// failed is the last failed turn that was reported.
	failed string
}

// serve runs an app-server on the line's socket and connects to it.
func (l *codexLine) serve(bin, cwd, logPath string, env, overrides []string) (*exec.Cmd, <-chan struct{}, error) {
	log, err := os.Create(logPath)
	if err != nil {
		return nil, nil, Die("%s: %v", launcherCmd, err)
	}
	defer log.Close()
	args := []string{"app-server", "--listen", "unix://" + l.socket}
	for _, o := range overrides {
		args = append(args, "-c", o)
	}
	l.dropSocket()
	cmd := exec.Command(bin, args...)
	cmd.Dir, cmd.Env, cmd.Stdout, cmd.Stderr = cwd, env, log, log
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Pdeathsig: syscall.SIGKILL}
	if err := cmd.Start(); err != nil {
		return nil, nil, Die("%s: cannot run codex app-server: %v", launcherCmd, err)
	}
	end := waitFor(cmd)
	for until := time.Now().Add(30 * time.Second); l.connect() != nil; time.Sleep(100 * time.Millisecond) {
		select {
		case sig := <-l.stop:
			l.end(cmd)
			dieBy(sig.(syscall.Signal))
		case <-end:
			return nil, nil, Die("%s: codex app-server ended at once: %s", launcherCmd, lastLines(logPath))
		default:
		}
		if time.Now().After(until) {
			l.end(cmd)
			return nil, nil, Die("%s: codex app-server does not answer: %s", launcherCmd, lastLines(logPath))
		}
	}
	return cmd, end, nil
}

func (l *codexLine) connect() error {
	c, err := codex.DialAppServer(l.socket, l.event)
	if err != nil {
		return err
	}
	l.mu.Lock()
	l.c, l.thread = c, ""
	l.mu.Unlock()
	return nil
}

func (l *codexLine) current() (*codex.AppServer, string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.c, l.thread
}

type codexTurn struct {
	ID     string `json:"id"`
	Status string `json:"status"`
	Error  *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// follow keeps the connection on the drone's thread: the one its SessionStart hook recorded, also
// after a person's /new. A thread that failed before it was followed is reported from its state.
func (l *codexLine) follow() {
	for ; ; time.Sleep(time.Second) {
		c, thread := l.current()
		if c.Err() != nil {
			l.connect()
			continue
		}
		s, err := l.e.drone(l.name)
		if err != nil || s == nil || s.SessionID == "" || s.SessionID == thread {
			continue
		}
		var r struct {
			Thread struct {
				Status struct {
					Type string `json:"type"`
				} `json:"status"`
			} `json:"thread"`
		}
		// The first client to resume a thread loads it, with its settings: this one or the TUI.
		params := map[string]any{"threadId": s.SessionID, "excludeTurns": true}
		l.settings.Add(params)
		if c.Call("thread/resume", params, &r) != nil {
			continue
		}
		l.mu.Lock()
		l.thread = s.SessionID
		l.mu.Unlock()
		if r.Thread.Status.Type != "systemError" {
			continue
		}
		var turns struct {
			Data []codexTurn `json:"data"`
		}
		if c.Call("thread/turns/list", map[string]any{"threadId": s.SessionID, "limit": 1}, &turns) == nil && len(turns.Data) > 0 {
			l.turnEnd(turns.Data[0])
		}
	}
}

func (l *codexLine) event(method string, params []byte) {
	if method != "turn/completed" {
		return
	}
	var p struct {
		ThreadID string    `json:"threadId"`
		Turn     codexTurn `json:"turn"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	if s, err := l.e.drone(l.name); err == nil && s != nil && s.SessionID == p.ThreadID {
		l.turnEnd(p.Turn)
	}
}

// turnEnd sends the letter of a failed turn, once; the Stop hook reports every other end.
func (l *codexLine) turnEnd(t codexTurn) {
	l.mu.Lock()
	again := l.failed == t.ID
	if t.Status == "failed" {
		l.failed = t.ID
	}
	l.mu.Unlock()
	if t.Status != "failed" || again {
		return
	}
	why := ""
	if t.Error != nil {
		why = t.Error.Message
	}
	l.e.turnLetter(l.name, true, why)
}

// listen is the drone's ear: each HIVE-MAIL line starts a turn of the thread, or joins the one
// that runs. The prompt, and a draft in it, stay as they are.
func (l *codexLine) listen() {
	box := l.e.Front.Mailbox(l.name)
	for forget := true; ; {
		var said strings.Builder
		if l.e.ear(os.Getpid(), box, forget, false, &said) != 2 {
			time.Sleep(5 * time.Second)
			continue
		}
		// A letter that was not handed over is told again: the ear counts it as told.
		forget = !l.tell(strings.TrimSpace(said.String()))
	}
}

func (l *codexLine) tell(text string) bool {
	for try := 0; try < 10; time.Sleep(time.Second) {
		c, thread := l.current()
		if thread == "" { // the brief's turn has not begun yet
			continue
		}
		try++
		if c.Call("turn/start", map[string]any{
			"threadId": thread,
			"input":    []any{map[string]any{"type": "text", "text": text, "text_elements": []any{}}},
		}, nil) == nil {
			return true
		}
	}
	return false
}

// codexDeny is a codex drone's PreToolUse hook: today's hive's deny list, exit 2 for a refusal.
func (e *Env) codexDeny(stdin io.Reader, stderr io.Writer) int {
	var said strings.Builder
	ctx, cancel := e.ctx()
	defer cancel()
	code := hooks.Run(ctx, &hooks.Env{Cfg: e.Cfg, Stdin: stdin, Stdout: io.Discard, Stderr: &said}, "drone-deny", []string{"--engine", "codex"})
	io.WriteString(stderr, strings.ReplaceAll(said.String(), "hive send coord", "hc-hive send coord"))
	return code
}
