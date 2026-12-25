// Package codex is what a codex agent is run with: the settings, instructions and hooks of its app-server and
// TUI, the deny list, its accounts and their limits. The user's config.toml is never written.
package codex

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/jmcjm/Hivemind/internal/accounts"
	"github.com/jmcjm/Hivemind/internal/engine"
)

// Engine is codex.
type Engine struct{}

func init() { engine.Register(Engine{}) }

var _ engine.Engine = Engine{}

func (Engine) Name() string { return "codex" }

// The versions the engine was verified on: the profile hooks, --dangerously-bypass-hook-trust,
// the hook payloads and the screens. codex releases often; a newer minor is refused until it has
// been checked (tests/hc-hive/codex.sh, with the codex that fetch.sh there pins), unless
// HIVE_CODEX_VERSION_OK=1.
var (
	MinVersion = [3]int{0, 179, 0}
	MaxMinor   = [2]int{0, 179}
)

var versionRE = regexp.MustCompile(`(\d+)\.(\d+)\.(\d+)`)

// hookTrustFlag tells a codex whose hooks can run without its persisted trust, as a drone's do.
const hookTrustFlag = "--dangerously-bypass-hook-trust"

// Check needs codex on PATH, in a verified version, with the hook-trust flag.
func (Engine) Check(ctx context.Context) error {
	bin, err := exec.LookPath("codex")
	if err != nil {
		return errors.New("codex is not on PATH — a codex drone cannot start")
	}
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return fmt.Errorf("codex --version failed (%s) — cannot tell whether it can run a drone", err)
	}
	m := versionRE.FindStringSubmatch(string(out))
	if m == nil {
		return fmt.Errorf("codex --version printed no version: %q", strings.TrimSpace(string(out)))
	}
	var v [3]int
	for i := range v {
		v[i], _ = strconv.Atoi(m[i+1])
	}
	if cmp(v[:], MinVersion[:]) < 0 {
		return fmt.Errorf("codex %s is too old for a drone — %d.%d.%d or newer is needed", m[0], MinVersion[0], MinVersion[1], MinVersion[2])
	}
	if cmp(v[:2], MaxMinor[:]) > 0 && os.Getenv("HIVE_CODEX_VERSION_OK") != "1" {
		return fmt.Errorf("codex %s is newer than the versions hc-hive was verified on (up to %d.%d.x) — HIVE_CODEX_VERSION_OK=1 in the environment starts it all the same", m[0], MaxMinor[0], MaxMinor[1])
	}
	help, err := exec.CommandContext(ctx, bin, "--help").Output()
	if err != nil || !strings.Contains(string(help), hookTrustFlag) {
		return fmt.Errorf("codex %s has no %s — its hooks would be skipped and the coordinator would hear nothing", m[0], hookTrustFlag)
	}
	return nil
}

func cmp(a, b []int) int {
	for i := range a {
		if a[i] != b[i] {
			if a[i] < b[i] {
				return -1
			}
			return 1
		}
	}
	return 0
}

// Warnings name the owner's rules a drone would start without (HIVE_CODEX_RULES).
func (Engine) Warnings(s engine.LaunchSpec) []string {
	return engine.RuleWarnings(s, "HIVE_CODEX_RULES")
}

var uuidRE = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// claudeModel is a model name only Claude Code takes.
func claudeModel(m string) bool {
	switch m {
	case "opus", "sonnet", "haiku", "opusplan", "default":
		return true
	}
	return strings.HasPrefix(m, "claude-") || strings.HasPrefix(m, "claude/")
}

// AccountDir is the account's CODEX_HOME: the dir= that accounts.conf gives a codex account of
// that name, else ~/.codex for the default account and ~/.codex-<name> for a named one, which
// must exist and hold the login.
func (Engine) AccountDir(home, account string) (string, error) {
	if account != "" && !accounts.IsDefault(account) && !accountRE.MatchString(account) {
		return "", fmt.Errorf("account '%s' rejected: [a-z0-9][a-z0-9_-]{0,31}", account)
	}
	d, listed := accounts.ListedCodexDir(label(account))
	if !listed && accounts.IsDefault(account) {
		return filepath.Join(home, ".codex"), nil
	}
	if !listed {
		d = filepath.Join(home, ".codex-"+account)
	}
	if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("codex account '%s': no directory %s — create it with: CODEX_HOME=%s codex login", account, d, d)
	}
	return d, nil
}

var accountRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// CheckAccount refuses an account codex is logged out of. A logged-out codex opens on its
// sign-in menu, which herdr reports as idle: the brief would be typed into the menu.
func (Engine) CheckAccount(ctx context.Context, account, dir string) error {
	cmd := exec.CommandContext(ctx, "codex", "login", "status")
	cmd.Env = append(withoutEnv(os.Environ(), "CODEX_HOME"), "CODEX_HOME="+dir)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("codex account '%s' is logged out (%s) — log in: CODEX_HOME=%s codex login",
			label(account), strings.TrimSpace(string(out)), dir)
	}
	return nil
}

func label(account string) string {
	if account == "" {
		return "default"
	}
	return account
}

func withoutEnv(env []string, key string) []string {
	var out []string
	for _, kv := range env {
		if !strings.HasPrefix(kv, key+"=") {
			out = append(out, kv)
		}
	}
	return out
}
