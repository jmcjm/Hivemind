package clickup

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// GateBudget is how long hc-hive task waits for ClickUp, the start writes included, before it counts
// ClickUp as down: a network that drops packets must not hold the coordinator for minutes.
const GateBudget = 10 * time.Second

// gateRecord is what the brief check hands the task.assigned event of the same hc-hive task: the
// two run in separate processes, and the start writes must not be made before hc-hive installed the
// brief (a check it passes can still be refused by hc-hive's own boundary check). It lives in
// $HIVE_DIR/clickup/gate/<front>.<drone>.json until the event takes it.
type gateRecord struct {
	Drone    string `json:"drone"`
	Front    string `json:"front"`
	Task     string `json:"task"`
	Modules  string `json:"modules"`
	Impact   string `json:"impact"`
	Settled  string `json:"settled"`
	Up       bool   `json:"up"`        // ClickUp answered the gate
	TaskJSON string `json:"task_json"` // the task as the gate read it (when Up)
	Deadline int64  `json:"deadline"`  // unix ms: the end of the gate's budget
	At       int64  `json:"at"`        // unix s: when the gate passed
}

// gateRecordMaxAge: a record older than this is not the current hc-hive task's.
const gateRecordMaxAge = 5 * time.Minute

func (p *Plugin) gateRecordPath(front, drone string) string {
	return filepath.Join(p.HiveDir, "clickup", "gate", front+"."+drone+".json")
}

