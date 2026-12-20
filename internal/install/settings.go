package install

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/jmcjm/Hivemind/internal/hooks"
	"github.com/jmcjm/Hivemind/internal/pyjson"
)

// A globalHook is one hook the coordinator needs in the user's global Claude Code settings. All of
// them scope themselves to the registered coordinator session, so every other session on the
// machine (drones included) gets an instant exit 0 from them.
type globalHook struct {
	event, matcher, name string
	timeout              int
	async                bool // asyncRewake: the mail listener waits in the background
}

// The mail listener runs until a letter comes, so its timeout is a week: one that runs out is
// armed again by the next event.
var globalHooks = []globalHook{
	{"Stop", "*", "coord-mail-check", 15, false},
	{"SessionStart", "compact|resume|clear|fork", "coord-creed-inject", 10, false},
	{"SessionStart", "startup|resume|clear|compact|fork", "coord-start-alarm", 10, false},
	{"PreCompact", "auto|manual", "coord-compact-brief", 10, false},
	{"Stop", "*", "coord-mail-wake", 604800, true},
	{"StopFailure", "*", "coord-mail-wake", 604800, true},
	{"UserPromptSubmit", "*", "coord-mail-wake", 604800, true},
	{"PostToolUse", "*", "coord-mail-wake", 604800, true},
	{"PostToolUseFailure", "*", "coord-mail-wake", 604800, true},
	{"SessionStart", "startup|resume|clear|compact|fork", "coord-mail-wake", 604800, true},
}

// HookCommand is the settings command for hook name: guarded, so a machine without hive gets no
// error, and with the hook's exit code passed on (2 wakes the session, Stop blocks with JSON).
func HookCommand(name string) string {
	return `[ ! -x "$HOME/.local/bin/hive" ] || "$HOME/.local/bin/hive" hook ` + name
}

var (
	hookWordRE   = regexp.MustCompile(`\bhive"?\s+hook\s+([a-z][a-z-]*)`)
	hookScriptRE = regexp.MustCompile(`/((?:coord|drone)-[a-z-]+)\.sh\b`)
)

// HookName is the hive hook a settings command runs, in any form an installer ever wrote: the
// bash script (`bash "$HOME/.claude/skills/hivemind/coord-mail-wake.sh"`, guarded or not) or the
// Go command (`hive hook mail-wake`, an alias counted as its full name). "" for anything else.
func HookName(command string) string {
	if m := hookWordRE.FindStringSubmatch(command); m != nil {
		if n, ok := hooks.Canonical(m[1]); ok {
			return n
		}
	}
	if m := hookScriptRE.FindStringSubmatch(command); m != nil {
		if n, ok := hooks.Canonical(m[1]); ok {
			return n
		}
	}
	return ""
}

// MergeResult says what MergeSettings did, event names listed once per hook.
type MergeResult struct {
	Added, Present []string
	Removed        int // duplicate entries taken out
	Changed        bool
}

func (r MergeResult) String() string {
	list := func(s []string) string {
		if len(s) == 0 {
			return "none"
		}
		return strings.Join(s, ", ")
	}
	out := fmt.Sprintf("added: %s | already there: %s", list(r.Added), list(r.Present))
	if r.Removed > 0 {
		out += fmt.Sprintf(" | duplicates removed: %d", r.Removed)
	}
	return out
}

