package codex

import (
	"fmt"

	"github.com/jmcjm/Hivemind/internal/engine"
)

// Launch is the codex argv after `herdr agent start … --` (herdr puts the binary in front) and the
// pane's environment:
//
//	--dangerously-bypass-approvals-and-sandbox --dangerously-bypass-hook-trust -p hive-<drone>
//	[-m <model>] [resume <thread id>]
//
// YOLO mode is the counterpart of claude's --dangerously-skip-permissions. CODEX_HOME is set for a
// named account only; the default account is codex's own ~/.codex.
func (Engine) Launch(s engine.LaunchSpec) (engine.Launch, error) {
	if claudeModel(s.Model) {
		return engine.Launch{}, fmt.Errorf("model '%s' rejected: a Claude model — codex takes a codex model slug (--model or HIVE_CODEX_MODEL; unset = the account's config.toml)", s.Model)
	}
	if err := checkTools(s.DisallowedTools); err != nil {
		return engine.Launch{}, err
	}
	argv := []string{"--dangerously-bypass-approvals-and-sandbox", HookTrustFlag, "-p", ProfileName(s.Drone)}
	if s.Model != "" {
		argv = append(argv, "-m", s.Model)
	}
	if s.Resume && s.SessionID != "" {
		argv = append(argv, "resume", s.SessionID)
	}
	env := map[string]string{
		"HIVE_DRONE": s.Drone,
		"HIVE_DIR":   s.HiveDir,
		"HIVE_FRONT": s.Front,
	}
	if s.CoordPane != "" {
		env["HIVE_COORD_PANE"] = s.CoordPane
	}
	if s.Account != "" && s.Account != "default" {
		env["CODEX_HOME"] = s.AccountDir
	}
	if s.TmpDir != "" {
		env["TMPDIR"] = s.TmpDir
	}
	return engine.Launch{Argv: argv, Env: env}, nil
}

// checkTools refuses disallowed tools codex cannot take away. PushNotification has nothing to take
// away (the profile turns codex's desktop notifications off). codex 0.179 offers no switch that
// removes its subagent tools ([features] multi_agent = false leaves spawn_agent in place), so
// Agent and Task are refused rather than silently kept.
func checkTools(tools []string) error {
	for _, t := range tools {
		if t == "PushNotification" {
			continue
		}
		return fmt.Errorf("HIVE_DRONE_DISALLOWED_TOOLS: codex cannot take '%s' away — codex drones honour only PushNotification", t)
	}
	return nil
}
