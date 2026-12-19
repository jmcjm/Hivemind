package codex

import (
	"strings"

	"github.com/jmcjm/Hivemind/internal/drone"
	"github.com/jmcjm/Hivemind/internal/engine"
)

// Dialog recognises codex's screens by their text (codex 0.179 under herdr 0.9.5):
//
//   - trust: "Trust this folder?" with option 1 "Trust and continue" preselected. herdr reports
//     it as blocked. The profile pre-trusts the cwd, so it shows only when that failed.
//   - permission: the sign-in menu of a logged-out account ("Sign in with ChatGPT"). Never
//     answered: option 1 opens a browser login. herdr reports it as idle, so spawn checks the
//     login before it starts codex.
func (Engine) Dialog(screen string) engine.Dialog {
	switch {
	case strings.Contains(screen, "Trust this folder?") && strings.Contains(screen, "Trust and continue"):
		return engine.Dialog{Kind: engine.Trust, Keys: []string{"enter"}}
	case strings.Contains(screen, "Sign in with ChatGPT"):
		return engine.Dialog{Kind: engine.Permission}
	}
	return engine.Dialog{Kind: engine.None}
}

// Glyph starts codex's input line. Earlier prompts in the scrollback and menu choices start with
// it too; the composer is the last such line.
const Glyph = "›"

// PromptPending is the bright text after the last ›: the dim placeholder ("Ask Codex to do
// anything") does not count.
func (Engine) PromptPending(ansi string) string { return drone.PendingAfter(ansi, Glyph) }
