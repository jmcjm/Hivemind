package codex

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/jmcjm/Hivemind/internal/brief"
	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/shquote"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// SlotSystemPrompt is the site's codex-only addition to the swarm protocol,
// $HIVE_DIR/text/drone.system_prompt.codex.md, after the slot every drone gets.
const SlotSystemPrompt = brief.SlotSystemPrompt + ".codex"

// ProfileName is the codex profile of a drone: `-p hive-<drone>`. Drone names are unique across
// fronts, so the name holds no front and a move does not orphan the file.
func ProfileName(droneName string) string { return "hive-" + droneName }

// ProfilePath is the profile file of a drone in an account directory.
func ProfilePath(accountDir, droneName string) string {
	return filepath.Join(accountDir, ProfileName(droneName)+".config.toml")
}

// Prepare writes the drone's profile into its account directory (mode 600, atomically). It is
// rewritten on every spawn, revive and move, so the protocol names the drone's current front and
// the owner's rules are read afresh.
func (Engine) Prepare(_ context.Context, s engine.LaunchSpec) error {
	if s.AccountDir == "" {
		return fmt.Errorf("codex drone %s: no account directory", s.Drone)
	}
	if s.HiveBin == "" {
		return fmt.Errorf("codex drone %s: the path of the hive binary is unknown — its hooks could not call hive", s.Drone)
	}
	if strings.ContainsAny(s.Cwd, "\"\n\r") {
		return fmt.Errorf("cwd %q rejected: codex drones are not started in a directory whose name holds a quote or a line break", s.Cwd)
	}
	if s.TmpDir != "" && within(s.AccountDir, filepath.Dir(s.TmpDir)) {
		return fmt.Errorf("codex account directory %s lies under the drones' temp root — codex cannot create its helper binaries there", s.AccountDir)
	}
	if fi, err := os.Stat(s.AccountDir); err != nil || !fi.IsDir() {
		return fmt.Errorf("codex account directory %s does not exist", s.AccountDir)
	}
	p := ProfilePath(s.AccountDir, s.Drone)
	if owned, err := ownProfile(p, s.Drone); err != nil {
		return fmt.Errorf("cannot read %s: %s", p, err)
	} else if !owned {
		return fmt.Errorf("%s exists and was not written by hive for drone %s — move it away or pick another drone name", p, s.Drone)
	}
	if err := tmpfile.Write(p, filepath.Base(p)+".", []byte(Profile(s)), 0o600); err != nil {
		return fmt.Errorf("cannot write %s: %s", p, err)
	}
	return nil
}

// Cleanup removes the drone's profile from its account directory, when hive wrote it for this
// drone: a file of that name the owner keeps, or one another drone's spawn wrote since, stays.
func (Engine) Cleanup(_ context.Context, m *drone.Meta) error {
	dir, err := Engine{}.AccountDir(homeDir(), m.Get("account"))
	if err != nil {
		return nil // the account is gone, and the profile with it
	}
	p := ProfilePath(dir, m.Get("name"))
	if _, err := os.Lstat(p); os.IsNotExist(err) {
		return nil
	}
	if owned, err := ownProfile(p, m.Get("name")); err != nil || !owned {
		return err
	}
	if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// profileHeader is the first line of every profile hive writes, up to the front.
func profileHeader(droneName string) string {
	return "# written by hive for drone " + droneName + " (front "
}

// ownProfile reports whether p may be written or removed for the drone: it does not exist, or it
// is a regular file whose first line is hive's header for this drone.
func ownProfile(p, droneName string) (bool, error) {
	fi, err := os.Lstat(p)
	if os.IsNotExist(err) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	if !fi.Mode().IsRegular() {
		return false, nil
	}
	f, err := os.Open(p)
	if err != nil {
		return false, err
	}
	defer f.Close()
	head := make([]byte, 256)
	n, _ := io.ReadFull(f, head)
	line, _, _ := strings.Cut(string(head[:n]), "\n")
	return strings.HasPrefix(line, profileHeader(droneName)), nil
}

// Profile is the drone's profile file.
//
//   - developer_instructions: the swarm protocol, the codex slot, then the owner's rules and the
//     project's CLAUDE.md files, which codex does not read itself. It is added to codex's own
//     instructions as a developer message (model_instructions_file would replace them).
//   - project_doc_fallback_filenames: a directory without AGENTS.md is still covered by codex's
//     own project-doc walk through its CLAUDE.md.
//   - [projects."<cwd>"] trust_level: no folder-trust dialog in a git repository.
//   - the hooks: SessionStart records the thread id, Stop mails the end of a turn,
//     PermissionRequest a decision, PreToolUse refuses the deny list.
func Profile(s engine.LaunchSpec) string {
	var b strings.Builder
	line := func(f string, a ...any) { fmt.Fprintf(&b, f+"\n", a...) }
	line("%s%s); removed when the drone is killed", profileHeader(s.Drone), s.Front)
	line("developer_instructions = %s", tomlMultiline(Instructions(s)))
	if v, ok := s.Setting("HIVE_CODEX_EFFORT"); ok && v != "" {
		line("model_reasoning_effort = %s", tomlString(v))
	}
	line("project_doc_fallback_filenames = %s", tomlArray([]string{"CLAUDE.md"}))
	line("check_for_update_on_startup = false")
	line("")
	line("[tui]")
	line("notifications = false")
	line("")
	line("[projects.%s]", tomlKey(s.Cwd))
	line(`trust_level = "trusted"`)
	for _, h := range droneHooks(s.HiveBin) {
		line("")
		line("[[hooks.%s]]", h.event)
		line("[[hooks.%s.hooks]]", h.event)
		line(`type = "command"`)
		line("command = %s", tomlString(h.cmd))
		line("timeout = 20")
	}
	return b.String()
}

type hook struct{ event, cmd string }

// droneHooks are the hooks of a drone, calling the hive binary hiveBin.
func droneHooks(hiveBin string) []hook {
	hive := shquote.Quote(hiveBin)
	return []hook{
		{"SessionStart", hive + " hook drone-event session-start --engine codex"},
		{"Stop", hive + " hook drone-event turn --engine codex"},
		{"PermissionRequest", hive + " hook drone-event decision --engine codex"},
		{"PreToolUse", hive + " hook drone-deny --engine codex"},
	}
}

// coordHooks are the hooks of a coordinator (hc-hive): SessionStart records the thread and restates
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

// ServerOverrides are the profile's settings as key=value words for -c: codex's app-server takes
// no profile, and a TUI attached to one does not hand its own on. YOLO mode is among them: a TUI
// that resumes a thread on a server refuses the flag for it. The instructions are not: see
// ThreadSettings.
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

// TUIOverrides are the profile's settings that concern the TUI attached to such a server.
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

// within reports whether p is dir or below it.
func within(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}
