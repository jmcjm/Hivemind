package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// A codex drone on the codex accounts of accounts.conf.

func TestCodexAccountPick(t *testing.T) {
	d := swarm(t)
	fakeCodex(t, true)
	home := os.Getenv("HOME")
	reset := time.Now().Add(72 * time.Hour).Unix()
	cx := codexHome(t, filepath.Join(home, "homes/cx"), "owner@example.com", rateLimits(22, reset, -1, ""), "")
	codexHome(t, filepath.Join(home, ".codex-full"), "f@example.com", rateLimits(100, reset, -1, ""), "")
	// A Claude Code account with room, measured a moment ago: it never takes a codex drone, and a
	// codex account never takes a Claude Code drone.
	os.MkdirAll(filepath.Join(home, ".claude-work"), 0o700)
	os.WriteFile(filepath.Join(home, ".claude-work/.credentials.json"), []byte("{}"), 0o600)
	os.WriteFile(filepath.Join(home, ".claude-work/.claude.json"), []byte(`{"hasCompletedOnboarding": true}`), 0o600)
	now := time.Now().Unix()
	os.WriteFile(filepath.Join(d, "usage-cache.json"), []byte(fmt.Sprintf(`{"accounts": {"work": {"session_pct": null,
 "session_reset": null, "session_reset_text": null, "week_pct": 5, "week_reset": %d, "week_reset_text": null, "measured_at": %d}}}`, reset, now)), 0o644)
	os.WriteFile(filepath.Join(d, "accounts.conf"), []byte(`max_age = 30
account full engine=codex prio=1
account cx engine=codex prio=2 dir=~/homes/cx
account work prio=3
`), 0o644)

	code, out, errs := run(t, "accounts", "--pick")
	if code != 0 || !strings.HasPrefix(out, "work — ") {
		t.Fatalf("Claude Code pick: exit %d\n%s%s", code, out, errs)
	}

	cwd := t.TempDir()
	code, out, errs = run(t, "spawn", "kappa", "--engine", "codex", "--model", "gpt-6.3-astra", "--cwd", cwd)
	if code != 0 || !strings.Contains(out, "spawn: account cx — ") {
		t.Fatalf("codex spawn picks cx: exit %d\n%s%s", code, out, errs)
	}
	starts := callsOf(t, "agent", "start", "kappa")
	if len(starts) != 1 {
		t.Fatalf("agent start: %q", starts)
	}
	envOf := func(name string) []string {
		var env []string
		for _, c := range append(callsOf(t, "tab", "create"), callsOf(t, "workspace", "create")...) {
			for i, a := range c {
				if a == "--env" && i+1 < len(c) {
					env = append(env, c[i+1])
				}
			}
		}
		return env
	}
	if env := envOf("kappa"); !slices.Contains(env, "CODEX_HOME="+cx) {
		t.Errorf("the drone's CODEX_HOME is cx's dir=: %q", env)
	}
	meta := mustMeta(t, filepath.Join(d, "drones/kappa/meta.json"))
	if meta.Get("account") != "cx" {
		t.Errorf("meta account: %q", meta.Get("account"))
	}
	profile := filepath.Join(cx, "hive-kappa.config.toml")
	if _, err := os.Stat(profile); err != nil {
		t.Errorf("the profile goes into cx's dir=: %s", err)
	}

	// A named account without room is refused; --force starts it anyway.
	code, _, errs = run(t, "spawn", "lambda", "--engine", "codex", "--model", "gpt-6.3-astra", "--cwd", cwd, "--account", "full")
	if code == 0 || !strings.Contains(errs, "account full has no room (UNAVAILABLE: week 100%)") {
		t.Errorf("spawn on a full codex account: exit %d\n%s", code, errs)
	}
	// A name accounts.conf lists for Claude Code is not a codex account: a codex drone named so
	// runs on ~/.codex-<name>, as without accounts.conf.
	codexAccount(t, "work")
	code, out, errs = run(t, "spawn", "lambda", "--engine", "codex", "--model", "gpt-6.3-astra", "--cwd", cwd, "--account", "work")
	if code != 0 {
		t.Errorf("spawn of a codex drone named like a Claude Code account: exit %d\n%s%s", code, out, errs)
	} else if env := envOf("lambda"); !slices.Contains(env, "CODEX_HOME="+filepath.Join(home, ".codex-work")) {
		t.Errorf("lambda's CODEX_HOME: %q", env)
	}

	// revive resumes in the same dir=, and refuses a move; kill removes the profile from there.
	codexRollout(t, cx)
	meta.Set("session_id", codexSID)
	os.WriteFile(filepath.Join(d, "drones/kappa/meta.json"), meta.Python(), 0o644)
	code, _, errs = run(t, "revive", "kappa", "--account", "full")
	if code == 0 || !strings.Contains(errs, "no account move on revive") {
		t.Errorf("revive --account full: exit %d\n%s", code, errs)
	}
	code, out, errs = run(t, "revive", "kappa")
	if code != 0 {
		t.Fatalf("revive: exit %d\n%s%s", code, out, errs)
	}
	starts = callsOf(t, "agent", "start", "kappa")
	if last := starts[len(starts)-1]; !slices.Contains(last, "resume") || last[len(last)-1] != codexSID {
		t.Errorf("revive resumes the thread: %q", last)
	}
	if code, out, errs = run(t, "kill", "kappa"); code != 0 {
		t.Fatalf("kill: exit %d\n%s%s", code, out, errs)
	}
	if _, err := os.Stat(profile); !os.IsNotExist(err) {
		t.Errorf("kill leaves the profile in cx's dir=: %v", err)
	}
}

// A config with Claude Code accounts only means what it meant before: a codex drone named after
// one of them runs on the codex account of that name, unchecked.
func TestCodexSpawnClaudeOnlyConf(t *testing.T) {
	d := swarm(t)
	fakeCodex(t, true)
	codexAccount(t, "alt")
	os.WriteFile(filepath.Join(d, "accounts.conf"), []byte("account alt prio=1\naccount default prio=2\n"), 0o644)
	for i, acc := range []string{"default", "alt"} {
		name := fmt.Sprintf("kappa%d", i)
		code, out, errs := run(t, "spawn", name, "--engine", "codex", "--model", "gpt-6.3-astra", "--cwd", t.TempDir(), "--account", acc)
		if code != 0 || strings.Contains(out, "spawn: account ") {
			t.Errorf("spawn --account %s: exit %d\n%s%s", acc, code, out, errs)
		}
	}
}
