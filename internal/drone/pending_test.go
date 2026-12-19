package drone

import "testing"

// The input field's text: bright characters count, dim ghost suggestions (SGR 2) do not.
func TestPendingText(t *testing.T) {
	for _, c := range []struct{ name, screen, want string }{
		{"plain", "❯ typed\n", "typed"},
		{"dim ghost", "❯ \x1b[2mtry this\x1b[0m\n", ""},
		{"ghost then typed", "❯ \x1b[2mghost\x1b[22mtyped\n", "typed"},
		// The 2 of a true-colour sequence selects the colour model; it is not dim.
		{"true colour", "❯ \x1b[38;2;255;255;255mtyped\x1b[0m\n", "typed"},
		{"256 colour then dim", "❯ \x1b[38;5;2mtyped\x1b[2m ghost\n", "typed"},
		{"true colour background", "❯ \x1b[48;2;0;0;2mtyped\n", "typed"},
	} {
		if got := PendingText(c.screen); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}
