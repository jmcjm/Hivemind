package spawn

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/brief"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// UnknownDrone is the refusal for a drone this front does not have. With several fronts the
// likely reason is that it lives in another one, and the message says which and how to reach it.
func (e *Env) UnknownDrone(name string) error {
	f, ok := e.machine().DroneFront(name)
	if !ok || paths.Label(f) == e.Front.Label() {
		return Die("unknown drone: %s", name)
	}
	l := paths.Label(f)
	return Die("unknown drone in front %s: %s — it belongs to front %s (hive --front %s <command> %s)", e.Front.Label(), name, l, l, name)
}

// engineOf is the engine a drone runs; claude when its meta names none or cannot be read.
func engineOf(m *drone.Meta) engine.Engine {
	if m != nil {
		if en, err := engine.ForMeta(m); err == nil {
			return en
		}
	}
	en, _ := engine.Get(engine.Default)
	return en
}

// Pending is the text a human left in the drone's input field, "" when it is clean. The prompt is
// shared with the human: typing into it with text pending would send their words, or glue ours
// onto them. A pane herdr cannot read is an error, never clean.
func (e *Env) Pending(ctx context.Context, eng engine.Engine, pane string) (string, error) {
	screen, err := e.Herdr.PaneRead(ctx, pane, herdr.ReadOpts{Lines: 60, ANSI: true})
	if err != nil {
		return "", err
	}
	return eng.PromptPending(screen), nil
}

// paneOf is the drone's meta and pane; an unknown drone (no readable meta.json) is refused.
func (e *Env) paneOf(name string) (*drone.Meta, string, error) {
	m, err := drone.Load(e.Front.Front, name)
	if err != nil {
		return nil, "", e.UnknownDrone(name)
	}
	return m, m.Get("pane_id"), nil
}

