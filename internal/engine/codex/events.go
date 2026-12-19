package codex

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"strings"

	"github.com/jmcjm/Hivemind/internal/engine"
)

// ParseEvent reads codex's hook payloads:
//
//   - turn ← Stop: {session_id, turn_id, transcript_path, stop_hook_active, last_assistant_message}.
//     Tokens is the context size from the rollout, which holds the turn's token count by the time
//     Stop runs. A Stop after one a hook held (stop_hook_active: the context guard had the drone
//     write its handoff) is Continued: the turn is over, and it is reported.
//   - session-start ← SessionStart: {session_id, transcript_path, source}; fires at the first
//     prompt of a new thread and at the start of a resumed one.
//   - decision ← PermissionRequest: {tool_name, tool_input: {description}}; never in YOLO mode.
//   - failed: no codex hook reports a failed turn (Stop does not fire after one); a payload with
//     {message} is read for completeness.
//
// Subagent hooks are separate events hive does not subscribe to.
func (Engine) ParseEvent(k engine.HookKind, stdin io.Reader) (engine.DroneEvent, bool, error) {
	var p struct {
		SessionID      string `json:"session_id"`
		TranscriptPath string `json:"transcript_path"`
		StopHookActive bool   `json:"stop_hook_active"`
		ToolName       string `json:"tool_name"`
		ToolInput      struct {
			Description string `json:"description"`
		} `json:"tool_input"`
		Message string `json:"message"`
	}
	data, err := io.ReadAll(stdin)
	if err != nil {
		return engine.DroneEvent{}, false, err
	}
	if len(strings.TrimSpace(string(data))) > 0 {
		if err := json.Unmarshal(data, &p); err != nil {
			return engine.DroneEvent{}, false, err
		}
	}
	ev := engine.DroneEvent{SessionID: p.SessionID, Transcript: p.TranscriptPath}
	switch k {
	case engine.HookTurn:
		ev.Kind = engine.TurnEnded
		ev.Continued = p.StopHookActive
		if p.TranscriptPath != "" {
			ev.Tokens, _ = RolloutContext(p.TranscriptPath)
		}
	case engine.HookSessionStart:
		ev.Kind = engine.SessionStarted
	case engine.HookDecision:
		ev.Kind = engine.Decision
		ev.Message = p.ToolInput.Description
		if ev.Message == "" {
			ev.Message = p.ToolName
		}
	case engine.HookFailed:
		ev.Kind = engine.TurnFailed
		ev.Message = p.Message
	default:
		return ev, false, fmt.Errorf("unknown hook kind '%s'", k)
	}
	return ev, true, nil
}
