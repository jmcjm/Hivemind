package hooks

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// droneEvent is the engine-neutral drone hook:
//
//	hive hook drone-event <turn|decision|failed|session-start> --engine <name>
//
// An engine's hook or plugin runs it with its own payload on stdin; only the engine's ParseEvent
// reads that payload. The core decides what the event means for the swarm: the letter to the
// coordinator (the same subjects drone-ping sends), the mute marker, the report status, the
// recorded session id. Without --engine the drone's meta.json names the engine (absent: claude).
//
// It exits 0 on every path and never writes to stdout: codex reads a Stop hook's stdout as a
// decision about the turn.
func droneEvent(ctx context.Context, e *Env, args []string) int {
	kind, engName, err := droneEventArgs(args)
	if err != nil {
		fmt.Fprintf(e.Stderr, "hive: hook drone-event: %s\n", err)
		return 0
	}
	me := e.env("HIVE_DRONE")
	if me == "" {
		return 0
	}
	droneDir := e.frontDir(e.env("HIVE_FRONT")) + "/drones/" + me
	metaPath := filepath.Join(droneDir, "meta.json")
	if engName == "" {
		engName = engine.Default
		if m, err := drone.LoadMeta(metaPath); err == nil && m.Get("engine") != "" {
			engName = m.Get("engine")
		}
	}
	eng, err := engine.Get(engName)
	if err != nil {
		fmt.Fprintf(e.Stderr, "hive: hook drone-event: %s\n", err)
		return 0
	}
	ev, handle, err := eng.ParseEvent(engine.HookKind(kind), e.Stdin)
	if err != nil {
		fmt.Fprintf(e.Stderr, "hive: hook drone-event %s: %s payload unreadable: %s\n", kind, engName, err)
		return 0
	}
	if !handle {
		return 0
	}
	// What the context holds is recorded for muted drones too: the guard and status read it.
	if ev.Tokens > 0 && (ev.Kind == engine.TurnEnded || ev.Kind == engine.TurnFailed) {
		writeContext(droneDir, ev.Tokens, e.now())
	}
	if ev.Kind == engine.SessionStarted {
		var kv []string
		if ev.SessionID != "" {
			kv = append(kv, "session_id", ev.SessionID)
		}
		if ev.Transcript != "" {
			kv = append(kv, "transcript_path", ev.Transcript)
		}
		if len(kv) > 0 && regular(metaPath) {
			if err := drone.SetMeta(metaPath, kv...); err != nil {
				fmt.Fprintf(e.Stderr, "hive: hook drone-event: cannot record the session in %s\n", metaPath)
			}
		}
		return 0
	}
	if regular(droneDir + "/.mute") {
		return 0
	}

	report := droneDir + "/report.md"
	hasReport := regular(report)
	status := "no report"
	if hasReport {
		status = reportWord(report)
	}
	withReport := func(body string) string {
		if !hasReport {
			return body
		}
		if body != "" {
			body += "\n"
		}
		return body + "report: " + report
	}

	switch ev.Kind {
	case engine.TurnEnded:
		subject := "finished a turn (report: " + status + ")"
		body := withReport("")
		if hasReport && e.clickupOn(droneDir) && e.startClickupSync("done", subject, body) {
			return 0
		}
		e.send(ctx, "done", subject, body)
	case engine.Decision:
		e.send(ctx, "decision", "needs a decision", withReport(strings.TrimRight(ev.Message, "\n")))
	case engine.TurnFailed:
		msg := strings.Join(strings.Fields(ev.Message), " ")
		if msg == "" {
			msg = "unknown error"
		}
		reason := cut(strings.NewReplacer("(", "", ")", "").Replace(msg), 80)
		e.send(ctx, "done", "turn failed: "+reason, withReport(cut(msg, 500)))
	}
	return 0
}

// droneEventArgs reads `<kind> [--engine <name>|--engine=<name>]`.
func droneEventArgs(args []string) (kind, eng string, err error) {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--engine":
			if i+1 >= len(args) {
				return "", "", fmt.Errorf("--engine needs a name")
			}
			i++
			eng = args[i]
		case strings.HasPrefix(a, "--engine="):
			eng = strings.TrimPrefix(a, "--engine=")
		case strings.HasPrefix(a, "-"):
			return "", "", fmt.Errorf("unknown flag '%s'", a)
		case kind == "":
			kind = a
		default:
			return "", "", fmt.Errorf("unexpected argument '%s'", a)
		}
	}
	switch engine.HookKind(kind) {
	case engine.HookTurn, engine.HookDecision, engine.HookFailed, engine.HookSessionStart:
		return kind, eng, nil
	}
	return "", "", fmt.Errorf("usage: hive hook drone-event <turn|decision|failed|session-start> --engine <name>")
}

// ContextFile is the drone's last known context size, written by drone-event:
// {"tokens":N,"at":<unix seconds>}, one line.
const ContextFile = ".context"

func writeContext(droneDir string, tokens int, now time.Time) {
	if !isDir(droneDir) {
		return
	}
	line := `{"tokens":` + strconv.Itoa(tokens) + `,"at":` + strconv.FormatInt(now.Unix(), 10) + "}\n"
	tmpfile.Write(filepath.Join(droneDir, ContextFile), ContextFile+".", []byte(line), 0o644)
}

// cut shortens s to n runes.
func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}
