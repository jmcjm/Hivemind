package hooks

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/herdr"
	"github.com/jmcjm/Hivemind/internal/mail"
	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// creed is the coordinator's rules: the skill's coord-creed.md, then the site's
// $HIVE_DIR/text/coord.creed.md (in its place with HIVE_CREED_MODE=replace), then what the plugins
// add to the coord.creed slot.
func (e *Env) creed(ctx context.Context, core []byte, front string) []byte {
	site, _ := os.ReadFile(filepath.Join(e.Cfg.Dir, "text", hiveplugin.SlotCreed+".md"))
	if strings.TrimSpace(string(site)) == "" {
		site = nil
	}
	var parts []string
	if !(e.Cfg.String("HIVE_CREED_MODE", "") == "replace" && site != nil) && len(core) > 0 {
		parts = append(parts, strings.TrimRight(string(core), "\n"))
	}
	if site != nil {
		parts = append(parts, strings.TrimRight(string(site), "\n"))
	}
	parts = append(parts, e.Plugins.Text(ctx, plugin.TextCtx{Slot: hiveplugin.SlotCreed, Front: paths.Label(front)})...)
	if len(parts) == 0 {
		return nil
	}
	return []byte(strings.Join(parts, "\n\n") + "\n")
}

// creedInject is the coordinator's SessionStart hook (coord-creed-inject), for the sources
// compact, resume, clear and fork. Compaction replaces the transcript with a summary written by a
// model that was never told which rules were load-bearing, so the coordinator drops back to
// default behaviour. This prints back the RULES (coord-creed.md, verbatim) and the STATE (the
// board, read from disk now, so it is the one part of the injection that cannot be stale).
//
// Deliberately not on startup: nothing is registered as coordinator that early, and injecting into
// every fresh session on the machine would leak swarm text into unrelated work.
func creedInject(ctx context.Context, e *Env, _ []string) int {
	core, err := os.ReadFile(filepath.Join(e.SkillDir, "coord-creed.md"))
	if err != nil || !regular(filepath.Join(e.SkillDir, "coord-creed.md")) {
		core = nil
	}
	p := readPayload(e.Stdin)
	sid, source, agentType := p.field("session_id"), p.field("source"), p.field("agent_type")
	if agentType != "" { // a subagent is not the coordinator
		return 0
	}
	switch source {
	case "compact", "resume", "clear", "fork": // the matcher filters already
	default:
		return 0
	}
	front, ok := e.coordinatorSession(ctx, sid)
	if !ok {
		return 0
	}
	creed := e.creed(ctx, core, front)
	if len(creed) == 0 {
		return 0
	}
	frontDir := e.frontDir(front)
	b := e.board(ctx, frontDir)

	var w strings.Builder
	pr := func(format string, a ...any) { fmt.Fprintf(&w, format, a...) }
	pr("=== HIVE: coordinator discipline restored (SessionStart: %s) ===\n\n", source)
	if front != defaultFront {
		pr("You coordinate front '%s' — its drones, its mail, its watcher. Other fronts have coordinators of their own.\n\n", front)
	}
	pr("The context you are reading was rebuilt. The rules below did not survive it on their own —\n")
	pr("they are re-stated here because they are the operating discipline of this session, and the\n")
	pr("board under them was read from %s just now, so it is fact rather than recollection.\n\n", frontDir)
	w.Write(creed)
	pr("\n")
	pr("--- Board (%s) ---\n", e.now().Format("2006-01-02 15:04"))
	if b.letters > 0 {
		pr("Unread coordinator mail: %d letter(s) — run 'hive inbox' before answering the user.\n", b.letters)
	} else {
		pr("Unread coordinator mail: none.\n")
	}
	// The listener arms itself (coord-mail-wake, on this very event); the board only says how it
	// stands.
	arm := e.ArmText
	if arm == "" {
		arm = "it arms itself through the coordinator's hooks at the next tool call or turn end"
	}
	if mail.CoordWatched(e.machine().Front(front), e.now()) {
		pr("Mail watcher: listening.\n")
	} else {
		pr("Mail watcher: not listening yet — %s.\n", arm)
	}
	if n := len(b.inflight); n > 0 {
		pr("Drones with a task in flight (brief, no report): %d\n", n)
		for _, l := range b.lines {
			pr("%s\n", l)
		}
		if n > maxShown {
			pr("  ... %d more — see: hive status\n", n-maxShown)
		}
	} else {
		pr("Drones with a task in flight: none.\n")
	}
	pr("Swarm directory: %d drone(s), %d with a report, %d concluded.\n", b.total, b.reported, b.concluded)
	if b.total > 20 {
		pr("That is a crowded graveyard — 'hive prune --dry-run' shows what can go.\n")
	}
	pr("Live pane states for every drone: hive status\n")

	// The user-level CLAUDE.md of the Claude Code config this session runs on (the creed rule that
	// names it): named last, so re-reading it is the first thing the rebuilt session does. Not printed:
	// Claude Code replaces hook output over 10,000 characters with a 2,000-character preview, and a
	// CLAUDE.md of any size would push the creed and the board out with it.
	cfgDir := e.env("CLAUDE_CONFIG_DIR")
	if cfgDir == "" {
		cfgDir = e.Cfg.Home + "/.claude"
	}
	owner := cfgDir + "/CLAUDE.md"
	if regular(owner) {
		if n := ownerRule(creed); n != "" {
			pr("\n--- The owner's instructions (creed rule %s) ---\n", n)
		} else {
			pr("\n--- The owner's instructions ---\n")
		}
		pr("Read `%s` in full now, first of all: it outranks everything above.\n", owner)
	}
	fmt.Fprint(e.Stdout, w.String())
	return 0
}

