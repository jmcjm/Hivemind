package accounts

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// A drone runs on the default account (~/.claude with ~/.claude.json) or on a named one: its own
// CLAUDE_CONFIG_DIR at ~/.claude-<name>, holding its own login and its own .claude.json (trust,
// onboarding, MCP servers).

// Label is the account as shown to the human: "" is "default".
func Label(name string) string {
	if name == "" {
		return "default"
	}
	return name
}

// IsDefault reports whether name means the default account ("" or "default").
func IsDefault(name string) bool { return name == "" || name == "default" }

var accountRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)

// ConfigFile is the .claude.json of an account.
func ConfigFile(home, name string) string {
	if IsDefault(name) {
		return filepath.Join(home, ".claude.json")
	}
	return filepath.Join(home, ".claude-"+name, ".claude.json")
}

// AccountDir returns the config dir of a named account, "" for the default one. It refuses an
// account that is not logged in or never finished onboarding: a drone would hang on the login or
// onboarding screen, which the startup bootstrap does not answer. The error's text is the
// message bash printed after "hive: ".
func AccountDir(home, name string) (string, error) {
	if IsDefault(name) {
		return "", nil
	}
	if !accountRE.MatchString(name) {
		return "", fmt.Errorf("account '%s' rejected: [a-z0-9][a-z0-9_-]{0,31}", name)
	}
	d := home + "/.claude-" + name
	if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
		return "", fmt.Errorf("account '%s': no config dir %s", name, d)
	}
	if fi, err := os.Stat(d + "/.credentials.json"); err != nil || !fi.Mode().IsRegular() {
		return "", fmt.Errorf("account '%s' is not logged in — run: CLAUDE_CONFIG_DIR=%s claude   (then /login)", name, d)
	}
	if !Onboarded(d + "/.claude.json") {
		return "", fmt.Errorf("account '%s' never finished onboarding — run once interactively: CLAUDE_CONFIG_DIR=%s claude", name, d)
	}
	return d, nil
}

// Onboarded reports whether the account behind this .claude.json finished Claude Code's
// onboarding. Without the flag Claude Code opens on its onboarding screens.
func Onboarded(cfg string) bool { return isTrue(cfg, "hasCompletedOnboarding") }

// managedSettings is where an administrator's settings for Claude Code are.
const managedSettings = "/etc/claude-code/managed-settings.json"

// BypassAccepted reports whether Claude Code starts in cwd on the account with this config dir ("",
// the default account) with --dangerously-skip-permissions and without its question about that mode.
// The answer is a person's, in the settings Claude Code takes it from (a project's shared
// settings.json is none of them), or in .claude.json, where an older version kept it.
func BypassAccepted(home, configDir, cwd string) bool {
	settings, cfg := configDir, filepath.Join(configDir, ".claude.json")
	if configDir == "" {
		settings, cfg = filepath.Join(home, ".claude"), filepath.Join(home, ".claude.json")
	}
	const skip = "skipDangerousModePermissionPrompt"
	return isTrue(cfg, "bypassPermissionsModeAccepted") || isTrue(filepath.Join(settings, "settings.json"), skip) ||
		isTrue(filepath.Join(cwd, ".claude", "settings.local.json"), skip) || isTrue(managedSettings, skip)
}

// isTrue reports whether member name of the JSON object in the file at path is true.
func isTrue(path, name string) bool {
	root := readJSON(path)
	if root == nil || root.kind != kObject {
		return false
	}
	v, ok := root.get(name)
	return ok && v.kind == kTrue
}

// Email is the e-mail address an account is logged in with, "-" when unknown.
func Email(home, name string) string {
	root := readJSON(ConfigFile(home, name))
	if root == nil || root.kind != kObject {
		return "-"
	}
	oauth, ok := root.get("oauthAccount")
	if !ok || oauth.kind != kObject {
		return "-"
	}
	if e, ok := oauth.get("emailAddress"); ok && e.kind == kString && e.str != "" {
		return e.str
	}
	return "-"
}

func readJSON(path string) *value {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	v, err := decode(data)
	if err != nil {
		return nil
	}
	return v
}