func (p *Plugin) writeGateRecord(r gateRecord) error {
	path := p.gateRecordPath(r.Front, r.Drone)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// takeGateRecord reads and removes the gate's record for a drone.
func (p *Plugin) takeGateRecord(front, drone string) (gateRecord, bool) {
	path := p.gateRecordPath(front, drone)
	b, err := os.ReadFile(path)
	if err != nil {
		return gateRecord{}, false
	}
	os.Remove(path)
	var r gateRecord
	if json.Unmarshal(b, &r) != nil {
		return gateRecord{}, false
	}
	return r, true
}

// untracked is the gate's answer for a brief ClickUp does not track: it holds no task.
func untracked() hiveplugin.BriefVerdict {
	return hiveplugin.BriefVerdict{Verdict: hiveplugin.VerdictPass, Meta: map[string]string{"clickup_task": "", "modules": "", "impact": ""}}
}

// CheckBrief is the gate on hc-hive task: may the drone start on the task its brief names? The brief
// names its task ('ClickUp: <id>'), the modules it works in ('Modules:') and the ones it affects
// ('Impact:'). The task must exist, be open, belong to the drone's front, have one area and collide
// with no task in progress, unless a 'Collision checked: <id> — <reason>' line says why the work
// does not clash. ClickUp being down lets the brief through with a warning (an outage must not
// stop the swarm): collisions are then counted on the cache as it is and on the drones at work.
// ClickUp gets GateBudget for the whole of hc-hive task: the token, the task, the cache catch-up (only
// the tasks changed since the last refresh), a look at each task it collides with, and the start
// writes (task.assigned). A read-only brief is checked for all of it but the collisions.
// HIVE_NO_CLICKUP=1 lets a brief through on purpose (a helper with nothing to track).
func (p *Plugin) CheckBrief(ctx context.Context, in hiveplugin.BriefCheck) (hiveplugin.BriefVerdict, error) {
	refuse := func(format string, a ...any) (hiveplugin.BriefVerdict, error) {
		return hiveplugin.BriefVerdict{Verdict: hiveplugin.VerdictRefuse, Message: fmt.Sprintf(format, a...)}, nil
	}
	if !Enabled(p.HiveDir) || p.Getenv("HIVE_NO_CLICKUP") == "1" {
		return untracked(), nil
	}
	id := BriefTask(in.Brief)
	if id == "" {
		return refuse("brief has no 'ClickUp: <task id>' line — find or create the task (hc-hive ct find / hc-hive ct new) and add the line (HIVE_NO_CLICKUP=1 to skip on purpose)")
	}
	cfg, err := LoadConfig(p.HiveDir)
	if err != nil {
		return refuse("clickup: %v", err)
	}
	h, err := cfg.ReadHeader(in.Brief)
	if err != nil {
		return refuse("%v", err)
	}
	front := in.Front
	if front == "" {
		front = "default"
	}
	mine, err := cfg.FrontTag(front)
	if err != nil {
		return refuse("front %s has no tag in %s: %v", front, cfg.Taxonomy, err)
	}
	c := p.client(cfg)
	c.Deadline = time.Now().Add(GateBudget)
	rec := gateRecord{Drone: in.Drone, Front: front, Task: id, Modules: h.Modules, Impact: h.Impact,
		Deadline: c.Deadline.UnixMilli(), At: time.Now().Unix()}
	verdict := hiveplugin.BriefVerdict{Verdict: hiveplugin.VerdictPass,
		Meta:           map[string]string{"clickup_task": id, "modules": h.Modules, "impact": h.Impact},
		ReportProtocol: reportProtocol(cfg, id)}

	var task *Task
	var raw []byte
	warn := ""
	rc := Unavailable
	if err = c.Ready(); err == nil {
		task, raw, err = c.GetTask(id)
		rc = Code(err)
	}
	r := c.Registry()
	switch rc {
	case OK:
		rec.Up, rec.TaskJSON = true, string(raw)
	case NotFound:
		return refuse("ClickUp task %s does not exist — find the right one: hc-hive ct find <words>", id)
	case Refused:
		return refuse("ClickUp refused to show task %s: %v", id, err)
	default:
		none := ""
		if !r.Exists() {
			none = " (there is none)"
		}
		warn = fmt.Sprintf("ClickUp unreachable — task %s not checked, collisions counted on the cache%s and the drones at work; the start writes wait for clickup-sync", id, none)
	}
	if rec.Up {
		if task.Closed(cfg) {
			return refuse("ClickUp task %s is closed (%s) — reopen it (hc-hive ct set %s --status <s>) or create a new one (hc-hive ct new)", id, task.StatusLow(), id)
		}
		if fronts := strings.Join(task.Kind(cfg, "front"), ","); fronts != mine {
			if fronts == "" {
				fronts = "no front"
			}
			return refuse("ClickUp task %s belongs to %s, not to %s — take it over on purpose: hc-hive ct set %s --front %s", id, fronts, mine, id, front)
		}
		if n := len(task.Kind(cfg, "area")); n != 1 {
			return refuse("ClickUp task %s has %d areas, it needs exactly one — hc-hive ct set %s --area <area>", id, n, id)
		}
	}
	pass := func(msgs ...string) (hiveplugin.BriefVerdict, error) {
		if err := p.writeGateRecord(rec); err != nil {
			msgs = append(msgs, "could not keep the start writes of "+id+" for after the brief is installed: "+err.Error())
		}
		var keep []string
		for _, m := range msgs {
			if m != "" {
				keep = append(keep, m)
			}
		}
		if len(keep) > 0 {
			verdict.Verdict, verdict.Message = hiveplugin.VerdictWarn, strings.Join(keep, "\n")
		}
		return verdict, nil
	}
	// A read-only brief skips the collisions: its 'Collision checked' lines are ignored, so no
	// comment lands on another task.
	if cfg.ReadOnly(in.Rules) {
		return pass(warn)
	}
	current := rec.Up // the cache is caught up with ClickUp
	if rec.Up {
		if err := c.Catchup(); err != nil {
			current = false
			from := " (there is none)"
			if r.Exists() {
				from = r.ModTime().Format(" from 2006-01-02 15:04")
			}
			warn = fmt.Sprintf("the cache was not refreshed (%v) — collisions counted on the cache%s and the drones at work", err, from)
		}
	}
	// The drones at work are the one source of collisions that does not lag behind ClickUp: a
	// failed 'hc-hive state' is never passed over in silence. With the cache not caught up as well
	// (ClickUp down), nothing current is left to count collisions on, so the brief waits.
	var claims []Claim
	sw, err := p.State(ctx)
	if err == nil {
		claims = Claims(sw, front, in.Drone)
	} else {
		if !current {
			msg := fmt.Sprintf("the drones at work cannot be read (hc-hive state: %v) and the cache is not caught up with ClickUp — collisions cannot be counted; try again", err)
			if warn != "" {
				msg += "\nwarning: " + warn
			}
			return refuse("%s", msg)
		}
		warn = fmt.Sprintf("the drones at work cannot be read (hc-hive state: %v) — collisions counted on ClickUp's tasks only", err)
	}
	col := cfg.Collisions(r.Rows(), claims, id, h.Want(), false)
	var gone []string
	if rec.Up && len(col) > 0 {
		if gone = c.Vanished(col); len(gone) > 0 {
			col = cfg.Collisions(r.Rows(), claims, id, h.Want(), false)
		}
	}
	info := cfg.Collisions(r.Rows(), claims, id, h.Want(), true)
	infoText := ""
	if len(info) > 0 {
		var b strings.Builder
		b.WriteString("for information, no drone at work on them (no 'Collision checked' needed):\n")
		PrintCollisions(&b, info, nil)
		infoText = strings.TrimRight(b.String(), "\n")
	}
	var prs func(string) []string
	if rec.Up {
		prs = c.PRs
	}
	settled, err := settle(col, h.Checked, gone, info, prs)
	if err != nil {
		msg := err.Error()
		if warn != "" {
			msg += "\nwarning: " + warn
		}
		if infoText != "" {
			msg = infoText + "\n" + msg
		}
		return refuse("%s", msg)
	}
	rec.Settled = settledText(settled)
	return pass(warn, infoText)
}

// reportProtocol is what the brief's reporting protocol gains with ClickUp: the sections hc-hive
// applies to the task the moment the report is written.
func reportProtocol(cfg *Config, id string) string {
	return fmt.Sprintf(`With ClickUp tracking the report carries two more sections:

    ## ClickUp
    task: %[1]s
    status: <the status you propose for the task: one of its list's statuses>
    comment: <1-3 sentences for the task: what changed, PR/commit/deploy, what is next>
    pr: <pull request URL — one line each, optional>
    branch: <branch name — optional>
    ## Prod
    <what you checked in production after the deploy: image version, query, result — required
     with status: %[2]s>

The ClickUp section is mandatory. Never write to ClickUp yourself: the moment the report is written,
hc-hive applies it to the task (comment, PRs, status). Your only ClickUp commands are 'hc-hive ct show',
'hc-hive ct find', 'hc-hive ct check' and 'hc-hive ct new'.
Before you start, read the task's history — its description and latest comments: 'hc-hive ct show %[1]s'.
Name a new branch '%[1]s-<short-slug>'.
If you find you must change a module outside the brief's 'Modules:' line, first run
'hc-hive ct check --module <module> --task %[1]s'. On a collision stop and tell the coordinator
('hc-hive send coord') before you commit anything in that module.
A small step that turns up along the way is not a new task: name it under '## Issues' in the report,
and the coordinator adds it to the checklist of the task's epic ('hc-hive ct todo').`, id, cfg.First("status_done"))
}
