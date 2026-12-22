package hive

import (
	"slices"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
)

func TestResumeArgv(t *testing.T) {
	launch := []string{"claude", "--dangerously-skip-permissions", "--model", "opus", "--settings", "/h/drone-settings.json",
		"--append-system-prompt-file", "/h/drones/d2/prompt.md", "--session-id", "S1", "--remote-control", "d2"}
	const brief = "Read b/brief.md and carry out the task it describes."
	cases := []struct {
		name      string
		argv      []string
		prompt    string
		resumable bool
		want      []string
	}{
		{"fresh session reuses its id", launch, "", false,
			append(slices.Clone(launch[:8]), "--remote-control", "d2", "--session-id", "S1")},
		{"a transcript exists: --resume, Remote Control kept", launch, brief, true,
			append(slices.Clone(launch[:8]), "--remote-control", "d2", "--resume", "S1")},
		{"no transcript yet: the brief that never arrived is sent", launch, brief, false,
			append(slices.Clone(launch[:8]), "--remote-control", "d2", "--session-id", "S1", "--", brief)},
		{"a prompt after -- is never sent again", append(slices.Clone(launch), "--", brief), "", true,
			append(slices.Clone(launch[:8]), "--remote-control", "d2", "--resume", "S1")},
		{"the account prefix stays", append([]string{"env", "-u", "CLAUDE_CONFIG_DIR"}, launch...), "", true,
			append(append([]string{"env", "-u", "CLAUDE_CONFIG_DIR"}, launch[:8]...), "--remote-control", "d2", "--resume", "S1")},
		{"older session flags go", []string{"claude", "--resume", "OLD", "--continue", "--fork-session", "--session-id=X", "-r", "--model", "opus"}, "", true,
			[]string{"claude", "--model", "opus", "--resume", "S1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ResumeArgv(c.argv, "S1", c.prompt, c.resumable); !slices.Equal(got, c.want) {
				t.Fatalf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}

// 18446744074 seconds wrap to a third of a second as a Duration, which is no limit at all.
func TestReviveAgainOverflow(t *testing.T) {
	cfg, err := config.LoadEnv(func(k string) (string, bool) {
		return "18446744074", k == "HIVE_REVIVE_AGAIN"
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := (&Env{Cfg: cfg}).reviveAgain(); got != 10*time.Minute {
		t.Fatalf("got %s, want 10m0s", got)
	}
}
