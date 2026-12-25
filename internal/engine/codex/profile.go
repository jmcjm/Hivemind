package codex

import (
	"fmt"
	"os"
	"strings"

	"github.com/jmcjm/Hivemind/internal/brief"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/shquote"
)

// SlotSystemPrompt is the site's codex-only addition to the swarm protocol,
// $HIVE_DIR/text/drone.system_prompt.codex.md, after the slot every drone gets.
const SlotSystemPrompt = brief.SlotSystemPrompt + ".codex"

type hook struct{ event, cmd string }

// droneHooks are the hooks of a drone, calling the program hiveBin: SessionStart records the thread id, Stop
// mails the end of a turn, PermissionRequest a decision, PreToolUse refuses the deny list.
func droneHooks(hiveBin string) []hook {
	hive := shquote.Quote(hiveBin)
	return []hook{
		{"SessionStart", hive + " hook drone-event session-start --engine codex"},
		{"Stop", hive + " hook drone-event turn --engine codex"},
		{"PermissionRequest", hive + " hook drone-event decision --engine codex"},
		{"PreToolUse", hive + " hook drone-deny --engine codex"},
	}
}

// coordHooks are the hooks of a coordinator: SessionStart records the thread and restates
// the rules and the board, UserPromptSubmit adds the owner's reminder line, Stop has the state saved
// before a compaction. Nothing is denied.
func coordHooks(hiveBin string) []hook {
	hive := shquote.Quote(hiveBin)
	return []hook{
		{"SessionStart", hive + " hook coord-session"},
		{"UserPromptSubmit", hive + " hook coord-prompt"},
		{"Stop", hive + " hook coord-guard"},
	}
}

// ServerOverrides are an agent's settings as key=value words for -c: codex's app-server takes no profile
// file, and a TUI attached to one does not hand its own on. YOLO mode is among them: a TUI that resumes a
// thread on a server refuses the flag for it. The instructions are not: see ThreadSettings. A directory
// without AGENTS.md is covered by codex's own project-doc walk through its CLAUDE.md, and the cwd is trusted, so
// no dialog asks.
func ServerOverrides(s engine.LaunchSpec) []string {
	out := []string{
		`approval_policy="never"`,
		`sandbox_mode="danger-full-access"`,
		"project_doc_fallback_filenames=" + tomlArray([]string{"CLAUDE.md"}),
		trustOverride(s.Cwd),
	}
	if v, ok := s.Setting("HIVE_CODEX_EFFORT"); ok && v != "" {
		out = append(out, "model_reasoning_effort="+tomlString(v))
	}
	hooks := droneHooks(s.HiveBin)
	if s.Coordinator {
		hooks = coordHooks(s.HiveBin)
	}
	for _, h := range hooks {
		out = append(out, fmt.Sprintf(`hooks.%s=[{hooks=[{type="command",command=%s,timeout=20}]}]`, h.event, tomlString(h.cmd)))
	}
	return out
}

// TUIOverrides are the settings that concern the TUI attached to such a server.
func TUIOverrides(s engine.LaunchSpec) []string {
	if s.Coordinator { // a person sits at it: the notifications are as their config has them
		return []string{"check_for_update_on_startup=false", trustOverride(s.Cwd)}
	}
	return []string{"check_for_update_on_startup=false", "tui.notifications=false", trustOverride(s.Cwd)}
}

func trustOverride(cwd string) string {
	return "projects={" + tomlString(cwd) + `={trust_level="trusted"}}`
}

// Instructions are the agent's developer instructions: what Claude Code gets as its appended
// system prompt and its CLAUDE.md files.
func Instructions(s engine.LaunchSpec) string {
	out, who := s.SystemPrompt, "drones do"
	if s.Coordinator {
		who = "does"
	} else if extra, ok := brief.Slot(s.HiveDir, SlotSystemPrompt); ok {
		out += "\n\n" + extra
	}
	for _, f := range engine.RuleFiles(s, "HIVE_CODEX_RULES") {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		out += "\n\nContents of " + f + " (instructions you follow, as Claude Code " + who + "):\n\n" +
			strings.TrimRight(string(data), "\n")
	}
	return out
}
