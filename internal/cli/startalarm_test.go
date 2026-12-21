package cli

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// hive hook coord-start-alarm: a coordinator session started without coord-settings.json (herdr's
// bare `claude --resume <id>` after a reboot) tells the human and the model how to restart it;
// every other session says nothing.
func TestCoordStartAlarm(t *testing.T) {
	rows := []struct {
		name, cwd string // cwd: relative to the swarm directory unless absolute
		env       map[string]string
		want      string // the restart command; "" = silent
	}{
		{name: "bare resume in a front's home", cwd: "coord/web", want: "hive --front web coord-start -- --resume S1"},
		{name: "bare resume in the default home", cwd: "coord", want: "hive --front default coord-start -- --resume S1"},
		{name: "registered pane elsewhere", cwd: "/srv/project", env: map[string]string{"HERDR_PANE_ID": "p0", "FAKE_SESSION_ID": "S1"},
			want: "hive --front default coord-start -- --resume S1"},
		{name: "coord-start environment", cwd: "coord/web",
			env: map[string]string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW": "400000", "HIVE_COORD_WARN_TOKENS": "330000", "HIVE_FRONT": "web"}},
		{name: "drone", cwd: "coord/web", env: map[string]string{"HIVE_DRONE": "d1"}},
		{name: "hc-hive coordinator", cwd: "coord", env: map[string]string{"HC_HIVE_ROLE": "coordinator"}},
		{name: "unrelated session", cwd: "/srv/project"},
		{name: "home of no front", cwd: "coord/nope"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			d := swarm(t)
			for _, k := range []string{"CLAUDE_CODE_AUTO_COMPACT_WINDOW", "HIVE_COORD_WARN_TOKENS", "HIVE_COORD_DIR"} {
				t.Setenv(k, "")
				os.Unsetenv(k)
			}
			for k, v := range r.env {
				t.Setenv(k, v)
			}
			cwd := r.cwd
			if !filepath.IsAbs(cwd) {
				cwd = filepath.Join(d, cwd)
				os.MkdirAll(cwd, 0o755)
			}
			payload := fmt.Sprintf(`{"session_id":"S1","source":"resume","cwd":%q,"hook_event_name":"SessionStart"}`, cwd)
			code, out, errs := runIn(t, payload, "hook", "coord-start-alarm")
			if code != 0 {
				t.Fatalf("exit %d (stderr %q)", code, errs)
			}
			log, _ := os.ReadFile(os.Getenv("FAKE_HERDR_LOG"))
			notified := strings.Contains(string(log), "notify-send ")
			if r.want == "" {
				if out != "" || notified {
					t.Fatalf("a session that is no bare coordinator got an alarm: stdout %q, log %q", out, log)
				}
				return
			}
			var got struct {
				SystemMessage string `json:"systemMessage"`
				Specific      struct {
					Event   string `json:"hookEventName"`
					Context string `json:"additionalContext"`
				} `json:"hookSpecificOutput"`
			}
			if err := json.Unmarshal([]byte(out), &got); err != nil {
				t.Fatalf("stdout is no hook JSON: %v\n%s", err, out)
			}
			if !strings.Contains(got.SystemMessage, r.want) || got.Specific.Event != "SessionStart" ||
				!strings.Contains(got.Specific.Context, r.want) || !strings.Contains(got.Specific.Context, "Begin your next answer") {
				t.Fatalf("want %q for the human and the model, got:\n%s", r.want, out)
			}
			if !notified || !strings.Contains(string(log), r.want) {
				t.Fatalf("no desktop notification naming %q: %q", r.want, log)
			}
		})
	}
}
