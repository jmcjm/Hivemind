package hive

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jmcjm/Hivemind/internal/brief"
	"github.com/jmcjm/Hivemind/internal/guard"
	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// payload is the part of a Claude Code or codex hook's input the hooks read.
type payload struct {
	SessionID      string `json:"session_id"`
	Event          string `json:"hook_event_name"`
	AgentID        string `json:"agent_id"`
	Source         string `json:"source"` // SessionStart: startup, resume, clear, compact
	TranscriptPath string `json:"transcript_path"`
	Prompt         string `json:"prompt"` // UserPromptSubmit
}

func readPayload(b []byte) payload {
	var p payload
	json.Unmarshal(b, &p, json.RejectUnknownMembers(false))
	return p
}

// Hook runs one hook and returns its exit code. Every hook acts only in a session hc-hive started
// (HC_HIVE_ROLE), and never for a subagent.
func (e *Env) Hook(name string, args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	coord := e.Getenv(RoleEnv) == RoleCoord && e.Getenv("HIVE_DRONE") == ""
	if d := e.Getenv("HIVE_DRONE"); d != "" && e.Getenv(RoleEnv) == RoleDrone {
		e.claimStart(d)
	}
	if name == "coord-guard" { // reads its payload itself, subagents included
		if coord {
			return e.contextGuard(stdin, stdout)
		}
		return 0
	}
	if name == "drone-event" || name == "drone-deny" { // opencode's or codex's payload, not Claude Code's
		d := e.Getenv("HIVE_DRONE")
		if d == "" || e.Getenv(RoleEnv) != RoleDrone {
			return 0
		}
		if name == "drone-deny" {
			return guard.CodexDeny(&guard.Env{Cfg: e.Cfg, Stdin: stdin, Stdout: io.Discard, Stderr: stderr}, "hc-hive")
		}
		return e.droneEvent(d, args, io.LimitReader(stdin, 1<<20), stdout)
	}
	raw, _ := io.ReadAll(io.LimitReader(stdin, 1<<20))
	p := readPayload(raw)
	if p.AgentID != "" {
		return 0
	}
	role, drone := e.Getenv(RoleEnv), e.Getenv("HIVE_DRONE")
	// A new process cannot know whether its predecessor's wake-up was ever handled: letters
	// still in the box are told again.
	forget := p.Event == "SessionStart" && (p.Source == "startup" || p.Source == "resume")
	switch {
	case name == "coord-ear" && role == RoleCoord && drone == "":
		return e.ear(hookOwner(), e.Front.Mailbox("coord"), forget, true, stderr)
	case name == "coord-prompt" && coord:
		// codex takes a letter's line as a prompt; the ear has put the mail reminder on it.
		if !strings.HasPrefix(p.Prompt, "HIVE-MAIL ") {
			e.promptReminder(stdout)
		}
	case name == "remote-turn" && coord && len(args) == 2:
		e.remoteTurn(args[0], args[1])
	case name == "remote-revive" && coord && len(args) == 2:
		e.remoteRevive(args[0], args[1])
	case name == "coord-session" && coord: // codex, whose launcher reports the way back
		if p.SessionID != "" {
			e.self().update(e.Getenv("HC_TERMINAL_ID"), func(s *Session) { s.SessionID = p.SessionID })
		}
		e.creedInject(p.Source, stdout)
	case name == "coord-enter" && coord: // opencode's plugins, before a message goes into a session
		e.enterSession(p, stdout)
	case name == "coord-forget" && coord:
		if os.WriteFile(forgetPath(e.Front.Mailbox("coord")), nil, 0o644) != nil {
			return 1
		}
	case name == "coord-compact" && coord:
		e.compactBrief(stdout)
	case name == "coord-creed" && coord:
		e.creedInject(p.Source, stdout)
	case name == "drone-ear" && role == RoleDrone && drone != "":
		return e.ear(hookOwner(), e.Front.Mailbox(drone), forget, false, stderr)
	case name == "resume" && (role == RoleCoord && drone == "" || role == RoleDrone && drone != ""):
		e.resumeReport(p)
	case name == "drone-stop" && role == RoleDrone && drone != "":
		e.droneStop(drone, p, stdout)
	case name == "drone-turn" && role == RoleDrone && drone != "":
		e.droneTurn(drone, args)
	}
	return 0
}

