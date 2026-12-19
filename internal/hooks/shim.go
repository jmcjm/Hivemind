package hooks

import "fmt"

// ScriptNames are the bash hook scripts the shims replace, in the skill directory. Settings files
// written before the switch name them (`bash "$HOME/.claude/skills/hivemind/coord-mail-wake.sh"`),
// so each becomes a shim that runs the hook of the same name. drone-context-guard.sh is not wired
// anywhere, but an old drone-ping.sh runs it by path.
var ScriptNames = []string{
	"coord-mail-check.sh",
	"coord-mail-wake.sh",
	"coord-creed-inject.sh",
	"coord-compact-brief.sh",
	"coord-context-guard.sh",
	"coord-prompt-reminder.sh",
	"drone-ping.sh",
	"drone-context-guard.sh",
}

// Shim is the text of the shim for script (a name of ScriptNames): a POSIX sh script that execs
// `hive hook <name>` with its arguments, so the hook's PID, stdin and exit code are the shim's.
// bin is the hive binary to run ("$HOME/.local/bin/hive" when installed); empty means the hive next
// to the shim itself, the form of a test stage, whose HOME has no hive installed.
func Shim(script, bin string) []byte {
	name := script[:len(script)-len(".sh")]
	if bin == "" {
		return fmt.Appendf(nil, "#!/bin/sh\nexec \"$(dirname \"$(readlink -f \"$0\")\")/hive\" hook %s \"$@\"\n", name)
	}
	return fmt.Appendf(nil, "#!/bin/sh\nexec \"%s\" hook %s \"$@\"\n", bin, name)
}
