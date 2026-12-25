package clickup

import (
	"context"

	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// Text is what the coordinator must know to work with tracking on, for its rules. Nothing
// while tracking is off.
func (p *Plugin) Text(_ context.Context, in hiveplugin.TextRequest) (string, error) {
	if in.Slot != hiveplugin.SlotCreed || !Enabled(p.HiveDir) {
		return "", nil
	}
	cfg, err := LoadConfig(p.HiveDir)
	if err != nil {
		return "", err
	}
	text := taskRules
	if cfg.First("decision_list") != "" {
		text += decisionRules
	}
	return text, nil
}

const taskRules = `## Tasks in ClickUp

Everything about tasks goes through ` + "`hc-hive ct`" + ` (` + "`hc-hive ct help`" + `), never to ClickUp any other way.

- Before a brief: ` + "`hc-hive ct find`" + `, or ` + "`hc-hive ct new`" + ` when there is no such task, and ` + "`hc-hive ct check --module …`" + `. The
  brief carries the lines ` + "`ClickUp: <id>`, `Modules: …` and `Impact: …`" + ` (or ` + "`none`" + `), and for every collision
  ` + "`Collision checked: <id> — <reason>`" + `; without them it is refused. A deploy brief names the task's current and
  target status.
- Drones' reports reach their tasks by themselves. A ` + "`CLICKUP ✗`" + ` letter is a report that could not be applied: settle it
  by hand, then ` + "`hc-hive ct ack <drone> --manual \"<what you did>\"`" + `.
- A small step a drone names is an item on the epic's checklist (` + "`hc-hive ct todo`" + `), not a task of its own.
`

const decisionRules = `- A question only the owner can answer goes on the decision list when you ask it: ` + "`hc-hive ct decision new --name" + `
  "<the question>" --task <id> --desc <file>` + "`" + `. The file has the context, numbered options with your recommendation, and
  what happens without a decision. It gets its number (` + "`D-<n>`" + `) from the command, and the owner answers by it: never number
  such a point yourself. The answer: ` + "`hc-hive ct decision answer D-<n> --comment \"<the answer>\"`" + `.
- What you explain about a decision goes into its description (` + "`hc-hive ct decision info D-<n> --add @<file>`" + `), not into a
  comment. At a session's start and after a compaction read the open ones first: ` + "`hc-hive ct decision list --open`" + `.
`