// ear is a session's mail listener, an asyncRewake hook: it waits until a loud letter the session
// has not been told about lands in box, then exits 2 with one HIVE-MAIL line on stderr. Claude
// Code wakes the session with that line, idle or mid-turn, and the prompt is never touched. One
// ear listens per mailbox (flock): the events that arm it find it armed and leave. It ends with
// owner, the agent it listens for. forget (a new or resumed process) drops the list of letters
// already told. The coordinator's ear repeats itself about letters that stay unread (unreadLine), and watches the front's drones (watchDrones) and their
// unread mail (strandedMail), and exchanges mail with those on other machines (watchMachines), while
// it listens.
func (e *Env) ear(owner int, box string, forget, coord bool, stderr io.Writer) int {
	if owner <= 1 {
		return 0
	}
	if err := os.MkdirAll(box, 0o777); err != nil {
		return 0
	}
	tick := time.Duration(e.Cfg.Secs("HIVE_EAR_TICK", 1)) * time.Second
	unlock, ok := e.earLock(box, owner, tick)
	if !ok {
		return 0
	}
	defer unlock()
	if forget {
		os.Remove(toldPath(box))
	}
	var lastStranded time.Time
	// Held while the watch acts on a drone: the ear does not leave halfway through a revive. Let go
	// once the watch is cancelled, for a launcher that listens again in the same process.
	var busy sync.Mutex
	leaves := false
	defer func() {
		if leaves {
			busy.Unlock()
		}
	}()
	if coord {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go e.watchDrones(ctx, &busy)
		go e.watchMachines(ctx, &busy)
	}
	say := func(line string) int {
		if coord {
			if r := e.siteLine("mail-reminder.txt"); r != "" {
				line += " — " + r
			}
		}
		busy.Lock()
		leaves = true
		fmt.Fprintln(stderr, line)
		return 2
	}
	for {
		if coord && time.Since(lastStranded) >= 5*time.Second {
			lastStranded = time.Now()
			e.strandedMail()
		}
		if os.Remove(forgetPath(box)) == nil {
			os.Remove(toldPath(box))
		}
		var fresh []mail.Entry
		told := toldIn(box) // each time: codexLine.ended takes letters off it
		for _, en := range mail.Classify(mail.List(box), false) {
			if en.Loud && !told[filepath.Base(en.Path)] {
				fresh = append(fresh, en)
			}
		}
		if len(fresh) > 0 {
			// A burst is told in one line: give its other letters a moment to land.
			time.Sleep(tick)
			toldMu.Lock()
			fresh, told = fresh[:0], toldIn(box)
			var keep []string
			for _, en := range mail.Classify(mail.List(box), false) {
				b := filepath.Base(en.Path)
				keep = append(keep, b) // only letters still in the box stay in the told list
				if en.Loud && !told[b] {
					fresh = append(fresh, en)
				}
			}
			writeTold(box, keep)
			toldMu.Unlock()
			if len(fresh) == 0 { // read meanwhile: nothing to tell
				continue
			}
			return say(earLine(fresh))
		}
		if coord {
			if line := e.unreadLine(box); line != "" {
				return say(line)
			}
		}
		if syscall.Kill(owner, 0) != nil {
			return 0
		}
		time.Sleep(tick)
	}
}

// unreadLine reminds the coordinator of loud letters it was told of and has not read for
// HIVE_MAIL_REMIND (600 s), "" when there is nothing to say. The period runs from the last line about
// its mail, a reminder included. 0 switches it off: Claude Code stops a session that wakes itself.
func (e *Env) unreadLine(box string) string {
	every, now := time.Duration(e.Cfg.Secs("HIVE_MAIL_REMIND", 600))*time.Second, time.Now()
	fi, err := os.Stat(toldPath(box))
	if every <= 0 || err != nil || now.Sub(fi.ModTime()) < every {
		return ""
	}
	n, oldest := 0, now
	for _, en := range mail.Classify(mail.List(box), false) {
		if fi, err := os.Stat(en.Path); en.Loud && err == nil {
			n++
			if fi.ModTime().Before(oldest) {
				oldest = fi.ModTime()
			}
		}
	}
	if n == 0 || now.Sub(oldest) < every || os.Chtimes(toldPath(box), now, now) != nil {
		return ""
	}
	return fmt.Sprintf("HIVE-MAIL reminder: %d unread, oldest %d min — run: hc-hive inbox", n, int(now.Sub(oldest).Minutes()))
}

// toldPath is the list of the letters in box its ear has told of, by file name.
func toldPath(box string) string { return filepath.Join(box, ".ear.told") }

// forgetPath asks the ear of box, from another process, to tell of every letter in it again: only the
// ear itself takes the list away, never between its own reading and writing of it.
func forgetPath(box string) string { return filepath.Join(box, ".ear.forget") }

// toldMu is held from a read of the list to the write that follows from it: in a codex agent's
// launcher the ear and the codexLine both change it.
var toldMu sync.Mutex

