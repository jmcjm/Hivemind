package opencode

import (
	"os"
	"path/filepath"
	"testing"
)

// The typing guard over real opencode screens: tmux-* are opencode 2.1.0 captured with
// `tmux capture-pane -e`, herdr-* are opencode 2.5.1 read with `herdr pane read --format ansi`
// (herdr 0.9.5, 120x40 pane). A false positive blocks every delivery to a drone; a false negative
// sends the human's half-typed words.
func TestPromptPending(t *testing.T) {
	cases := []struct {
		screen string // a file in testdata/screens, or the screen itself
		want   string
	}{
		{"herdr-home-empty.ans", ""},
		{"herdr-home-idle-wp-o1.ans", ""},
		{"herdr-home-typed.ans", "half typed words"},
		{"herdr-sess-empty.ans", ""},
		{"herdr-sess-typed.ans", "half typed in a session"},
		{"herdr-sess-multiline.ans", "line one line two"},
		{"herdr-sess-shellmode.ans", "[shell mode]"},
		{"herdr-sess-question.ans", ""},
		{"tmux-home-empty.ans", ""},
		{"tmux-sess-empty.ans", ""},
		{"tmux-home-typed.ans", "half typed text"},
		{"tmux-sess-typed.ans", "half typed in a session"},
		{"tmux-sess-multiline.ans", "line one line two"},
		{"tmux-sess-wide-typed.ans", "line one wide typed"},
		{"tmux-sess-shellmode.ans", "[shell mode]"},
		// Without colours the text still decides: the placeholder starts with 'Ask anything', the
		// sidebar sits behind a wide gap, and a '❯' line or an old message in the history is not
		// the input.
		{"  ❯ ls -la\n  ┃  an old message\n\n  ┃\n  ┃\n  ┃  Build auto · Big Pickle\n  ╹▀▀▀▀▀▀\n", ""},
		{"  ┃\n  ┃  Ask anything… \"Fix broken tests\"\n  ┃\n  ┃  Build auto · Big Pickle\n  ╹▀▀▀▀▀▀\n", ""},
		{"  ┃\n  ┃  my words                        Getting started\n  ┃\n  ┃  Build auto · Big Pickle\n  ╹▀▀▀▀▀▀\n", "my words"},
		{"no input box on this screen\n", ""},
		// Claude Code's prompt is not opencode's input.
		{"❯ typed in claude\n", ""},
	}
	for _, c := range cases {
		screen := c.screen
		if b, err := os.ReadFile(filepath.Join("testdata", "screens", c.screen)); err == nil {
			screen = string(b)
		} else if filepath.Ext(c.screen) == ".ans" {
			t.Fatal(err)
		}
		if got := (Engine{}).PromptPending(screen); got != c.want {
			t.Errorf("%q: PromptPending = %q, want %q", c.screen, got, c.want)
		}
	}
}
