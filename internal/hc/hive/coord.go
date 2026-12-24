package hive

import (
	"context"
	_ "embed"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/hooks"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// coordCreed is the coordinator's discipline.
//
//go:embed coord-creed.md
var coordCreed string

// guideText is the longer part, which the coordinator reads when it needs it.
//
//go:embed guide.md
var guideText string

// Guide prints the coordinator's guide and, after it, what the site and the plugins add (skill.doc).
func (e *Env) Guide() {
	fmt.Fprint(e.Out, guideText)
	if more := e.slot(hiveplugin.SlotSkillDoc, ""); more != "" {
		fmt.Fprint(e.Out, "\n"+more+"\n")
	}
}

// creed is the coordinator's rules: hc-hive's, then the site's text/coord.creed.md (instead of them with
// HIVE_CREED_MODE=replace) and what the plugins add.
func (e *Env) creed() string {
	more := e.slot(hiveplugin.SlotCreed, "")
	if e.Cfg.String("HIVE_CREED_MODE", "") == "replace" {
		if site := mustRead(filepath.Join(e.Machine.Dir, "text", hiveplugin.SlotCreed+".md")); strings.TrimSpace(string(site)) != "" {
			return more
		}
	}
	return withSlot(strings.TrimRight(coordCreed, "\n"), more)
}

// coordSettings are the coordinator's settings beside its hooks, as today's coord-settings.json
// has them. The window is also set in env: a CLAUDE_CODE_AUTO_COMPACT_WINDOW inherited from the
// core's environment beats the autoCompactWindow key, the settings' env beats both. Idle
// compaction waits for the guard's threshold, so the state is saved before any compaction.
func coordSettings() map[string]any {
	return map[string]any{
		"autoCompactEnabled": true,
		"autoCompactWindow":  400000,
		"env": map[string]string{
			"CLAUDE_CODE_AUTO_COMPACT_WINDOW":     "400000",
			"CLAUDE_CODE_IDLE_COMPACT_MIN_TOKENS": "330000",
			"HIVE_COORD_WARN_TOKENS":              "330000",
		},
	}
}

// coordPrompt is the coordinator's system prompt addition: the protocol, the creed, and the owner's
// style card. A compaction never touches it.
func (e *Env) coordPrompt() (string, error) {
	style, err := e.styleCard()
	if err != nil {
		return "", err
	}
	return withSlot(withSlot(coordProtocol(e.Front.Label()), e.creed()), style), nil
}

// siteDirs are where the owner's style files are looked for: the front's coordinator home in
// hc-hive, then in today's hive, then the default front's in the same order, so one copy serves
// both hives and a front's own file beats the common one.
func (e *Env) siteDirs() []string {
	var out []string
	seen := map[string]bool{}
	for _, d := range []string{e.coordHome(), filepath.Join(e.Shared.CoordHome, e.Front.Name), e.Machine.CoordHome, e.Shared.CoordHome} {
		if d != "" && !seen[d] {
			seen[d] = true
			out = append(out, d)
		}
	}
	return out
}

// siteText is the first of the site files called name that holds more than blanks.
func (e *Env) siteText(name string) (text, path string) {
	for _, d := range e.siteDirs() {
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if b := mustRead(p); strings.TrimSpace(string(b)) != "" {
			return string(b), p
		}
	}
	return "", ""
}

// styleCard is style.md (or the file HIVE_COORD_STYLE names), capped at HIVE_COORD_STYLE_MAX
// bytes because it rides along with every request.
func (e *Env) styleCard() (string, error) {
	text, path := "", ""
	if p := e.Cfg.String("HIVE_COORD_STYLE", ""); p != "" {
		b, err := os.ReadFile(p)
		if err != nil {
			return "", Die("coord-start: the style card HIVE_COORD_STYLE names: %v", err)
		}
		text, path = string(b), p
	} else {
		text, path = e.siteText("style.md")
	}
	if strings.TrimSpace(text) == "" {
		return "", nil
	}
	if max := e.Cfg.Int("HIVE_COORD_STYLE_MAX", 8192); len(text) > max {
		return "", Die("coord-start: the style card %s is %d bytes, over HIVE_COORD_STYLE_MAX (%d): it rides along with every request", path, len(text), max)
	}
	return strings.TrimRight(text, "\n"), nil
}

// siteLine is the first line of a one-line site file (mail-reminder.txt, prompt-reminder.txt),
// trimmed and capped at HIVE_COORD_LINE_MAX characters; "" when no file has one.
func (e *Env) siteLine(name string) string {
	var line string
	for _, d := range e.siteDirs() {
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err != nil || !fi.Mode().IsRegular() {
			continue
		}
		line, _, _ = strings.Cut(string(mustRead(p)), "\n")
		if line = strings.TrimSpace(strings.ReplaceAll(line, "\r", "")); line != "" {
			break
		}
	}
	if max := e.Cfg.Int("HIVE_COORD_LINE_MAX", 200); max > 3 && utf8.RuneCountInString(line) > max {
		line = string([]rune(line)[:max-3]) + "..."
	}
	return line
}

// promptReminder is the UserPromptSubmit hook: the owner's prompt-reminder.txt line beside each
// message the person types.
func (e *Env) promptReminder(stdout io.Writer) {
	line := e.siteLine("prompt-reminder.txt")
	if line == "" {
		return
	}
	writeHookJSON(stdout, map[string]any{"hookSpecificOutput": map[string]string{
		"hookEventName": "UserPromptSubmit", "additionalContext": line}})
}

func writeHookJSON(w io.Writer, v any) {
	b, _ := json.Marshal(v, json.Deterministic(true))
	fmt.Fprintf(w, "%s\n", b)
}

// contextGuard is the Stop hook that asks for the state to be saved once per epoch before
// auto-compaction: today's coord-context-guard, with its state in the front's directory.
func (e *Env) contextGuard(stdin io.Reader, stdout io.Writer) int {
	cfg, err := config.LoadEnv(func(k string) (string, bool) {
		if k == "HIVE_DIR" {
			return e.Front.Dir, true
		}
		v := e.Getenv(k)
		return v, v != ""
	})
	if err != nil {
		return 0
	}
	cfg.Warn = io.Discard
	_, eng := e.coordinator()
	return hooks.Run(context.Background(), &hooks.Env{Cfg: cfg, Context: eng.transcript(e), Stdin: stdin, Stdout: stdout, Stderr: io.Discard},
		"coord-context-guard", nil)
}

// compactBrief is the PreCompact hook: what the summary must keep.
func (e *Env) compactBrief(stdout io.Writer) {
	if e.Front.Name != "" {
		fmt.Fprintf(stdout, "This session coordinates front '%s' of hc-hive. Name the front in the summary: its drones\nand its mail are that front's, the other fronts are not its own.\n\n", e.Front.Name)
	}
	fmt.Fprint(stdout, compactText)
	if more := e.slot(hiveplugin.SlotCompactBrief, ""); more != "" {
		fmt.Fprint(stdout, "\n"+more+"\n")
	}
}

const compactText = `This session coordinates a swarm of agents (hc-hive). Preserve the following in the summary,
even at the cost of detail elsewhere: it is coordination state, and losing it stalls drones.

- Every drone started: its name, what it was told to do, and where its work lives (branch,
  commit, paths it reported).
- Every question a drone asked that has not been answered yet, and every drone waiting on a
  decision. Name them explicitly; a drone nobody answers waits forever.
- Decisions pending from the human, and anything the human explicitly forbade or approved
  (boundaries given to drones, what must not be installed or pushed).
- Reports already collected and their verdicts, in one line each.
- What the human is waiting to hear from the coordinator right now.

Verbose tool output, file listings and full drone reports may be dropped: they are on disk
(<drone dir>/report.md) and in the terminals ('hc read <name>'). Names, obligations and open
questions may not.
`

// maxHookText is how long the text of a hook may get: Claude Code cuts one over 10,000 characters down to a
// preview.
const maxHookText = 9500

// maxShown caps the board's in-flight rows: they are for a glance.
const maxShown = 12

// creedInject is the SessionStart hook for a rebuilt context (compact, resume, clear, fork): a board
// read from disk and the core now, so the state in it is not recollection. The creed is in the system
// prompt; it is printed here when the prompt file does not have it as it is now (a coordinator started by
// an older hc-hive, or rules changed since), and always on a resume: Claude Code and codex go on with the
// instructions the conversation began with, whatever the file says by now.
// A new session gets the board alone, and only beside drones in flight: a coordinator the core
// started again is new, and knows nothing of the swarm under it.
func (e *Env) creedInject(source string, stdout io.Writer) {
	var w strings.Builder
	rules := ""
	pr := func(format string, a ...any) { fmt.Fprintf(&w, format, a...) }
	switch source {
	case "compact", "resume", "clear", "fork":
		pr("=== HC-HIVE: the context of this coordinator was rebuilt (SessionStart: %s) ===\n\n", source)
		if e.Front.Name != "" {
			pr("You coordinate front '%s': its drones, its mail. Other fronts have coordinators of their own.\n\n", e.Front.Name)
		}
		if creed := e.creed(); source != "resume" && strings.Contains(string(mustRead(e.coordPromptPath())), creed) {
			pr("The rules in your system prompt hold as before. ")
		} else {
			rules = "The rules of this session:\n\n" + creed + "\n\n"
			pr("%s", rules)
		}
		pr("The board below was read from %s just now.\n", e.Front.Dir)
	case "startup":
		if _, total := e.inflight(); total == 0 {
			return
		}
		pr("=== HC-HIVE: this coordinator session is new, the swarm of front '%s' is not ===\n\n", e.Front.Label())
		pr("Drones started by an earlier coordinator session (before a restart of the core, or of the\n")
		pr("coordinator) run under you. You remember nothing of them: the board below was read from\n")
		pr("%s just now, each drone's task is its brief.md, and its last word is in your mail.\n", e.Front.Dir)
	default:
		return
	}
	pr("\n--- Board (%s) ---\n", e.Now().Format("2006-01-02 15:04"))
	if n := len(mail.List(e.Front.Mailbox("coord"))); n > 0 {
		pr("Unread coordinator mail: %d letter(s): run 'hc-hive inbox' before answering the human.\n", n)
	} else {
		pr("Unread coordinator mail: none.\n")
	}
	rows, total := e.inflight()
	if total > 0 {
		pr("Drones with a task in flight (brief, no report): %d\n", total)
		for _, r := range rows {
			pr("%s\n", r)
		}
		if total > len(rows) {
			pr("  ... %d more\n", total-len(rows))
		}
	} else {
		pr("Drones with a task in flight: none.\n")
	}
	pr("Live state of every drone: hc ls --label %s=%s\n", LabelFront, e.Front.Label())
	s, eng := e.coordinator()
	if owner := eng.ownerRules(e, s); source != "startup" && len(owner) > 0 {
		pr("\n--- The owner's instructions ---\n")
		pr("Read `%s` in full now, first of all: it outranks everything above.\n", strings.Join(owner, "`, `"))
	}
	text := w.String()
	if rules != "" && utf8.RuneCountInString(text) > maxHookText {
		if path := filepath.Join(e.Front.Dir, "coord-rules.md"); writePrompt(path, rules) == nil {
			text = strings.Replace(text, rules, "The rules of this session are in "+path+": read it in full now, before anything else.\n\n", 1)
		}
	}
	fmt.Fprint(stdout, text)
}

// inflight are the board's rows for the front's drones with a brief and no report, with their
// state from the core.
func (e *Env) inflight() (rows []string, total int) {
	entries, _ := os.ReadDir(e.Front.Drones)
	names := make([]string, 0, len(entries))
	for _, en := range entries {
		names = append(names, en.Name())
	}
	sort.Strings(names)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for _, name := range names {
		dir := e.Front.DroneDir(name)
		bi, err := os.Stat(filepath.Join(dir, "brief.md"))
		if err != nil || regularFile(filepath.Join(dir, "report.md")) {
			continue
		}
		total++
		if len(rows) >= maxShown {
			continue
		}
		state, note := "?", ""
		if s, err := readSession(e.metaPath(name)); err == nil && s.Terminal != "" {
			if t, err := e.Core.Get(ctx, s.Terminal); err == nil {
				switch {
				case !t.Live():
					state, note = "gone", "  <- ended mid-task"
				case t.Status != nil && t.Status.State != "":
					state = t.Status.State
				}
			}
		}
		switch state {
		case "blocked":
			note = "  <- ANSWER THIS ONE FIRST"
		case "idle":
			note = "  <- turn ended without a report"
		}
		rows = append(rows, fmt.Sprintf("  %-16s %-8s brief %d min old%s", name, state, int(e.Now().Sub(bi.ModTime()).Minutes()), note))
	}
	return rows, total
}

func regularFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// markDir leaves hc-hive's marker in its data directory, by which today's hive refuses to act on
// it when an hc-hive session passes it on as HIVE_DIR. Never in a directory of today's hive, which
// a HIVE_DIR exported for today's hive would otherwise make hc-hive's: the shared one, or any
// other that holds a swarm of herdr panes.
func (e *Env) markDir() {
	fi, err := os.Stat(e.Machine.Dir)
	if err != nil || !fi.IsDir() {
		return
	}
	if si, err := os.Stat(e.Shared.Dir); err == nil && os.SameFile(fi, si) {
		return
	}
	if p := filepath.Join(e.Machine.Dir, paths.HCHiveMarker); !regularFile(p) && !e.Machine.HasPanes() {
		os.WriteFile(p, []byte("hc-hive\n"), 0o644)
	}
}
