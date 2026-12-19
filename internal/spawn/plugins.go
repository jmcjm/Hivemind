package spawn

import (
	"context"
	"strings"

	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// DroneEvent is event ev about drone name of front f, as the plugins receive it.
func DroneEvent(ev string, f paths.Front, name string, data map[string]any) plugin.Event {
	return plugin.NewDroneEvent(ev, f, name, data)
}

// emit hands ev to the plugins that want it. A plugin's failure is a warning on stderr; it never
// fails the command that reported the event.
func (e *Env) emit(ctx context.Context, ev plugin.Event) {
	if e.Plugins == nil {
		return
	}
	e.Plugins.Emit(ctx, ev, e.Err)
}

// pluginText is what the plugins contribute to slot for drone name.
func (e *Env) pluginText(ctx context.Context, slot, name string) []string {
	if e.Plugins == nil {
		return nil
	}
	return e.Plugins.Text(ctx, plugin.TextCtx{Slot: slot, Drone: name, Front: e.Front.Label()})
}

// pluginTools are the tools the plugins add to a drone's deny list (slot drone.disallowed_tools).
func (e *Env) pluginTools(ctx context.Context, name string) []string {
	var out []string
	for _, t := range e.pluginText(ctx, hiveplugin.SlotDisallowedTools, name) {
		for _, s := range strings.FieldsFunc(t, func(r rune) bool { return r == ',' || r == '\n' || r == ' ' }) {
			out = append(out, s)
		}
	}
	return out
}
