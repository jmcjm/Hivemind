package clickup

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
)

// taskLineRE is a brief's 'ClickUp: <task id>' line: the id, or the task's URL (with or without the
// team segment). Case is ignored, as grep -i did.
var taskLineRE = regexp.MustCompile(`(?i)^[\t\n\v\f\r >*-]*ClickUp:[\t\v\f\r ]*(https://app\.clickup\.com/t/[^\t\n\v\f\r )]+|[0-9a-z]{6,})`)
var taskURLRE = regexp.MustCompile(`(?i)^https://app\.clickup\.com/t/([0-9]+/)?`)

// BriefTask is the task id a brief names on its first 'ClickUp:' line, "" without one.
func BriefTask(brief string) string {
	for _, l := range strings.Split(brief, "\n") {
		if m := taskLineRE.FindStringSubmatch(l); m != nil {
			return taskURLRE.ReplaceAllString(m[1], "")
		}
	}
	return ""
}

// builtinAliases are the Polish names of the brief's lines, taken with no config, by the config key
// that adds more of them ('|'-separated as there).
var builtinAliases = map[string]string{
	"alias_modules":   "Moduły",
	"alias_impact":    "Wpływ",
	"alias_none":      "brak",
	"alias_collision": "Kolizja sprawdzona",
}

// briefKeys are the line keys a brief may use for one value, lower case: the English one, the
// built-in aliases and those the config gives (alias_modules = Modules in another language).
func (c *Config) briefKeys(canonical, aliasKey string) []string {
	keys := []string{lowerRunes(canonical)}
	for _, a := range strings.Split(builtinAliases[aliasKey]+"|"+c.Get(aliasKey), "|") {
		if a = strings.TrimSpace(a); a != "" {
			keys = append(keys, lowerRunes(a))
		}
	}
	return keys
}

func lowerRunes(s string) string { return strings.Map(unicode.ToLower, s) }

// briefValues are the values of every '<key>: <value>' line of a brief (list marks and quotes in
// front allowed).
func (c *Config) briefValues(brief, canonical, aliasKey string) []string {
	keys := c.briefKeys(canonical, aliasKey)
	var out []string
	for _, line := range strings.Split(brief, "\n") {
		line = strings.TrimLeft(line, " \t\n\v\f\r>*-")
		rs := []rune(line)
		low := lowerRunes(line)
		for _, k := range keys {
			if strings.HasPrefix(low, k+":") {
				out = append(out, strings.TrimSpace(string(rs[len([]rune(k))+1:])))
				break
			}
		}
	}
	return out
}

// Header is what the gate reads from a brief: its modules and impact (short names, comma
// separated; impact "" for 'Impact: none') and its 'Collision checked: <id> — <reason>' lines.
type Header struct {
	Modules, Impact string
	Checked         []string
}

// Want are the modules a drone on the brief works in or affects.
func (h Header) Want() string {
	if h.Impact == "" {
		return h.Modules
	}
	return h.Modules + "," + h.Impact
}

// ReadHeader reads a brief's header; the error says what to fix.
func (c *Config) ReadHeader(brief string) (Header, error) {
	var h Header
	first := func(v []string) string {
		if len(v) > 0 {
			return v[0]
		}
		return ""
	}
	mods := first(c.briefValues(brief, "Modules", "alias_modules"))
	impact := first(c.briefValues(brief, "Impact", "alias_impact"))
	if mods == "" {
		var b strings.Builder
		for _, t := range c.Tags("module") {
			b.WriteString(c.Short("module", t) + " ")
		}
		return h, fmt.Errorf("brief has no 'Modules: <module>[, <module>]' line (modules: %s)", b.String())
	}
	if impact == "" {
		return h, fmt.Errorf("brief has no 'Impact: <module>[, <module>]' line ('Impact: none' when it touches nothing else)")
	}
	var err error
	if h.Modules, err = c.Modules(mods); err != nil {
		return h, fmt.Errorf("Modules: %v", err)
	}
	if !contains(c.briefKeys("none", "alias_none"), strings.TrimSpace(lowerRunes(impact))) {
		if h.Impact, err = c.Modules(impact); err != nil {
			return h, fmt.Errorf("Impact: %v", err)
		}
	}
	h.Checked = c.briefValues(brief, "Collision checked", "alias_collision")
	return h, nil
}

// ReadOnly reports whether the brief's boundary blocks (rules, as hc-hive parsed them) name a block
// of read_only_rules (an analysis, a review): its drone changes no code, so it collides with nobody.
func (c *Config) ReadOnly(rules []string) bool {
	ro := c.List("read_only_rules")
	for _, r := range rules {
		if contains(ro, strings.ToLower(r)) {
			return true
		}
	}
	return false
}

// splitChecked splits a 'Collision checked' value into the task id and the reason: the id runs to
// the first space, dash or colon; the reason follows the separators.
func splitChecked(line string) (id, reason string) {
	isSep := func(r rune) bool { return unicode.IsSpace(r) || r == '—' || r == '–' || r == ':' || r == '-' }
	i := strings.IndexFunc(line, isSep)
	if i < 0 {
		return line, ""
	}
	id, rest := line[:i], line[i:]
	rest = strings.TrimLeftFunc(rest, unicode.IsSpace)
	for {
		switch {
		case strings.HasPrefix(rest, "—"):
			rest = rest[len("—"):]
		case strings.HasPrefix(rest, "–"):
			rest = rest[len("–"):]
		case strings.HasPrefix(rest, "-"), strings.HasPrefix(rest, ":"):
			rest = rest[1:]
		default:
			return id, strings.TrimLeftFunc(rest, unicode.IsSpace)
		}
	}
}
