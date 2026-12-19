// Package hiveplugin is the public side of hive's plugin protocol, version 1: the JSON messages
// hive and an external plugin executable exchange, and helpers that let a plugin written in Go
// answer them (Serve) and use the swarm (Send, State).
//
// An external plugin is an executable named hive-<name>, found in $HIVE_DIR/plugins/bin/ or on
// PATH. hive runs it as
//
//	hive-<name> hive-plugin <op> [arg]
//
// with one JSON object on stdin and reads one JSON object from stdout; exit status 0 means the
// reply is valid. The ops are manifest, brief-check, event, job <name> and text <slot>. Any other
// first argument is a command line typed by a human: `hive <command> args…` runs the plugin with
// those arguments (git style). docs/plugin-protocol.md in the hive repository is the reference.
//
// The package has no dependency beyond the standard library, so a private plugin repository can
// import it without pulling in hive itself.
package hiveplugin

// Protocol is the protocol version this package speaks.
const Protocol = 1

// The op names: the argument after "hive-plugin".
const (
	OpManifest   = "manifest"
	OpBriefCheck = "brief-check"
	OpEvent      = "event"
	OpJob        = "job"
	OpText       = "text"
)

// Capabilities a manifest may declare.
const (
	CapCommand = "command" // E1: hive <command> … runs the plugin
	CapGate    = "gate"    // E2–E4: brief-check on every hive task
	CapEvent   = "event"   // E5–E7: the events listed in Manifest.Events
	CapJob     = "job"     // E8: periodic jobs, run by systemd through hive plugin run
	CapText    = "text"    // E10–E12: text for the slots listed in Manifest.TextSlots
)

// Events hive emits.
const (
	EventDroneSpawned  = "drone.spawned"    // a drone was started (or resumed by revive or move)
	EventTaskAssigned  = "task.assigned"    // hive task installed a brief
	EventTurnEnded     = "drone.turn_ended" // a drone ended a turn (its Stop hook)
	EventDroneDecision = "drone.decision"   // a drone waits on a dialog (its Notification hook)
	EventDroneMoved    = "drone.moved"      // hive move handed a drone to another front
	EventDroneKilled   = "drone.killed"     // hive kill or prune ended a drone
	EventDroneRenamed  = "drone.renamed"    // hive rename gave a drone another name
	EventMailRead      = "mail.read"        // hive inbox consumed a letter that asked for a receipt
)

// Events lists every event, in the order above.
var Events = []string{EventDroneSpawned, EventTaskAssigned, EventTurnEnded, EventDroneDecision,
	EventDroneMoved, EventDroneKilled, EventDroneRenamed, EventMailRead}

// Text slots a plugin may contribute to.
const (
	SlotSystemPrompt    = "drone.system_prompt"    // appended to every drone's swarm protocol
	SlotDisallowedTools = "drone.disallowed_tools" // comma-separated tools added to the drone's deny list
	SlotReportProtocol  = "brief.report_protocol"  // appended after the reporting protocol of every brief
	SlotFooter          = "brief.footer"           // appended after the footer of every brief
	SlotCreed           = "coord.creed"            // appended to the coordinator's rules (SessionStart re-injection)
	SlotCompactBrief    = "coord.compact_brief"    // appended to what the coordinator's PreCompact hook asks to keep
	SlotSkillDoc        = "skill.doc"              // appended to SKILL.local.md, installed next to SKILL.md
)

// Slots lists every slot, in the order above.
var Slots = []string{SlotSystemPrompt, SlotDisallowedTools, SlotReportProtocol, SlotFooter,
	SlotCreed, SlotCompactBrief, SlotSkillDoc}

// Gate verdicts.
const (
	VerdictPass   = "pass"
	VerdictWarn   = "warn"
	VerdictRefuse = "refuse"
)

