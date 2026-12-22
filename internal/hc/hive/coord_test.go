package hive

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hive.conf's HIVE_COORD_WARN_TOKENS has never reached Claude Code's guard in a named front; codex's
// and opencode's take it there.
func TestContextGuardInANamedFront(t *testing.T) {
	for _, c := range []struct {
		engine, transcript string
		held               bool
	}{
		{"", `{"type":"assistant","message":{"usage":{"input_tokens":50000,"output_tokens":1}}}`, false},
		{EngineCodex, `{"type":"event_msg","payload":{"type":"token_count","info":{"last_token_usage":{"input_tokens":50000,"output_tokens":1},"model_context_window":258400}}}`, true},
		{EngineOpencode, `{"tokens":50000,"window":200000}`, true},
	} {
		home := t.TempDir()
		dir := filepath.Join(home, DirName)
		os.MkdirAll(dir, 0o777)
		os.WriteFile(filepath.Join(dir, "hive.conf"), []byte("HIVE_COORD_WARN_TOKENS=1000\nHIVE_COORD_GUARD_NOTIFY=0\n"), 0o666)
		env := map[string]string{"HOME": home, "HIVE_COORD_GUARD_NOTIFY": "0"}
		var out, errs strings.Builder
		e, err := Load(func(k string) string { return env[k] }, &out, &errs)
		if err != nil {
			t.Fatal(err)
		}
		if err := e.UseFront("par", true, true); err != nil {
			t.Fatal(err)
		}
		os.MkdirAll(e.Front.Dir, 0o777)
		if err := writeSession(e.coordPath(), &Session{Role: RoleCoord, Engine: c.engine}); err != nil {
			t.Fatal(err)
		}
		transcript := filepath.Join(home, "t.jsonl")
		os.WriteFile(transcript, []byte(c.transcript+"\n"), 0o666)
		e.contextGuard(strings.NewReader(`{"session_id":"S","hook_event_name":"Stop","transcript_path":"`+transcript+`"}`), &out)
		if held := strings.Contains(out.String(), `"block"`); held != c.held {
			t.Errorf("engine %q: held = %v, want %v (%s)", c.engine, held, c.held, out.String())
		}
	}
}