// ownerRuleStart is the first line of a numbered creed rule: '14. **The owner's …'.
var ownerRuleStart = regexp.MustCompile(`^([0-9]+)\. `)

// ownerRule is the number of the creed rule about the owner's own instructions: the first numbered
// rule whose text names `CLAUDE.md` (in backticks), "" when no rule does. The shipped creed has it as rule 14; a
// site's creed (HIVE_CREED_MODE=replace, or one that adds rules) may number it otherwise or not at all.
func ownerRule(creed []byte) string {
	rule := ""
	for _, l := range strings.Split(string(creed), "\n") {
		if m := ownerRuleStart.FindStringSubmatch(l); m != nil {
			rule = m[1]
		} else if l != "" && l[0] != ' ' && l[0] != '\t' {
			rule = "" // a heading or a paragraph ends the rule
		}
		if rule != "" && strings.Contains(l, "`CLAUDE.md`") {
			return rule
		}
	}
	return ""
}

// maxShown caps the in-flight rows: the injected block has a hard size limit.
const maxShown = 12

type inflight struct {
	name, pane string
	age        int64
}

type board struct {
	total, reported, concluded, letters int
	inflight                            []inflight
	lines                               []string
}

// board reads the front's drones in one pass: herdr is asked only about the drones with a task in
// flight (a brief, no report), at most maxShown of them.
func (e *Env) board(ctx context.Context, frontDir string) board {
	var b board
	drones := filepath.Join(frontDir, "drones")
	entries, _ := os.ReadDir(drones)
	names := make([]string, 0, len(entries))
	for _, en := range entries {
		names = append(names, en.Name())
	}
	sort.Strings(names)
	now := e.now()
	for _, name := range names {
		d := filepath.Join(drones, name)
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			continue
		}
		b.total++
		if exists(filepath.Join(d, ".killed")) {
			b.concluded++
		}
		if exists(filepath.Join(d, "report.md")) {
			b.reported++
			continue
		}
		fi, err := os.Stat(filepath.Join(d, "brief.md"))
		if err != nil {
			continue
		}
		pane := ""
		if m, err := drone.LoadMeta(filepath.Join(d, "meta.json")); err == nil {
			if m.Has("pane_id") {
				pane = m.Get("pane_id")
			}
		}
		secs := now.Sub(fi.ModTime()).Seconds()
		b.inflight = append(b.inflight, inflight{name, pane, int64(math.Floor(secs / 60))})
	}
	b.letters = countJSON(filepath.Join(frontDir, "mail", "coord"))

	_, herdrErr := exec.LookPath("herdr")
	for i, f := range b.inflight {
		if i >= maxShown {
			break
		}
		st := "?"
		if f.pane != "" && herdrErr == nil {
			cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			st = herdr.Status(cctx, e.Herdr, f.pane)
			cancel()
		}
		note := ""
		switch st {
		case "blocked":
			note = "  <- ANSWER THIS ONE FIRST"
		case "dead":
			note = "  <- died mid-task: hive revive"
		case "idle":
			note = "  <- turn ended without a report"
		}
		b.lines = append(b.lines, fmt.Sprintf("  %s %s brief %d min old%s", padBytes(f.name, 16), padBytes(st, 8), f.age, note))
	}
	return b
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// countJSON is `find <dir> -maxdepth 1 -name '*.json' | wc -l`: every entry whose name ends in
// .json, hidden ones included.
func countJSON(dir string) int {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0
	}
	n := 0
	for _, en := range entries {
		if strings.HasSuffix(en.Name(), ".json") {
			n++
		}
	}
	return n
}

// padBytes is printf's %-Ns: s padded with spaces to n bytes.
func padBytes(s string, n int) string {
	if len(s) >= n {
		return s
	}
	return s + strings.Repeat(" ", n-len(s))
}