// Task installs a brief for the drone and types one line pointing at it:
//
//	Read <dir>/brief.md and carry out the task it describes.
//
// The brief is checked, its boundaries expanded and the reporting protocol appended in a staging
// file (.brief.staged) that replaces brief.md only once it passed: a refused brief must not take
// the drone's current one with it. Delivery is confirmed by the drone's status. It returns an
// *Error with code 1 and no message when the task was sent but the drone never started.
func (e *Env) Task(ctx context.Context, name, src string, stdin io.Reader) error {
	f, m := e.Front.Front, e.machine()
	dir := f.DroneDir(name)
	if !fileExists(drone.MetaPath(f, name)) {
		return e.UnknownDrone(name)
	}
	meta, pane, err := e.paneOf(name)
	if err != nil {
		return err
	}
	eng := engineOf(meta)
	var text []byte
	if src == "-" {
		text, err = io.ReadAll(stdin)
	} else {
		text, err = os.ReadFile(src)
	}
	if err != nil {
		return Die("cannot read the brief: %s", src)
	}
	// Every brief states its boundaries: drones run with bypass permissions and ask about nothing.
	v := brief.VocabularyFrom(e.Cfg)
	// The plugins' brief gates see the brief as written, with its boundary blocks named, not yet
	// expanded. A refusal leaves the drone's current brief alone.
	var verdict plugin.Verdict
	if e.Plugins != nil {
		in := plugin.BriefIn{Drone: name, Front: f.Label(), Brief: string(text), Rules: v.Names(text), Meta: plugin.DroneOf(f, name).Meta}
		if in.Rules == nil {
			in.Rules = []string{}
		}
		verdict = e.Plugins.Gate(ctx, in)
		if verdict.Refusal != "" {
			return Die("brief refused: %s", verdict.Refusal)
		}
		for _, w := range verdict.Warnings {
			fmt.Fprintf(e.Err, "task: warning — %s\n", w)
		}
	}
	expanded, files, err := v.Expand(text, m.Rules)
	var refused *brief.RefusedError
	switch {
	case err == nil:
		text = expanded
		if len(files) > 0 {
			var names []string
			for _, p := range files {
				names = append(names, filepath.Base(p))
			}
			fmt.Fprintf(e.Out, "task: boundaries for %s from %s\n", name, strings.Join(names, " "))
		}
	case errors.Is(err, brief.ErrNoBoundaries):
		if e.Cfg.String("HIVE_NO_RULES", "0") != "1" {
			kw, head := v.Primary()
			return Die("brief has no boundaries — add a line '%s: <blocks>' (blocks in %s: %s) or a '## %s' section (HIVE_NO_RULES=1 to skip on purpose)",
				kw, m.Rules, v.Listing(m.Rules), head)
		}
	case errors.As(err, &refused):
		return Die("brief refused: %s", refused.Msg)
	default:
		return Die("brief refused: could not expand its boundaries")
	}

	custom, _ := brief.Slot(m.Dir, brief.SlotReportProtocol)
	footer, _ := brief.Slot(m.Dir, brief.SlotFooter)
	// The plugins' report sections follow the reporting protocol; their footer text, the site's.
	extra := append(e.pluginText(ctx, hiveplugin.SlotReportProtocol, name), verdict.ReportProtocol...)
	footers := append([]string{footer}, e.pluginText(ctx, hiveplugin.SlotFooter, name)...)
	if footers[0] == "" {
		footers = footers[1:]
	}
	text = append(text, brief.ReportProtocol(dir, custom)+brief.Extra(dir, extra)+brief.Footer(strings.Join(footers, "\n\n"))...)
	// A planned big task says so: 'Context: large' (or off) turns the drone's context guard off
	// for this task, 'Context: <N>' sets its limit; without the line the default limit holds.
	limit, written, ok := brief.ContextLimit(text)
	if !ok {
		return Die("brief refused: 'Context: %s' — use large, off or a token count (900k)", written)
	}
	// Every refusal comes before anything of the drone's current task changes: a task that is not
	// delivered must leave its brief, its report and its guard as they were.
	msg := "Read " + dir + "/brief.md and carry out the task it describes."
	// 'done' = the previous turn finished: the state before sending keeps a stale 'done' from
	// passing for delivery of the new task.
	pre := herdr.Status(ctx, e.Herdr, pane)
	if pre == "dead" {
		return Die("drone %s is dead", name)
	}
	if err := e.refusePending(ctx, eng, name, pane, "", " not my task"); err != nil {
		return err
	}
	// A queued task runs after the current turn and reads brief.md then: a second one queued
	// behind it would replace that brief before the first ever ran. The marker goes once the drone
	// is seen idle, its queue consumed.
	queued := filepath.Join(dir, ".task-queued")
	if pre == "working" && fileExists(queued) {
		return Die("drone %s is working and has a task queued already — a second one would overwrite its brief before it ran. Wait until its turn ends (hive wait %s) and retry", name, name)
	}
	if pre != "working" {
		os.Remove(queued)
	}

	// The previous report is archived, not deleted: it is often the input to the next turn. One
	// that cannot be moved aside would pass for the new task's report.
	report := filepath.Join(dir, "report.md")
	prev, err := archiveReport(dir)
	if err != nil {
		return Die("cannot archive the previous report of %s (%s) — nothing changed", name, err)
	}

	staged := filepath.Join(dir, ".brief.staged")
	if err := os.WriteFile(staged, text, 0o666); err != nil {
		os.Remove(staged)
		return Die("cannot install the brief for %s", name)
	}
	if err := os.Rename(staged, filepath.Join(dir, "brief.md")); err != nil {
		os.Remove(staged)
		return Die("cannot install the brief for %s", name)
	}
	if prev != "" {
		fmt.Fprintf(e.Out, "task: previous report of %s archived as %s\n", name, prev)
	}
	kv := []string{"ctx_limit", limit}
	tracked := false
	for _, p := range verdict.Meta {
		kv = append(kv, p[0], p[1])
		tracked = tracked || p[0] == "clickup_task"
	}
	// With ClickUp tracking configured, a brief no gate tied to a task holds none: the previous
	// task's id would otherwise stay, and the turn-end sync would report this task's result to it.
	if !tracked && fileExists(filepath.Join(e.Cfg.Dir, "clickup", "config")) {
		kv = append(kv, "clickup_task", "", "modules", "", "impact", "")
		if e.Cfg.String("HIVE_NO_CLICKUP", "0") != "1" {
			fmt.Fprintf(e.Err, "task: warning — ClickUp tracking is configured, but no plugin gate tied this brief to a task: %s holds none (HIVE_NO_CLICKUP=1 when that is meant)\n", name)
		}
	}
	if drone.SetMeta(drone.MetaPath(f, name), kv...) != nil {
		fmt.Fprintln(e.Err, "task: warning — could not record the context limit in meta.json")
	}
	os.Remove(filepath.Join(dir, ".ctx-guard")) // each task starts the guard afresh
	if limit != "" {
		fmt.Fprintf(e.Out, "task: context limit of %s for this task: %s\n", name, limit)
	}
	drone.ClearVerdicts(f, name, true)
	// The plugins learn of the task once its brief is in place, before it is typed: whatever they
	// do (ClickUp's start comment) never fails the brief.
	e.emit(ctx, DroneEvent(hiveplugin.EventTaskAssigned, f, name, map[string]any{
		"brief": filepath.Join(dir, "brief.md"), "title": brief.Title(text)}))

	if pre == "working" {
		// Claude Code queues the message: deliver once, never retry (a retry queues it twice).
		if err := e.refusePending(ctx, eng, name, pane, "", " not my task"); err != nil {
			return err
		}
		if e.Herdr.AgentPrompt(ctx, name, msg) != nil {
			return Die("failed to send the task to %s", name)
		}
		touch(queued)
		fmt.Fprintf(e.Out, "task: %s is working — task queued, will run after the current turn\n", name)
		return nil
	}
	// agent prompt appends Enter and rejects a drone stuck at a dialog (agent_blocked). Success
	// does not prove the agent started a turn: a fresh drone can lose its first input. Delivery is
	// confirmed by status. The prompt is read again before every attempt: a human may have started
	// typing since, and Enter would send their text; our own line left over is not theirs.
	for attempt := 1; attempt <= 3; attempt++ {
		if attempt > 1 {
			if err := e.refusePending(ctx, eng, name, pane, msg, " not my task"); err != nil {
				return err
			}
		}
		if err := e.Herdr.AgentPrompt(ctx, name, msg); err != nil {
			if herdr.HasCode(err, "agent_blocked") {
				return Die("drone %s is stuck at a dialog — check: hive peek %s", name, name)
			}
			return Die("failed to send the task to %s: %s", name, output(err))
		}
		for range 6 {
			e.sleep(2 * time.Second)
			st := herdr.Status(ctx, e.Herdr, pane)
			switch {
			case st == "working":
				fmt.Fprintf(e.Out, "task: %s <- %s/brief.md (attempt %d)\n", name, dir, attempt)
				return nil
			case fileExists(report):
				// A fast drone finished between polls: its report is proof of delivery.
				fmt.Fprintf(e.Out, "task: %s <- %s/brief.md (attempt %d, fast finish)\n", name, dir, attempt)
				return nil
			case st == "done" && pre != "done":
				fmt.Fprintf(e.Out, "task: %s <- %s/brief.md (attempt %d)\n", name, dir, attempt)
				return nil
			case st == "dead":
				return Die("drone %s is dead", name)
			}
		}
	}
	fmt.Fprintf(e.Err, "task: %s — SENT but the drone did not start (status: %s). Check: hive peek %s\n", name, herdr.Status(ctx, e.Herdr, pane), name)
	return Silent
}