func toldIn(box string) map[string]bool {
	told := map[string]bool{}
	for _, l := range strings.Split(string(mustRead(toldPath(box))), "\n") {
		if l != "" {
			told[l] = true
		}
	}
	return told
}

func writeTold(box string, letters []string) {
	tmpfile.Write(toldPath(box), ".ear.told.", []byte(strings.Join(letters, "\n")+"\n"), 0o644)
}

// earLock takes the mailbox's ear lock for owner. Held for the same owner, the ear runs already.
// Held for another, it is the ear of a Claude Code that is gone (a resume replaced it), which
// notices within a tick and leaves: wait for it, or the resumed session would have no ear.
func (e *Env) earLock(box string, owner int, tick time.Duration) (func(), bool) {
	ownerPath := filepath.Join(box, ".ear.owner")
	until := time.Now().Add(3*tick + 2*time.Second)
	for {
		unlock, ok, err := lock.TryFlock(filepath.Join(box, ".ear.lock"))
		if err != nil {
			return nil, false
		}
		if ok {
			tmpfile.Write(ownerPath, ".ear.owner.", []byte(strconv.Itoa(owner)+"\n"), 0o644)
			return unlock, true
		}
		held, _ := strconv.Atoi(strings.TrimSpace(string(mustRead(ownerPath))))
		if held == owner || time.Now().After(until) {
			return nil, false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func earLine(fresh []mail.Entry) string {
	if len(fresh) == 1 {
		return "HIVE-MAIL " + cut(fresh[0].Item, 160) + " — run: hc-hive inbox"
	}
	var items []string
	for _, en := range fresh {
		items = append(items, cut(en.Item, 70))
	}
	return cut(fmt.Sprintf("HIVE-MAIL %d letters: %s", len(fresh), strings.Join(items, "; ")), 300) + " — run: hc-hive inbox"
}

func cut(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

// hookOwner is the Claude Code process that runs this hook: the first ancestor that is not the
// shell its hook command runs in.
func hookOwner() int {
	pid := os.Getppid()
	for i := 0; i < 8 && pid > 1; i++ {
		comm, ppid := procStat(pid)
		switch comm {
		case "sh", "bash", "dash", "zsh":
			pid = ppid
			continue
		}
		return pid
	}
	return 0
}

func procStat(pid int) (comm string, ppid int) {
	b, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return "", 0
	}
	s := string(b)
	l, r := strings.IndexByte(s, '('), strings.LastIndexByte(s, ')')
	if l < 0 || r < l {
		return "", 0
	}
	f := strings.Fields(s[r+1:])
	if len(f) < 2 {
		return s[l+1 : r], 0
	}
	ppid, _ = strconv.Atoi(f[1])
	return s[l+1 : r], ppid
}

// droneStop is the drone's Stop and StopFailure hook: one letter to the coordinator per turn end.
// A new or changed report makes it loud ("turn ended (report: DONE)"); a turn without one is quiet,
// so the coordinator is woken by results, not by every turn. A failed turn is always loud.
// Over its soft context limit for the first time (guard.Drone), the turn end
// is held instead, so the drone writes a handoff: no letter for that stop, the turn goes on.
func (e *Env) droneStop(name string, p payload, stdout io.Writer) {
	dir, failed := e.Front.DroneDir(name), p.Event == "StopFailure"
	if !failed {
		if held := guard.Drone(e.Cfg, dir, p.TranscriptPath); held != "" {
			fmt.Fprintln(stdout, held)
			return
		}
	}
	e.turnLetter(name, failed, "")
}

// turnLetter is the letter of a turn's end; why says what a failed turn failed on, when known.
func (e *Env) turnLetter(name string, failed bool, why string) {
	dir := e.Front.DroneDir(name)
	report := filepath.Join(dir, "report.md")
	mark := filepath.Join(dir, ".reported")
	subject, body := "turn ended (report: no report)", ""
	if fi, err := os.Stat(report); err == nil && fi.Mode().IsRegular() {
		stamp := fmt.Sprintf("%d %d", fi.ModTime().UnixNano(), fi.Size())
		if strings.TrimSpace(string(mustRead(mark))) == stamp {
			subject = "turn ended (report: no report since the last one)"
		} else {
			word := brief.ReportStatus(mustRead(report))
			if word == "" {
				word = "no STATUS line"
			}
			subject, body = "turn ended (report: "+word+")", "report: "+report+e.keepReport(name)
			tmpfile.Write(mark, ".reported.", []byte(stamp+"\n"), 0o644)
		}
	}
	subject = withContextNote(dir, subject)
	if failed {
		// "(report: no report" would make the letter quiet: a failed turn must wake the coordinator.
		subject = strings.Replace(strings.Replace(subject, "(report: no report", "(no report", 1), "turn ended", "turn failed", 1)
		body = strings.TrimSpace(why + "\n" + body)
	}
	// The plugins that want drone.turn_ended (ClickUp's report sync) may take up to two minutes:
	// they run in a follow-up of their own, which sends the letter with their notes, so the hook
	// returns at once.
	if e.Plugins().Subscribed(hiveplugin.EventTurnEnded) && e.followUp("drone-turn", subject, body) {
		return
	}
	if e.tellCoord(name, "done", subject, body) && !quietTurn(subject) {
		e.unheard(name, subject)
	}
}

// keepReport copies drone name's report to the place HIVE_REPORT_ARCHIVE names ({hive}, {front} and
// {drone} in it are filled in), where it outlives the drone's directory, and returns what the letter
// about the report has to add: nothing, or why there is no copy.
func (e *Env) keepReport(name string) string {
	t := e.Cfg.String("HIVE_REPORT_ARCHIVE", "")
	if t == "" || e.inOutpost() { // from an outpost the coordinator's side gets the report, and keeps it
		return ""
	}
	dst := strings.NewReplacer("{hive}", e.Machine.Dir, "{front}", e.Front.Label(), "{drone}", name).Replace(t)
	data, err := os.ReadFile(filepath.Join(e.Front.DroneDir(name), "report.md"))
	if err == nil {
		err = os.MkdirAll(filepath.Dir(dst), 0o777)
	}
	if err == nil {
		err = tmpfile.Write(dst, ".report.", data, 0o644)
	}
	if err != nil {
		return fmt.Sprintf("\nnot copied to HIVE_REPORT_ARCHIVE: %v", err)
	}
	return ""
}

func quietTurn(subject string) bool { return strings.Contains(subject, "(report: no report") }

// followUp starts `hc-hive hook <name> args…` in a session of its own, with the hook's
// environment, and reports whether it started.
func (e *Env) followUp(name string, args ...string) bool {
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer null.Close()
	cmd := exec.Command(e.Exe, append([]string{"hook", name}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = null, null, null
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if cmd.Start() != nil {
		return false
	}
	cmd.Process.Release()
	return true
}

// droneTurn is the turn-end follow-up: the plugins get drone.turn_ended, then the letter goes out
// with their notes in its subject, "turn ended (report: DONE, ClickUp T → done ✓)".
func (e *Env) droneTurn(name string, args []string) {
	if len(args) != 2 {
		return
	}
	subject, body := e.withPluginNotes(name, args[0]), args[1]
	if e.tellCoord(name, "done", subject, body) && !quietTurn(subject) {
		e.unheard(name, subject)
	}
}

// withPluginNotes hands the plugins drone.turn_ended and adds their notes to the letter's subject.
func (e *Env) withPluginNotes(name, subject string) string {
	notes := e.emit(hiveplugin.EventTurnEnded, name, map[string]any{"kind": "done", "subject": subject})
	if len(notes) > 0 {
		n := strings.Join(notes, ", ")
		if s, ok := strings.CutSuffix(subject, ")"); ok {
			subject = s + ", " + n + ")"
		} else {
			subject += " (" + n + ")"
		}
	}
	return subject
}

// withContextNote names the context limit in a turn letter once the guard has warned: the held
// turn's handoff ("context limit 600k (context ~612k): handoff (report: BLOCKED)"), or beside the
// report of a drone that had reported before the limit. As today's hive's drone letters say it.
func withContextNote(dir, subject string) string {
	var st struct {
		Tokens   int64 `json:"tokens"`
		WarnedAt *any  `json:"warned_at"`
		Pending  bool  `json:"pending"`
		Held     *bool `json:"held"`
	}
	path := filepath.Join(dir, ".ctx-guard")
	if json.Unmarshal(mustRead(path), &st, json.RejectUnknownMembers(false)) != nil || !st.Pending || st.WarnedAt == nil {
		return subject
	}
	limit, ok := (*st.WarnedAt).(float64)
	if !ok {
		return subject
	}
	what := fmt.Sprintf("context limit %dk (context ~%dk)", int64(limit)/1000, st.Tokens/1000)
	has := !strings.Contains(subject, "(report: no report")
	if has {
		// Told once: the next letter is the plain one.
		var m map[string]any
		if json.Unmarshal(mustRead(path), &m) == nil {
			m["pending"] = false
			if b, err := json.Marshal(m); err == nil {
				tmpfile.Write(path, ".ctx-guard.", b, 0o644)
			}
		}
	}
	rest, _ := strings.CutPrefix(subject, "turn ended ")
	switch {
	case st.Held != nil && !*st.Held:
		return subject + ", " + what
	case has:
		return what + ": handoff " + rest
	}
	return what + ": no handoff report yet"
}
