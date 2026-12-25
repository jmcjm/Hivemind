package codex

import (
	"fmt"

	"github.com/jmcjm/Hivemind/internal/engine"
)

// Args are the arguments of the TUI that name the model and the thread:
//
//	[-m <model>] [resume <thread id>]
//
// It refuses what codex would not take: a Claude model, and tools it cannot take away.
func (Engine) Args(s engine.LaunchSpec) ([]string, error) {
	if claudeModel(s.Model) {
		return nil, fmt.Errorf("model '%s' rejected: a Claude model — codex takes a codex model slug (--model or HIVE_CODEX_MODEL; unset = the account's config.toml)", s.Model)
	}
	if err := checkTools(s.DisallowedTools); err != nil {
		return nil, err
	}
	var argv []string
	if s.Model != "" {
		argv = append(argv, "-m", s.Model)
	}
	if s.SessionID != "" {
		argv = append(argv, "resume", s.SessionID)
	}
	return argv, nil
}

// checkTools refuses disallowed tools codex cannot take away. PushNotification has nothing to take
// away (codex's desktop notifications are off in a drone). codex 0.179 offers no switch that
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
