package install

import (
	"errors"
	"os"
	"strings"
)

// HerdrPings reads herdr's config and says what herdr itself announces for every turn a
// background agent ends: the toast delivery ([ui.toast] delivery, default "off") and whether a
// Claude Code agent's turn plays a sound ([ui.sound.agents] claude "on", or not "off" while
// [ui.sound] enabled is not false; default on). A missing file means herdr's defaults. ok is
// false when the file cannot be read as the TOML subset herdr's config uses.
func HerdrPings(path string) (toast string, sound, ok bool) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return "off", true, true
	}
	if err != nil {
		return "", false, false
	}
	vals, err := tomlValues(strings.TrimPrefix(string(data), "\ufeff"))
	if err != nil {
		return "", false, false
	}
	toast = "off"
	if v, ok := vals["ui.toast.delivery"]; ok && v.str != "" {
		toast = v.str
	}
	claude := "default"
	if v, ok := vals["ui.sound.agents.claude"]; ok && v.isStr {
		claude = v.str
	}
	enabled := true
	if v, ok := vals["ui.sound.enabled"]; ok && v.isBool && !v.b {
		enabled = false
	}
	return toast, claude == "on" || (claude != "off" && enabled), true
}

type tomlValue struct {
	str           string
	isStr, isBool bool
	b             bool
}

// tomlValues reads the flat key/value lines of a TOML file into dotted keys: tables ([a.b]),
// dotted keys, basic and literal strings, booleans; any other value is kept as an opaque word.
// Arrays of tables and multi-line values are refused; a line that is no TOML is an error.
func tomlValues(text string) (map[string]tomlValue, error) {
	out := map[string]tomlValue{}
	table := ""
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(stripComment(line))
		switch {
		case line == "":
			continue
		case strings.HasPrefix(line, "[["):
			return nil, errors.New("array of tables")
		case strings.HasPrefix(line, "["):
			if !strings.HasSuffix(line, "]") {
				return nil, errors.New("broken table header")
			}
			name, err := tomlKey(line[1 : len(line)-1])
			if err != nil {
				return nil, err
			}
			table = name
			continue
		}
		k, v, found := strings.Cut(line, "=")
		if !found {
			return nil, errors.New("not a key/value line")
		}
		key, err := tomlKey(k)
		if err != nil {
			return nil, err
		}
		if table != "" {
			key = table + "." + key
		}
		val, err := tomlScalar(strings.TrimSpace(v))
		if err != nil {
			return nil, err
		}
		out[key] = val
	}
	return out, nil
}

// stripComment cuts a # comment that is not inside a string.
func stripComment(line string) string {
	var quote rune
	for i, r := range line {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == '#':
			return line[:i]
		}
	}
	return line
}

func tomlKey(s string) (string, error) {
	parts := strings.Split(s, ".")
	for i, p := range parts {
		p = strings.Trim(strings.TrimSpace(p), `"'`)
		if p == "" {
			return "", errors.New("empty key")
		}
		parts[i] = p
	}
	return strings.Join(parts, "."), nil
}

func tomlScalar(s string) (tomlValue, error) {
	switch {
	case s == "":
		return tomlValue{}, errors.New("no value")
	case s == "true" || s == "false":
		return tomlValue{isBool: true, b: s == "true"}, nil
	case strings.HasPrefix(s, `"""`) || strings.HasPrefix(s, "'''"):
		return tomlValue{}, errors.New("multi-line string")
	case s[0] == '"' || s[0] == '\'':
		if len(s) < 2 || s[len(s)-1] != s[0] {
			return tomlValue{}, errors.New("unterminated string")
		}
		return tomlValue{str: s[1 : len(s)-1], isStr: true}, nil
	}
	return tomlValue{str: s}, nil
}
