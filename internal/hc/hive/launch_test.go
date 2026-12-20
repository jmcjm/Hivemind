package hive

import (
	"slices"
	"testing"
)

func TestResumeArgv(t *testing.T) {
	launch := []string{"claude", "--dangerously-skip-permissions", "--model", "opus", "--settings", "/h/drone-settings.json",
		"--append-system-prompt", "You are drone 'd2'", "--session-id", "S1", "--remote-control", "d2"}
	cases := []struct {
		name      string
		argv      []string
		resumable bool
		want      []string
	}{
		{"fresh session reuses its id", launch, false,
			append(slices.Clone(launch[:8]), "--remote-control", "d2", "--session-id", "S1")},
		{"a transcript exists: --resume, Remote Control kept", launch, true,
			append(slices.Clone(launch[:8]), "--remote-control", "d2", "--resume", "S1")},
		{"a prompt after -- is never sent again", append(slices.Clone(launch), "--", "Read b/brief.md and carry out the task it describes."), true,
			append(slices.Clone(launch[:8]), "--remote-control", "d2", "--resume", "S1")},
		{"older session flags go", []string{"claude", "--resume", "OLD", "--continue", "--fork-session", "--session-id=X", "-r", "--model", "opus"}, true,
			[]string{"claude", "--model", "opus", "--resume", "S1"}},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := ResumeArgv(c.argv, "S1", c.resumable); !slices.Equal(got, c.want) {
				t.Fatalf("got  %q\nwant %q", got, c.want)
			}
		})
	}
}
