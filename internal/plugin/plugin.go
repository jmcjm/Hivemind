// Package plugin is hive's plugin API: the interfaces a plugin implements, the registry that
// enables plugins per machine, the Host they use, the adapter that speaks exec protocol v1 to an
// external hive-<name> executable, and the dispatch of gates, events, jobs and text slots.
//
// A plugin is compiled in (Register, from an init function) or an external executable; both sit
// behind the same interfaces, so the core never knows which kind it talks to. Only the plugins
// named in HIVE_PLUGINS take part in gates, events, jobs and text. Any hive-<x> on PATH is
// reachable as the command `hive x` (git style), but it receives nothing else unless it is listed.
//
// The wire types live in pkg/hiveplugin; this package uses them as they are.
package plugin

import (
	"context"
	"log/slog"

	"github.com/spf13/cobra"

	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/pyjson"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// The protocol types, shared by compiled-in and external plugins.
type (
	Manifest = hiveplugin.Manifest
	BriefIn  = hiveplugin.BriefCheck
	BriefOut = hiveplugin.BriefVerdict
	Event    = hiveplugin.Event
	EventOut = hiveplugin.EventReply
	TextCtx  = hiveplugin.TextRequest
	Swarm    = hiveplugin.Swarm
)

// Plugin is every plugin. A plugin offers a capability by declaring it in its manifest and
// implementing the matching interface below.
type Plugin interface {
	Name() string
	Manifest() Manifest
}

// Commander adds top-level commands (E1).
type Commander interface {
	Commands(h Host) []*cobra.Command
}

// BriefGate checks a brief before hive task installs it (E2–E4). It may refuse it, let it pass
// with a warning, add meta.json keys and append text to the brief's reporting protocol.
type BriefGate interface {
	CheckBrief(ctx context.Context, h Host, in BriefIn) (BriefOut, error)
}

// EventSink receives the events its manifest lists (E5–E7, mail.read). A note it returns for
// drone.turn_ended goes into the subject of the drone's turn letter.
type EventSink interface {
	Handle(ctx context.Context, h Host, ev Event) (EventOut, error)
}

// JobRunner runs the periodic jobs its manifest lists (E8).
type JobRunner interface {
	RunJob(ctx context.Context, h Host, job string) error
}

// TextSource contributes text to the slots its manifest lists (E10–E12).
type TextSource interface {
	Text(ctx context.Context, h Host, tc TextCtx) (string, error)
}

// Mail is a letter a plugin sends through the core's send path.
type Mail struct {
	From    string // the sender's identity: slack-watch, clickup-sync, …
	Front   string // the front it is sent from (its coord); "" or "default" for the default front
	To      string // as hive send takes it: coord, a drone, all, <front>:coord
	Kind    string // msg unless set
	Subject string
	Body    string
	// Extra members of the letter after body, for a compiled-in plugin (peers: "peer",
	// "receipt").
	Extra []pyjson.Member
}

// Host is what the core offers a plugin.
type Host interface {
	// Send delivers m the way hive send does; an error means not every target got it.
	Send(ctx context.Context, m Mail) error
	// State reads every front, drone, meta, live status and report status (E9).
	State(ctx context.Context) (Swarm, error)
	// MetaSet writes plugin keys into a drone's meta.json, keeping every other key (E4).
	MetaSet(front, drone string, kv map[string]string) error
	// Config reads the plugin's configuration file $HIVE_DIR/<section>/config (KEY = VALUE
	// lines); a missing file is an empty map.
	Config(section string) (map[string]string, error)
	// Setting is a hive setting: the environment, else hive.conf, else def (${VAR:-def}).
	Setting(key, def string) string
	Paths() paths.Machine
	Log() *slog.Logger
}

var builtins = map[string]Plugin{}

// Register makes a compiled-in plugin available; HIVE_PLUGINS still has to name it. It is
// called from init functions and panics on a second plugin of the same name.
func Register(p Plugin) {
	if _, dup := builtins[p.Name()]; dup {
		panic("plugin: " + p.Name() + " registered twice")
	}
	builtins[p.Name()] = p
}
