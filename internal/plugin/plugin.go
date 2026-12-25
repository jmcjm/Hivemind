// Package plugin runs hc-hive's plugins: executables called hive-<name> that speak exec protocol v1. It has the
// registry of those a machine enables (HIVE_PLUGINS), the calls of the protocol, and the dispatch of gates,
// events, jobs and text slots.
//
// The wire types live in pkg/hiveplugin; this package uses them as they are.
package plugin

import "github.com/jmcjm/Hivemind/pkg/hiveplugin"

// The protocol types.
type (
	Manifest = hiveplugin.Manifest
	BriefIn  = hiveplugin.BriefCheck
	BriefOut = hiveplugin.BriefVerdict
	Event    = hiveplugin.Event
	EventOut = hiveplugin.EventReply
	TextCtx  = hiveplugin.TextRequest
	Swarm    = hiveplugin.Swarm
)