// Manifest says what a plugin offers. It is the reply to the manifest op.
type Manifest struct {
	Protocol     int      `json:"protocol"`
	Name         string   `json:"name"`
	Version      string   `json:"version,omitempty"`
	Capabilities []string `json:"capabilities"`
	// Commands are the top-level hive commands the plugin provides. Empty with the command
	// capability: the plugin's own name. hive <command> args… runs hive-<name> args… when the
	// command is the plugin's name, else hive-<name> <command> args….
	Commands []string `json:"commands,omitempty"`
	Jobs     []Job    `json:"jobs,omitempty"`
	// Events the plugin wants; it receives no others.
	Events []string `json:"events,omitempty"`
	// TextSlots the plugin contributes to.
	TextSlots []string `json:"text_slots,omitempty"`
	// MailLabels map a subject prefix of the plugin's letters to the label the coordinator's
	// doctrine knows it by ({"SLACK:":"SLACK"}).
	MailLabels map[string]string `json:"mail_labels,omitempty"`
	// Timeouts per op, as Go durations ("10s", "2m"); hive caps them.
	Timeouts Timeouts `json:"timeouts,omitzero"`
	// GateFailure is what a brief check that fails (crash, timeout, unreadable reply) means:
	// "refuse" (the default: the brief is not installed) or "warn" (installed with a warning).
	GateFailure string `json:"gate_failure,omitempty"`
}

// Job is a periodic job of a plugin.
type Job struct {
	Name string `json:"name"`
	// Calendar holds systemd OnCalendar= expressions; HIVE_JOB_<PLUGIN>_<JOB>_CALENDAR overrides
	// them on a machine (several separated by ';').
	Calendar []string `json:"calendar"`
	// Timeout of one run, a Go duration; default 15m.
	Timeout string `json:"timeout,omitempty"`
}

// Timeouts of the ops, Go durations. Empty means hive's default.
type Timeouts struct {
	Gate  string `json:"gate,omitempty"`  // default and cap 15s
	Event string `json:"event,omitempty"` // default 30s, cap 120s
	Text  string `json:"text,omitempty"`  // default 5s, cap 10s
}

// Has reports whether the manifest declares capability c.
func (m Manifest) Has(c string) bool {
	for _, x := range m.Capabilities {
		if x == c {
			return true
		}
	}
	return false
}

// Wants reports whether the plugin takes event ev.
func (m Manifest) Wants(ev string) bool {
	if !m.Has(CapEvent) {
		return false
	}
	for _, x := range m.Events {
		if x == ev {
			return true
		}
	}
	return false
}

// Fills reports whether the plugin contributes to text slot s.
func (m Manifest) Fills(s string) bool {
	if !m.Has(CapText) {
		return false
	}
	for _, x := range m.TextSlots {
		if x == s {
			return true
		}
	}
	return false
}

// CommandNames are the commands the plugin provides: Commands, else its name, none without the
// command capability.
func (m Manifest) CommandNames() []string {
	if !m.Has(CapCommand) {
		return nil
	}
	if len(m.Commands) > 0 {
		return m.Commands
	}
	return []string{m.Name}
}

// Job returns the job called name.
func (m Manifest) Job(name string) (Job, bool) {
	for _, j := range m.Jobs {
		if j.Name == name {
			return j, true
		}
	}
	return Job{}, false
}

// BriefCheck is the request of the brief-check op: hive task asks every gate before it installs a
// brief. Brief is the text as the coordinator wrote it, before hive expanded its boundary blocks
// and appended the reporting protocol. Rules are the boundary block names its 'Rules:' lines (or
// the machine's own keywords) name, already parsed. Meta is the drone's meta.json.
type BriefCheck struct {
	Protocol int            `json:"protocol"`
	Drone    string         `json:"drone"`
	Front    string         `json:"front"`
	Brief    string         `json:"brief"`
	Rules    []string       `json:"rules"`
	Meta     map[string]any `json:"meta"`
}