// archiveReport moves dir/report.md aside as report-YYYYmmdd-HHMMSS.md (-2, -3, … when that name
// is taken: two tasks in one second must not overwrite the first archive) and returns its new
// path; "" when there was no report.
func archiveReport(dir string) (string, error) {
	report := filepath.Join(dir, "report.md")
	if !fileExists(report) {
		return "", nil
	}
	base := filepath.Join(dir, "report-"+time.Now().Format("20060102-150405"))
	for i := 1; ; i++ {
		prev := base + ".md"
		if i > 1 {
			prev = fmt.Sprintf("%s-%d.md", base, i)
		}
		// link(2) never replaces an archive that took the name first.
		err := os.Link(report, prev)
		if errors.Is(err, os.ErrExist) {
			continue
		}
		if err != nil {
			return "", err
		}
		if err := os.Remove(report); err != nil {
			os.Remove(prev)
			return "", err
		}
		return prev, nil
	}
}

// refusePending refuses to type into the drone's prompt while it holds text other than ours (a
// human's) or cannot be read at all: Enter would send what is there. why ends the refusal's
// "Enter would send THAT" (" not my task" for a task).
func (e *Env) refusePending(ctx context.Context, eng engine.Engine, name, pane, ours, why string) error {
	p, err := e.Pending(ctx, eng, pane)
	if err != nil {
		return Die("cannot read the prompt of %s — not sending: Enter could send what a human left there. Check: hive peek %s", name, name)
	}
	if p != "" && p != ours {
		sep := ","
		if why == "" {
			sep = ""
		}
		return Die("drone %s has unsent text in its prompt: \"%s\"\nNot sending — Enter would send THAT%s%s. Sort the prompt out (hive clear %s) and retry.", name, p, sep, why, name)
	}
	return nil
}

