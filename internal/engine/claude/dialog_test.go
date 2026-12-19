package claude

import (
	"testing"

	"github.com/jmcjm/Hivemind/internal/engine"
)

func TestDialog(t *testing.T) {
	for _, c := range []struct {
		name, screen string
		want         engine.DialogKind
	}{
		{"resume", "This session is long.\n❯ 1. Resume from summary (recommended)\n  2. Resume full session\n", engine.Resume},
		{"trust", "Do you trust this folder?\n❯ No, exit\n  Yes\n", engine.Trust},
		{"permission", "Bash command\n  rm -rf build\nDo you want to proceed?\n❯ 1. Yes\n", engine.Permission},
		// A resume answered earlier is still on the screen above a real permission dialog: Enter
		// would approve the command.
		{"resume above permission", "❯ 1. Resume from summary (recommended)\n...\nBash command\n  git push\nDo you want to proceed?\n❯ 1. Yes\n", engine.Permission},
		{"nothing", "❯ \n", engine.None},
	} {
		if got := (Engine{}).Dialog(c.screen).Kind; got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