// BriefVerdict is the reply of the brief-check op.
type BriefVerdict struct {
	// Verdict: pass, warn (installed, Message printed as a warning) or refuse (not installed,
	// Message is the reason).
	Verdict string `json:"verdict"`
	Message string `json:"message,omitempty"`
	// Meta keys are written into the drone's meta.json once the brief is installed. Plugin keys
	// are top-level strings; a new plugin prefixes them with <name>_.
	Meta map[string]string `json:"meta,omitempty"`
	// ReportProtocol is appended to the brief after hive's reporting protocol.
	ReportProtocol string `json:"report_protocol,omitempty"`
}

// Drone is a drone as an event names it.
type Drone struct {
	Name  string         `json:"name"`
	Front string         `json:"front"` // the front's label: "default" for the default front
	Dir   string         `json:"dir"`
	Meta  map[string]any `json:"meta,omitempty"`
}

// Report is a drone's report.md as hive sees it.
type Report struct {
	Path   string `json:"path"`
	Exists bool   `json:"exists"`
	// Mtime in unix seconds, 0 without a report.
	Mtime int64 `json:"mtime"`
	// Status is the word of the report's first ^STATUS: line, "" without one.
	Status string `json:"status"`
	// Written: the report is newer than the brief, so it answers the current task.
	Written bool `json:"written"`
}

// Event is the request of the event op.
type Event struct {
	Protocol int     `json:"protocol"`
	Event    string  `json:"event"`
	Front    string  `json:"front"`
	Drone    *Drone  `json:"drone,omitempty"`
	Report   *Report `json:"report,omitempty"`
	// Data holds what is particular to the event; docs/plugin-protocol.md lists it per event.
	Data map[string]any `json:"data,omitempty"`
}

// EventReply is the reply of the event op. Note goes into the subject of the drone's turn letter
// (drone.turn_ended only); empty adds nothing. Warning is shown by the command that reported the
// event (hive task, hive move: "hive: plugin <name>: <warning>" on stderr) and dropped in a hook;
// it is how a handler that did its work only in part says so without failing.
type EventReply struct {
	Note    string `json:"note,omitempty"`
	Warning string `json:"warning,omitempty"`
}

// TextRequest is the request of the text op. Drone and Front are set where the text is for one
// drone or one front.
type TextRequest struct {
	Protocol int    `json:"protocol"`
	Slot     string `json:"slot"`
	Drone    string `json:"drone,omitempty"`
	Front    string `json:"front,omitempty"`
}

// JobRequest is the request of the job op.
type JobRequest struct {
	Protocol int    `json:"protocol"`
	Job      string `json:"job"`
}

// Swarm is the swarm's state: `hive state --json`.
type Swarm struct {
	Protocol int    `json:"protocol"`
	Dir      string `json:"dir"`
	// HerdrReachable is false when the herdr server could not be asked: every drone then reads as
	// dead, and a consumer must not act on that.
	HerdrReachable bool         `json:"herdr_reachable"`
	Fronts         []FrontState `json:"fronts"`
}

// FrontState is one front of the swarm.
type FrontState struct {
	Name        string       `json:"name"` // "default" for the default front
	Dir         string       `json:"dir"`
	CoordPane   string       `json:"coord_pane,omitempty"`
	CoordRemote string       `json:"coord_remote,omitempty"`
	Description string       `json:"description,omitempty"`
	Drones      []DroneState `json:"drones"`
}

// DroneState is one drone of a front.
type DroneState struct {
	Drone
	// Status is herdr's agent status of the drone's pane (idle, working, blocked, done,
	// unknown), or dead.
	Status string `json:"status"`
	Muted  bool   `json:"muted"`
	Killed bool   `json:"killed"`
	Brief  *File  `json:"brief,omitempty"`
	Report Report `json:"report"`
}

// File is a file with its mtime (unix seconds) and, for a brief, its title.
type File struct {
	Path  string `json:"path"`
	Mtime int64  `json:"mtime"`
	Title string `json:"title,omitempty"`
}
