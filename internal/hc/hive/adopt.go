package hive

import (
	"cmp"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/jmcjm/Hivemind/internal/accounts"
	"github.com/jmcjm/Hivemind/internal/brief"
	"github.com/jmcjm/Hivemind/internal/hc/core"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// Adopt makes a drone called name of the Claude Code a person started in terminal. What makes a drone, its
// hooks, its environment, its permissions and its place under the coordinator, a program gets only when it
// starts. So the session is ended and goes on at once in its conversation, in a new terminal, as a drone. Of
// a session typed into a shell only Claude Code is ended: the shell stays.
//
// Every refusal comes before the end of the session. The drone is on record before it, so a start that fails
// leaves a drone that revive brings back. So does an end that takes too long: it may still come.
func (e *Env) Adopt(name, terminal string, force bool) error {
	refuse := func(format string, a ...any) error {
		return Die("adopt: %s — nothing changed", fmt.Sprintf(format, a...))
	}
	if e.inOutpost() {
		return refuse("the coordinators are on another machine: do it there")
	}
	ctx, cancel := e.ctx()
	defer cancel()
	t, err := e.Core.Get(ctx, terminal)
	switch {
	case err != nil:
		return refuse("no terminal %s: %v", terminal, err)
	case !t.Live():
		return refuse("%s has ended", t.Address)
	case !t.Local():
		return refuse("%s is on another machine. Only a session on this one can become a drone", t.Address)
	case t.Labels[LabelRole] != "":
		return refuse("%s is a %s of front %s already", t.Address, t.Labels[LabelRole], t.Labels[LabelFront])
	case !claudeIn(t):
		return refuse("%s runs no Claude Code, and only that can be adopted", t.Address)
	case e.inside(ctx, t.Address):
		return refuse("this command runs in %s, whose session it ends. Run it in another terminal", t.Address)
	}
	if err := e.nameFree(name, t.Address); err != nil {
		return refuse("%v", err)
	}
	pid := agentPID(t)
	typed := t.PID != nil && pid != *t.PID // into a shell, which stays
	if typed && t.Name == name {
		return refuse("the shell in %s, which stays, is called %s. Take another name", t.Address, name)
	}
	if t.Status == nil || t.Status.State == "" {
		return refuse("the session in %s has not reported a state yet (just started?)", t.Address)
	}
	why, err := e.busy(t, pid)
	if err != nil {
		return refuse("%v", err)
	}
	if why != "" && !force {
		return refuse("the session would be ended and resumed, and %s. Wait for it, or lose that with --force", why)
	}

	s, accDir, err := e.sessionOf(pid)
	if err != nil {
		return refuse("%v", err)
	}
	o, dropped := personOptions(procWords(pid, "cmdline"))
	if len(dropped) > 0 && !force {
		return refuse("the session was started with %s, which a drone cannot keep. Go on without it: --force", strings.Join(dropped, " "))
	}
	if s.Account != accounts.Label("") {
		if _, err := accounts.AccountDir(e.Machine.Home, s.Account); err != nil {
			return refuse("%v", err)
		}
	}
	if err := e.bypassAccepted(s.Account, accDir, s.Cwd); err != nil {
		return refuse("%v", err)
	}
	coord, _, err := e.liveCoord()
	if err != nil {
		return refuse("%v", err)
	}
	settings, err := e.writeSettings(RoleDrone)
	if err != nil {
		return refuse("cannot write the drones' settings: %v", err)
	}

	dir := e.Front.DroneDir(name)
	if err := os.MkdirAll(e.Front.Drones, 0o777); err != nil {
		return refuse("%v", err)
	}
	if err := os.Mkdir(dir, 0o777); err != nil {
		return refuse("%v", err)
	}
	fail := func(err error) error {
		os.RemoveAll(dir)
		return refuse("%v", err)
	}
	promptFile := e.dronePromptPath(name)
	if err := writePrompt(promptFile, e.dronePrompt(name)); err != nil {
		return fail(err)
	}
	s.Name, s.Role, s.CoreID, s.Started = name, RoleDrone, coord.CoreID, e.Now().Format(time.RFC3339)
	o.name = name
	command := e.withoutTools(claudeArgv(settings, s.SessionID, promptFile, o))
	s.Argv = onAccount(command, accDir)
	self := e.agentNamed(name)
	if err := self.write(s); err != nil {
		return fail(err)
	}
	accounts.EnsureTrusted(e.Machine.Home, accDir, s.Cwd)

	// Told before it starts, so that its ear finds the letter.
	tell := func() {
		custom, _ := brief.Slot(e.Machine.Dir, brief.SlotReportProtocol)
		if _, err := mail.Put(e.Front.Mailbox(name), mail.Letter{From: "coord", To: name, Kind: "msg",
			Subject: "you are drone " + name + " now",
			Body: "The conversation you had goes on; what is new is the swarm around it.\n\n" + e.dronePrompt(name) +
				"\n\nYou run without permission prompts now. Keep to what you were allowed so far: whatever nobody agreed to, ask 'coord' first. " +
				"Do not start anything new on this letter. Finish what is open, or wait: tasks come from 'coord', as letters that point to a brief.\n" +
				brief.ReportProtocol(dir, custom)}); err != nil {
			fmt.Fprintf(e.Err, "adopt: warning — %s was not told that it is a drone: %v\n", name, err)
		}
	}
	if typed {
		err = endProcess(pid)
	} else {
		err = e.killed(ctx, t.Address)
	}
	if errors.Is(err, errMayEnd) {
		tell()
		return Die("adopt: the session in %s was told to end and %v. It is on record as drone %s: once it has ended, hc-hive --front %s revive %s brings it back in its conversation", t.Address, err, name, e.Front.Label(), name)
	}
	if err != nil {
		return fail(fmt.Errorf("cannot end the session in %s: %v", t.Address, err))
	}
	tell()
	l := launch{argv: onAccount(ResumeArgv(command, s.SessionID, "", true), accDir), env: claudeEnv(accDir), labels: map[string]string{LabelSession: s.SessionID}}
	if err := e.startDrone(s, coord, l); err != nil {
		return Die("adopt: the session in %s is ended, and drone %s did not start: %v. Its conversation is kept: hc-hive --front %s revive %s", t.Address, name, err, e.Front.Label(), name)
	}
	if err := self.write(s); err != nil {
		return Die("adopt: cannot record drone %s: %v", name, err)
	}
	fmt.Fprintf(e.Out, "adopt: the session of %s goes on as drone %s in %s under the coordinator %s (session %s, account %s)\n",
		t.Address, name, s.Terminal, coord.Terminal, s.SessionID, s.Account)
	if len(dropped) > 0 {
		fmt.Fprintf(e.Out, "adopt: without %s\n", strings.Join(dropped, " "))
	}
	e.emit(hiveplugin.EventDroneSpawned, name, map[string]any{"resumed": true, "engine": s.engineName(), "cwd": s.Cwd, "account": s.Account})
	return nil
}

// sessionOf is the conversation the Claude Code process pid is in, with its directory and account, and the
// account's config dir ("" for the default one). Claude Code keeps it in sessions/<pid>.json; its command
// line would not tell, after a /clear for one.
func (e *Env) sessionOf(pid int) (*Session, string, error) {
	dir := ""
	for _, kv := range procWords(pid, "environ") {
		if v, ok := strings.CutPrefix(kv, "CLAUDE_CONFIG_DIR="); ok {
			dir = filepath.Clean(v)
		}
	}
	def := filepath.Join(e.Machine.Home, ".claude")
	label := accounts.Label("")
	if dir == def {
		dir = ""
	}
	if dir != "" {
		n, ok := strings.CutPrefix(dir, def+"-")
		if !ok {
			return nil, "", fmt.Errorf("the session's CLAUDE_CONFIG_DIR, %s, is no account of hc-hive's (~/.claude-<name>)", dir)
		}
		label = n
	}
	var rec struct {
		SessionID string `json:"sessionId"`
		Cwd       string `json:"cwd"`
		ProcStart string `json:"procStart"`
	}
	path := filepath.Join(cmp.Or(dir, def), "sessions", strconv.Itoa(pid)+".json")
	b, err := os.ReadFile(path)
	if err == nil {
		err = json.Unmarshal(b, &rec, json.RejectUnknownMembers(false))
	}
	if err != nil {
		return nil, "", fmt.Errorf("cannot tell which conversation the session is in: %v", err)
	}
	if rec.SessionID == "" || rec.Cwd == "" || rec.ProcStart != "" && rec.ProcStart != procStart(pid) {
		return nil, "", fmt.Errorf("cannot tell which conversation the session is in: %s is not of process %d", path, pid)
	}
	if !e.accountsEngine().SeesSession(dir, rec.SessionID) {
		return nil, "", errors.New("the session has no conversation yet. Start a new drone instead: hc-hive task")
	}
	return &Session{SessionID: rec.SessionID, Cwd: rec.Cwd, Account: label}, dir, nil
}

// procStart is when process pid started, in the kernel's clock ticks: it tells it from a later one with its
// number. "" when there is none.
func procStart(pid int) string {
	b, _ := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	s := string(b)
	f := strings.Fields(s[strings.LastIndexByte(s, ')')+1:])
	if len(f) < 20 {
		return ""
	}
	return f[19]
}

// errMayEnd is an end that was asked for and not seen: it may still come.
var errMayEnd = errors.New("has not ended yet")

// killed ends terminal t.
func (e *Env) killed(ctx context.Context, t string) error {
	_, err := e.Core.Kill(ctx, t)
	var answer *core.RPCError
	if err == nil || errors.Is(err, core.ErrNoCore) || errors.As(err, &answer) {
		return err
	}
	return fmt.Errorf("%w (%v)", errMayEnd, err)
}

// endProcess ends a Claude Code and waits until it is gone.
func endProcess(pid int) error {
	start := procStart(pid)
	if err := syscall.Kill(pid, syscall.SIGTERM); err != nil {
		return err
	}
	for range 100 {
		if s := procStart(pid); s == "" || s != start {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errMayEnd
}

// How many words follow a flag of Claude Code's that a drone keeps.
const (
	noValue = iota
	oneValue
	manyValues // up to the next flag
)

var keptFlags = map[string]int{
	"--add-dir": manyValues, "--mcp-config": manyValues, "--allowedTools": manyValues, "--allowed-tools": manyValues,
	"--disallowedTools": manyValues, "--disallowed-tools": manyValues, "--betas": manyValues,
	"--agent": oneValue, "--agents": oneValue, "--fallback-model": oneValue, "--plugin-dir": oneValue, "--plugin-url": oneValue,
	"--setting-sources": oneValue, "--strict-mcp-config": noValue, "--verbose": noValue, "--chrome": noValue, "--no-chrome": noValue,
	"--ide": noValue, "--disable-slash-commands": noValue,
}

// Flags that a drone has its own way of, or that were of use at that start alone, with their values. So was
// --model: a resumed conversation goes on with the model that answered last, which /model may have changed.
var ownFlags = map[string]int{
	"--dangerously-skip-permissions": noValue, "--allow-dangerously-skip-permissions": noValue, "--permission-mode": oneValue,
	"--session-id": oneValue, "--resume": oneValue, "-r": oneValue, "--continue": noValue, "-c": noValue, "--fork-session": noValue,
	"--from-pr": oneValue, "--model": oneValue, "--name": oneValue, "-n": oneValue,
}

// personOptions reads the options of a Claude Code a person started: those a drone keeps, and in dropped the
// flags it cannot. The first prompt is in the conversation already.
func personOptions(argv []string) (o LaunchOptions, dropped []string) {
	argv = offAccount(argv)
	for i := 1; i < len(argv); i++ {
		if argv[i] == "--" {
			break
		}
		flag, _, joined := strings.Cut(argv[i], "=")
		if !strings.HasPrefix(flag, "-") {
			continue
		}
		words := []string{argv[i]}
		take := func(limit int) {
			for n := 0; !joined && n < limit && i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-"); n++ {
				i++
				words = append(words, argv[i])
			}
		}
		count := func(kind int) int { return []int{0, 1, len(argv)}[kind] }
		if kind, ok := keptFlags[flag]; ok {
			take(count(kind))
			o.Extra = append(o.Extra, words...)
		} else if kind, ok := ownFlags[flag]; ok {
			take(count(kind))
		} else if flag == "--effort" || flag == "--remote-control" || flag == "--rc" {
			take(1)
			o.Extra = append(o.Extra, words...)
		} else {
			dropped = append(dropped, flag)
		}
	}
	o.lift()
	return o, dropped
}