// MergeSettings wires the coordinator hooks into the settings document data (empty: no file yet)
// and returns the new document. A hook counts as present when its event already runs it under any
// form (script, guarded script, `hive hook`, alias), so installing over chezmoi's wiring or over
// an older install adds nothing. A hive hook wired twice into one event keeps its first entry;
// the others are removed, and a group left with no hooks goes with them. Everything else in the
// file stays as it was, member order included.
func MergeSettings(data []byte) ([]byte, MergeResult, error) {
	var r MergeResult
	doc := pyjson.NewObject()
	if strings.TrimSpace(string(data)) != "" {
		v, err := pyjson.Decode(data)
		if err != nil {
			return nil, r, err
		}
		if v.Kind != pyjson.Object {
			return nil, r, errors.New("the settings file does not hold a JSON object")
		}
		doc = v
	}
	hooksV, ok := doc.Get("hooks")
	if !ok {
		hooksV = pyjson.NewObject()
		doc.Set("hooks", hooksV)
	} else if hooksV.Kind != pyjson.Object {
		return nil, r, errors.New(`"hooks" is not a JSON object`)
	}

	// Duplicates first, so that what is left counts as present. A duplicate is the same hook
	// under the same event and the same matcher: registrations for different matchers are
	// distinct, and all of them stay.
	seen := map[string]bool{}         // event + "\x00" + matcher + "\x00" + hook name
	matchers := map[string][]string{} // event + "\x00" + hook name → the matchers it is under
	for i := range hooksV.Obj {
		event, groups := hooksV.Obj[i].Name, hooksV.Obj[i].Value
		if groups.Kind != pyjson.Array {
			continue
		}
		var keep []*pyjson.Value
		for _, g := range groups.Arr {
			matcher := ""
			if mv, ok := g.Get("matcher"); ok && mv.Kind == pyjson.String {
				matcher = mv.Str
			}
			hs, ok := g.Get("hooks")
			if !ok || hs.Kind != pyjson.Array || len(hs.Arr) == 0 {
				keep = append(keep, g)
				continue
			}
			var left []*pyjson.Value
			for _, h := range hs.Arr {
				name := ""
				if c, ok := h.Get("command"); ok && c.Kind == pyjson.String {
					name = HookName(c.Str)
				}
				if name != "" {
					key := event + "\x00" + matcher + "\x00" + name
					if seen[key] {
						r.Removed++
						continue
					}
					seen[key] = true
					matchers[event+"\x00"+name] = append(matchers[event+"\x00"+name], matcher)
				}
				left = append(left, h)
			}
			if len(left) == 0 {
				continue
			}
			hs.Arr = left
			keep = append(keep, g)
		}
		groups.Arr = keep
	}

	for _, w := range globalHooks {
		label := w.event
		if slices.ContainsFunc(matchers[w.event+"\x00"+w.name], func(m string) bool { return covers(m, w.matcher) }) {
			r.Present = append(r.Present, label)
			continue
		}
		groups, ok := hooksV.Get(w.event)
		if !ok || groups.Kind != pyjson.Array {
			groups = &pyjson.Value{Kind: pyjson.Array}
			hooksV.Set(w.event, groups)
		}
		h := pyjson.NewObject()
		h.Set("type", pyjson.NewString("command"))
		h.Set("timeout", &pyjson.Value{Kind: pyjson.Number, Num: strconv.Itoa(w.timeout)})
		h.Set("command", pyjson.NewString(HookCommand(w.name)))
		if w.async {
			h.Set("asyncRewake", &pyjson.Value{Kind: pyjson.True})
		}
		g := pyjson.NewObject()
		g.Set("matcher", pyjson.NewString(w.matcher))
		g.Set("hooks", &pyjson.Value{Kind: pyjson.Array, Arr: []*pyjson.Value{h}})
		groups.Arr = append(groups.Arr, g)
		matchers[w.event+"\x00"+w.name] = append(matchers[w.event+"\x00"+w.name], w.matcher)
		r.Added = append(r.Added, label)
	}
	r.Changed = len(r.Added) > 0 || r.Removed > 0
	return pyjson.JQ(doc), r, nil
}

// covers reports whether a registration under matcher have fires for everything the matcher want
// names: have matches all ("*" or empty), is the same, or lists every |-separated alternative of
// want. A narrower registration does not make hive's own unnecessary.
func covers(have, want string) bool {
	if have == "" || have == "*" || have == want {
		return true
	}
	alts := strings.Split(have, "|")
	for _, w := range strings.Split(want, "|") {
		if !slices.Contains(alts, w) {
			return false
		}
	}
	return true
}

// mergeSettingsFile applies MergeSettings to path, writing (after a backup of the old file) only
// when something changed.
func mergeSettingsFile(path, backup string) (MergeResult, error) {
	data, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return MergeResult{}, err
	}
	exists := err == nil
	// The settings can hold API keys and env secrets: a new file is private, an existing one
	// keeps its mode, never wider than it was.
	mode := os.FileMode(0o600)
	if fi, serr := os.Stat(path); serr == nil {
		mode = fi.Mode().Perm()
	}
	out, r, err := MergeSettings(data)
	if err != nil {
		return r, fmt.Errorf("%s: %v", path, err)
	}
	if !r.Changed {
		return r, nil
	}
	if exists {
		if err := os.WriteFile(backup, data, 0o600); err != nil {
			return r, err
		}
	}
	_, err = putFile(path, out, mode, "")
	return r, err
}