// Say types text into the drone's prompt. text "-" alone reads it from stdin.
func (e *Env) Say(ctx context.Context, name string, words []string, stdin io.Reader) error {
	meta, pane, err := e.paneOf(name)
	if err != nil {
		return err
	}
	if err := e.refusePending(ctx, engineOf(meta), name, pane, "", ""); err != nil {
		return err
	}
	var text string
	if len(words) == 1 && words[0] == "-" {
		b, _ := io.ReadAll(stdin)
		text = strings.TrimRight(strings.ReplaceAll(string(b), "\x00", ""), "\n")
		if text == "" {
			return Die("say: stdin was empty — nothing sent")
		}
	} else {
		text = strings.Join(words, " ")
	}
	if err := e.Herdr.AgentPrompt(ctx, name, text); err != nil {
		if herdr.HasCode(err, "agent_blocked") {
			return Die("drone %s is stuck at a dialog — check: hive peek %s", name, name)
		}
		return Die("failed to send to %s: %s", name, output(err))
	}
	shown := text
	if r := []rune(shown); len(r) > 120 {
		shown = string(r[:120])
	}
	fmt.Fprintf(e.Out, "say: %s <- %s\n", name, shown)
	return nil
}

// Clear empties the drone's input field (ctrl+u) when a human left text there.
func (e *Env) Clear(ctx context.Context, name string) error {
	meta, pane, err := e.paneOf(name)
	if err != nil {
		return err
	}
	eng := engineOf(meta)
	p, err := e.Pending(ctx, eng, pane)
	if err != nil {
		return Die("clear: cannot read the prompt of %s — nothing sent", name)
	}
	if p == "" {
		fmt.Fprintf(e.Out, "clear: %s — prompt already clean\n", name)
		return nil
	}
	fmt.Fprintf(e.Out, "clear: %s — removing from the prompt: \"%s\"\n", name, p)
	keys, rounds := []string{"ctrl+u"}, 1
	if c, ok := eng.(engine.Clearer); ok {
		keys, rounds = c.ClearKeys(), 20
	}
	still := p
	for range rounds {
		for _, k := range keys {
			e.Herdr.PaneSendKeys(ctx, pane, k)
		}
		e.sleep(time.Second)
		if still, err = e.Pending(ctx, eng, pane); err == nil && still == "" {
			fmt.Fprintf(e.Out, "clear: %s — clean\n", name)
			return nil
		}
	}
	return Die("failed to clear the prompt (left over: \"%s\")", still)
}

// writeAtomic replaces path by data through a temporary file next to it.
func writeAtomic(path string, data []byte) error {
	mode := os.FileMode(0o600)
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
	}
	return tmpfile.Write(path, "tmp", data, mode)
}
