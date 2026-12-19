package hooks

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// The internal hook the drone hooks start detached, for what may take long: the plugins' events
// and the bash-era clickup-sync.sh. followUpOld is the name of earlier builds, kept for a follow-up
// one of them started.
const (
	followUp    = "_drone-turn"
	followUpOld = "_drone-ping-clickup"
)

// followUpLimit bounds everything a follow-up waits for, as drone-ping's `timeout 120` did.
const followUpLimit = 120 * time.Second

// letter sends the drone's letter of kind done (end of turn) or decision. The plugins that want
// the event get it, and so does clickup-sync.sh where ClickUp still runs as the bash script: both in
// a detached follow-up, so the hook returns at once. For a turn the follow-up sends the letter once
// they answered, their notes in its subject; a decision's letter goes out at once and the plugins
// hear of it afterwards, because a dialog must not wait on a plugin.
func (e *Env) letter(ctx context.Context, droneDir, kind, subject, body string, hasReport bool, message string) {
	switch kind {
	case "done":
		legacy := hasReport && e.clickupOn(droneDir)
		if (legacy || e.Plugins.Subscribed(hiveplugin.EventTurnEnded)) && e.startFollowUp("turn", kind, subject, body, legacy) {
			return
		}
		e.send(ctx, kind, subject, body)
	case "decision":
		e.send(ctx, kind, subject, body)
		if e.Plugins.Subscribed(hiveplugin.EventDroneDecision) {
			e.startFollowUp("notify", kind, subject, message, false)
		}
	default:
		e.send(ctx, kind, subject, body)
	}
}

// startFollowUp starts `hive hook _drone-turn <mode> <kind> <subject> <body> <legacy>` in a session
// of its own and reports whether it started; when it did not, the caller sends the plain letter.
func (e *Env) startFollowUp(mode, kind, subject, body string, legacy bool) bool {
	if e.Exe == "" {
		return false
	}
	null, err := os.OpenFile(os.DevNull, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer null.Close()
	l := "0"
	if legacy {
		l = "1"
	}
	cmd := exec.Command(e.Exe, "hook", followUp, mode, kind, subject, body, l)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = null, null, null
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return false
	}
	cmd.Process.Release()
	return true
}

// turnFollowUp is the follow-up. mode turn: clickup-sync.sh (when legacy) and the plugins'
// drone.turn_ended handlers run side by side within followUpLimit, then the letter goes out with
// their notes in its subject: "finished a turn (report: DONE, ClickUp T → done ✓, <note>)". mode
// notify: the plugins get drone.decision, body being the dialog's text.
func turnFollowUp(ctx context.Context, e *Env, args []string) int {
	if len(args) == 3 { // a follow-up of an earlier build: clickup-sync only
		args = []string{"turn", args[0], args[1], args[2], "1"}
	}
	if len(args) < 5 {
		return 0
	}
	mode, kind, subject, body, legacy := args[0], args[1], args[2], args[3], args[4] == "1"
	f := e.machine().Front(e.env("HIVE_FRONT"))
	name := e.env("HIVE_DRONE")
	ctx, cancel := context.WithTimeout(ctx, followUpLimit)
	defer cancel()
	if mode == "notify" {
		e.Plugins.Emit(ctx, plugin.NewDroneEvent(hiveplugin.EventDroneDecision, f, name, map[string]any{"message": body}), nil)
		return 0
	}
	var wg sync.WaitGroup
	var legacyNote string
	var notes []string
	if legacy {
		wg.Go(func() { legacyNote = "ClickUp " + e.clickupSync(ctx, f.DroneDir(name)) })
	}
	if e.Plugins.Subscribed(hiveplugin.EventTurnEnded) {
		wg.Go(func() {
			notes = e.Plugins.Emit(ctx, plugin.NewDroneEvent(hiveplugin.EventTurnEnded, f, name, map[string]any{"kind": kind, "subject": subject}), nil)
		})
	}
	wg.Wait()
	if legacy {
		notes = append([]string{legacyNote}, notes...)
	}
	e.send(context.Background(), kind, withNotes(subject, notes), body)
	return 0
}

// withNotes puts notes into a letter's subject: inside its closing parenthesis, after a comma,
// or in a parenthesis of their own.
func withNotes(subject string, notes []string) string {
	if len(notes) == 0 {
		return subject
	}
	n := strings.Join(notes, ", ")
	if s, ok := strings.CutSuffix(subject, ")"); ok {
		return s + ", " + n + ")"
	}
	return subject + " (" + n + ")"
}

// clickupSync runs the bash-era clickup-sync.sh and returns the outcome it recorded in the drone's
// .clickup-sync for the report's mtime ("<mtime>\t<outcome>"), "sync pending" without one.
func (e *Env) clickupSync(ctx context.Context, droneDir string) string {
	cmd := exec.CommandContext(ctx, e.clickupSyncPath())
	cmd.Env = append(withoutKey(os.Environ(), "HIVE_DIR"), "HIVE_DIR="+e.Cfg.Dir)
	cmd.Run()
	outcome := ""
	if fi, err := os.Stat(droneDir + "/report.md"); err == nil {
		m := strconv.FormatInt(fi.ModTime().Unix(), 10)
		if b, err := os.ReadFile(droneDir + "/.clickup-sync"); err == nil {
			for _, line := range bytes.Split(b, []byte{'\n'}) {
				f := strings.Split(string(line), "\t")
				if len(f) >= 2 && f[0] == m {
					outcome = f[1]
				}
			}
		}
	}
	if outcome == "" {
		outcome = "sync pending"
	}
	return outcome
}
