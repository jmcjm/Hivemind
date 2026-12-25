package hive

import (
	"slices"
	"strings"
	"testing"
)

// What a drone takes over from the command line of a Claude Code a person started.
func TestPersonOptions(t *testing.T) {
	for _, c := range []struct{ line, extra, effort, dropped string }{
		{"claude", "", "", ""},
		{"env -u CLAUDE_CONFIG_DIR claude --model opus do-it", "", "", ""},
		{"claude do-it --model=sonnet --effort high", "", "high", ""},
		{"claude --resume 1-2 --permission-mode plan -c -n talk", "", "", ""},
		{"claude -r --verbose", "--verbose", "", ""},
		{"claude --add-dir /a /b --mcp-config=x.json do-it", "--add-dir /a /b --mcp-config=x.json", "", ""},
		{"claude --strict-mcp-config do-it", "--strict-mcp-config", "", ""},
		{"claude --settings s.json --model opus --tmux", "", "", "--settings --tmux"},
		{"claude --model opus -- --settings", "", "", ""},
	} {
		o, dropped := personOptions(strings.Fields(c.line))
		if !slices.Equal(o.Extra, strings.Fields(c.extra)) || o.Model != "" || o.Effort != c.effort || strings.Join(dropped, " ") != c.dropped {
			t.Errorf("%s: %q, model %q, effort %q, dropped %q", c.line, o.Extra, o.Model, o.Effort, dropped)
		}
	}
}
