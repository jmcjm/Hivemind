package hooks

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/herdr"
)

// Review Focus 5: a payload over 128 KiB (MAX_ARG_STRLEN) is read from stdin whole, and an event
// fired for a subagent (agent_id or agent_type) leaves every hook silent. Each row runs once with
// the big payload as the session's own event (the hook acts) and once as a subagent's (it does not).
func TestBigPayloadAndSubagents(t *testing.T) {
	big := strings.Repeat("x", 200<<10)
	rows := []struct {
		hook, args string
		env        map[string]string
		fields     string // extra payload members
		want       string // in stdout when the hook acts
		wantCode   int
	}{
		{hook: "coord-mail-check", want: `"decision": "block"`},
		{hook: "coord-context-guard", fields: `"transcript_path":"%TR%",`, want: "Context ~400k"},
		{hook: "coord-creed-inject", fields: `"source":"compact",`, want: "=== HIVE: coordinator discipline restored (SessionStart: compact) ==="},
		{hook: "coord-compact-brief", want: "Preserve the following in the summary"},
		{hook: "coord-prompt-reminder", want: `"additionalContext": "Mind the style."`},
		{hook: "drone-ping", args: "done", env: map[string]string{"HIVE_DRONE": "d1"}, fields: `"transcript_path":"%TR%",`, want: "Context limit 300k"},
	}
	for _, r := range rows {
		for _, sub := range []string{"", `"agent_id":"a1","agent_type":"Explore",`} {
			name := r.hook
			if sub != "" {
				name += "/subagent"
			}
			t.Run(name, func(t *testing.T) {
				dir := t.TempDir()
				hive, skill, home := filepath.Join(dir, "hive"), filepath.Join(dir, "skill"), filepath.Join(dir, "home")
				tr := filepath.Join(dir, "transcript.jsonl")
				write(t, filepath.Join(hive, "coord.pane"), "w1:p1\n")
				// herdr is on PATH and says session S1 owns the coordinator's pane.
				write(t, filepath.Join(dir, "bin", "herdr"), "#!/bin/sh\nexit 1\n")
				os.Chmod(filepath.Join(dir, "bin", "herdr"), 0o755)
				t.Setenv("PATH", filepath.Join(dir, "bin"))
				write(t, filepath.Join(hive, "mail", "coord", "1-kafka.json"), `{"from":"kafka","kind":"msg","subject":"q","body":"b"}`)
				write(t, filepath.Join(hive, "coord", "prompt-reminder.txt"), "Mind the style.\n")
				write(t, filepath.Join(hive, "drones", "d1", "brief.md"), "# task\n")
				write(t, filepath.Join(skill, "coord-creed.md"), "the creed\n")
				write(t, tr, `{"type":"assistant","message":{"usage":{"input_tokens":400000}}}`+"\n")
				env := map[string]string{"HOME": home, "HIVE_DIR": hive, "HIVE_COORD_GUARD_NOTIFY": "0", "HIVE_DRONE_WARN_TOKENS": "300000", "PATH": ""}
				for k, v := range r.env {
					env[k] = v
				}
				cfg, err := config.LoadEnv(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
				if err != nil {
					t.Fatal(err)
				}
				payload := fmt.Sprintf(`{"session_id":"S1",%s%s"last_assistant_message":"%s"}`,
					strings.ReplaceAll(r.fields, "%TR%", tr), sub, big)
				var out, errb bytes.Buffer
				e := &Env{Cfg: cfg, Herdr: paneOwner{sids: map[string]string{"w1:p1": "S1"}}, SkillDir: skill, Stdin: strings.NewReader(payload), Stdout: &out, Stderr: &errb}
				var args []string
				if r.args != "" {
					args = []string{r.args}
				}
				code := Run(context.Background(), e, r.hook, args)
				if code != r.wantCode {
					t.Fatalf("exit %d, want %d (stderr %q)", code, r.wantCode, errb.String())
				}
				if sub != "" {
					if out.Len() != 0 || errb.Len() != 0 {
						t.Fatalf("a subagent's event made the hook speak: %q %q", out.String(), errb.String())
					}
					if _, err := os.Stat(filepath.Join(hive, ".watch-coord.pid")); err == nil {
						t.Fatal("a subagent's event armed a listener")
					}
					return
				}
				if !strings.Contains(out.String(), r.want) {
					t.Fatalf("stdout lacks %q:\n%s", r.want, out.String())
				}
			})
		}
	}
}

// paneOwner is a herdr whose `pane get` reports the session of each pane it knows. Any other call
// panics (the embedded Client is nil): these hooks make none.
type paneOwner struct {
	herdr.Client
	sids map[string]string
}

func (o paneOwner) PaneGet(_ context.Context, pane string) (herdr.Pane, error) {
	sid, ok := o.sids[pane]
	if !ok {
		return herdr.Pane{}, errors.New("pane not found")
	}
	return herdr.Pane{PaneID: pane, AgentStatus: "idle", AgentSession: &herdr.AgentSession{Kind: "id", Value: sid}}, nil
}

func write(t *testing.T, p, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

// The order to re-read the owner's CLAUDE.md names the creed rule that is about it, as the creed in
// force numbers it: the shipped one, a site's own (HIVE_CREED_MODE=replace), or none.
func TestCreedInjectNamesTheOwnersRule(t *testing.T) {
	shipped := "1. **Mail first.**\n\n14. **The owner's own instructions outrank this creed.** Their user-level `CLAUDE.md`\n    sets the voice.\n"
	rows := []struct {
		name, site, mode, want string
	}{
		{name: "shipped", want: "--- The owner's instructions (creed rule 14) ---"},
		{name: "site renumbers", mode: "replace", site: "1. **Mail first.**\n2. **Answer drones.**\n9. **The owner's rules win.** Their\n   `CLAUDE.md` outranks this.\n", want: "--- The owner's instructions (creed rule 9) ---"},
		{name: "site has no such rule", mode: "replace", site: "1. **Mail first.**\n\nThe owner's `CLAUDE.md` is mentioned in prose only.\n", want: "--- The owner's instructions ---\n"},
		{name: "site appends", site: "15. **Decisions go on the list.**\n", want: "--- The owner's instructions (creed rule 14) ---"},
	}
	for _, r := range rows {
		t.Run(r.name, func(t *testing.T) {
			dir := t.TempDir()
			hive, skill, claude := filepath.Join(dir, "hive"), filepath.Join(dir, "skill"), filepath.Join(dir, "claude")
			write(t, filepath.Join(hive, "coord.pane"), "w1:p1\n")
			write(t, filepath.Join(skill, "coord-creed.md"), shipped)
			write(t, filepath.Join(claude, "CLAUDE.md"), "owner\n")
			// herdr is on PATH (the herdr stand-in answers for it): without one the hook takes no
			// session for the coordinator's, as on a runner with no herdr installed.
			write(t, filepath.Join(dir, "bin", "herdr"), "#!/bin/sh\nexit 1\n")
			os.Chmod(filepath.Join(dir, "bin", "herdr"), 0o755)
			t.Setenv("PATH", filepath.Join(dir, "bin"))
			if r.site != "" {
				write(t, filepath.Join(hive, "text", "coord.creed.md"), r.site)
			}
			env := map[string]string{"HOME": dir, "HIVE_DIR": hive, "CLAUDE_CONFIG_DIR": claude, "HIVE_CREED_MODE": r.mode, "PATH": ""}
			cfg, err := config.LoadEnv(func(k string) (string, bool) { v, ok := env[k]; return v, ok })
			if err != nil {
				t.Fatal(err)
			}
			var out, errb bytes.Buffer
			e := &Env{Cfg: cfg, Herdr: paneOwner{sids: map[string]string{"w1:p1": "S1"}}, SkillDir: skill,
				Stdin: strings.NewReader(`{"session_id":"S1","source":"compact"}`), Stdout: &out, Stderr: &errb}
			if code := Run(context.Background(), e, "coord-creed-inject", nil); code != 0 {
				t.Fatalf("exit %d (stderr %q)", code, errb.String())
			}
			if !strings.Contains(out.String(), r.want) {
				t.Fatalf("want %q in:\n%s", r.want, out.String())
			}
		})
	}
}
