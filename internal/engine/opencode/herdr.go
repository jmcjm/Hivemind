package opencode

import (
	"context"
	"encoding/json/jsontext"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/engine"
	"github.com/jmcjm/Hivemind/internal/lock"
)

// HerdrDir is hive's copy of herdr's opencode integration, under HIVE_DIR. It is a HOME of its
// own for `herdr integration install opencode`, so the integration lands there and not in the
// user's ~/.config/opencode.
const HerdrDir = "engines/opencode/herdr"

// tuiPlugin is the integration's TUI plugin in an opencode config directory: a directory whose
// tui entry opencode 2.x resolves.
const tuiPlugin = "herdr-opencode"

// TUIPlugin is the staged TUI plugin a drone's opencode loads.
func TUIPlugin(hiveDir string) string {
	return filepath.Join(hiveDir, HerdrDir, ".config", "opencode", tuiPlugin)
}

// globalTUI reports whether the user installed herdr's opencode integration themselves: their
// opencode then loads the TUI plugin already, and a second copy would report every state twice.
func globalTUI(home string) bool {
	dir := os.Getenv("XDG_CONFIG_HOME")
	if dir == "" {
		if home == "" {
			return false
		}
		dir = filepath.Join(home, ".config")
	}
	return isFile(filepath.Join(dir, "opencode", tuiPlugin, "tui.js"))
}

func isFile(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.Mode().IsRegular()
}

// herdrVersion is `herdr --version`'s output, "" when herdr cannot say.
func herdrVersion(ctx context.Context) string {
	out, err := exec.CommandContext(ctx, "herdr", "--version").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

// stageTUI makes sure hive's copy of herdr's opencode TUI plugin is there and comes from the
// herdr installed now. With it herdr hears from the drone's opencode itself: the root session id
// and its state, done included; without it herdr reads idle, working and blocked off the screen.
// A copy from another herdr version is replaced. The copy is built aside and renamed into place
// under a lock, so a drone starting meanwhile never loads half of it.
func stageTUI(ctx context.Context, hiveDir string) error {
	root := filepath.Join(hiveDir, HerdrDir)
	parent := filepath.Dir(root)
	if err := os.MkdirAll(parent, 0o777); err != nil {
		return err
	}
	unlock, err := lock.Flock(root+".lock", 30*time.Second)
	if err != nil {
		return err
	}
	defer unlock()
	version := herdrVersion(ctx)
	stamp := filepath.Join(root, ".herdr-version")
	if isFile(filepath.Join(TUIPlugin(hiveDir), "tui.js")) {
		if old, err := os.ReadFile(stamp); version == "" || (err == nil && strings.TrimSpace(string(old)) == version) {
			return nil
		}
	}
	tmp, err := os.MkdirTemp(parent, "herdr.new-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	if err := os.MkdirAll(filepath.Join(tmp, ".config", "opencode"), 0o777); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, "herdr", "integration", "install", "opencode")
	cmd.Env = append(withoutKeys(os.Environ(), "HOME", "XDG_CONFIG_HOME"), "HOME="+tmp)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("herdr integration install opencode: %s", strings.TrimSpace(string(out)))
	}
	if !isFile(filepath.Join(tmp, ".config", "opencode", tuiPlugin, "tui.js")) {
		return fmt.Errorf("herdr integration install opencode left no %s/tui.js", tuiPlugin)
	}
	if err := os.WriteFile(filepath.Join(tmp, ".herdr-version"), []byte(version+"\n"), 0o644); err != nil {
		return err
	}
	old := ""
	if _, err := os.Stat(root); err == nil {
		if old, err = os.MkdirTemp(parent, "herdr.old-"); err != nil {
			return err
		}
		os.Remove(old)
		if err := os.Rename(root, old); err != nil {
			return err
		}
		defer os.RemoveAll(old)
	}
	return os.Rename(tmp, root)
}

func withoutKeys(env []string, keys ...string) []string {
	var out []string
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		if !contains(keys, k) {
			out = append(out, kv)
		}
	}
	return out
}

// cliConfig is OPENCODE_CLI_CONFIG_CONTENT: the TUI config opencode layers over the user's
// cli.json, here only the staged TUI plugin. "" when the drone needs none (the user's own
// integration loads it) or hive has no copy to give.
func cliConfig(s engine.LaunchSpec) string {
	p := TUIPlugin(s.HiveDir)
	if globalTUI(s.Home) || !isFile(filepath.Join(p, "tui.js")) {
		return ""
	}
	v, err := jsontext.AppendQuote(nil, p)
	if err != nil {
		return ""
	}
	return `{"plugins":[` + string(v) + `]}`
}

// Warnings are what a drone starts without. Without herdr's TUI plugin, hive status still shows
// idle, working and blocked (herdr reads them off the screen), but never done, and herdr does not
// learn the drone's session id.
//
// An opencode newer than the line hive was verified on is said too.
func (Engine) Warnings(s engine.LaunchSpec) []string {
	var out []string
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if w := newerWarning(ctx); w != "" {
		out = append(out, w)
	}
	out = append(out, engine.RuleWarnings(s, "HIVE_OPENCODE_RULES")...)
	if globalTUI(s.Home) || isFile(filepath.Join(TUIPlugin(s.HiveDir), "tui.js")) {
		return out
	}
	return append(out, "herdr's opencode integration is unavailable (herdr integration install opencode failed into "+
		filepath.Join(s.HiveDir, HerdrDir)+") — herdr reads "+s.Drone+"'s state off its screen: idle, working and blocked show, done does not")
}