// EnsureTrusted pre-seeds folder trust for cwd in the .claude.json of an account (configDir "",
// the default account), so a fresh directory never raises Claude Code's "Do you trust this
// folder?" dialog. That dialog appears despite --dangerously-skip-permissions, and its default
// button quits Claude Code. Best effort: every failure is silent. A config that does not exist is
// not created, one that cannot be parsed is left untouched, and a symlinked config is written at
// its target, so it stays a link. Everything else in the file is kept, in its order.
func EnsureTrusted(home, configDir, cwd string) {
	cfg := filepath.Join(home, ".claude.json")
	if configDir != "" {
		cfg = filepath.Join(configDir, ".claude.json")
	}
	defer lockConfig(cfg)()
	if real, err := filepath.EvalSymlinks(cfg); err == nil {
		cfg = real
	} else if abs, err := filepath.Abs(cfg); err == nil {
		cfg = abs
	}
	root := readJSON(cfg)
	if root == nil || root.kind != kObject {
		return
	}
	projects := root.setDefault("projects", &value{kind: kObject})
	if projects.kind != kObject {
		return
	}
	// Claude Code looks a folder up by its real path.
	if real, err := filepath.EvalSymlinks(cwd); err == nil {
		cwd = real
	}
	entry := projects.setDefault(filepath.Clean(cwd), &value{kind: kObject})
	if entry.kind != kObject {
		return
	}
	if v, ok := entry.get("hasTrustDialogAccepted"); ok && v.kind == kTrue {
		return // already trusted, no write
	}
	entry.set("hasTrustDialogAccepted", &value{kind: kTrue})
	var b bytes.Buffer
	enc := jsontext.NewEncoder(&b, jsontext.Multiline(true), jsontext.WithIndent("  "), jsontext.SpaceAfterColon(true),
		jsontext.EscapeForHTML(false), jsontext.EscapeForJS(false))
	w := &writer{enc: enc}
	root.write(w)
	if w.err != nil {
		return
	}
	f, err := os.CreateTemp(filepath.Dir(cfg), "tmp")
	if err != nil {
		return
	}
	_, werr := f.Write(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
	cerr := f.Close()
	if werr != nil || cerr != nil || os.Rename(f.Name(), cfg) != nil {
		os.Remove(f.Name())
	}
}

// lockConfig takes the lock under which Claude Code reads and rewrites its config file cfg: the
// directory <cfg>.lock, beside the link when cfg is one, abandoned once it is 10 s old. Without it a
// session that saves at the same moment puts back the file it read before our change. After 15 s it
// goes on without the lock, as Claude Code does.
func lockConfig(cfg string) (unlock func()) {
	dir := cfg + ".lock"
	for until := time.Now().Add(15 * time.Second); time.Now().Before(until); time.Sleep(2 * time.Millisecond) {
		err := os.Mkdir(dir, 0o777)
		if err == nil {
			return func() { os.Remove(dir) }
		}
		if !errors.Is(err, fs.ErrExist) {
			break
		}
		if fi, err := os.Stat(dir); err == nil && time.Since(fi.ModTime()) > 10*time.Second {
			os.Remove(dir)
		}
	}
	return func() {}
}

func (v *value) setDefault(name string, def *value) *value {
	if x, ok := v.get(name); ok {
		return x
	}
	v.obj = append(v.obj, member{name, def})
	return def
}

func (v *value) set(name string, x *value) {
	for i := range v.obj {
		if v.obj[i].name == name {
			v.obj[i].val = x
			return
		}
	}
	v.obj = append(v.obj, member{name, x})
}

// write re-encodes a parsed document.
func (v *value) write(w *writer) {
	switch v.kind {
	case kNull:
		w.raw("null")
	case kFalse:
		w.raw("false")
	case kTrue:
		w.raw("true")
	case kString:
		w.raw(jsonString(v.str, false))
	case kNumber:
		n := v.num
		w.raw(numLit(&n))
	case kObject:
		w.tok(jsontext.BeginObject)
		for _, m := range v.obj {
			w.tok(jsontext.String(m.name))
			m.val.write(w)
		}
		w.tok(jsontext.EndObject)
	case kArray:
		w.tok(jsontext.BeginArray)
		for _, e := range v.arr {
			e.write(w)
		}
		w.tok(jsontext.EndArray)
	}
}
