// Package hivemind holds the files hc-hive carries with it and writes out on `hc-hive install`: the Herdr
// app's hive panel.
package hivemind

import "embed"

// PanelFiles are the hive panel of the Herdr app. Paths are app/hive/<name>.
//
//go:embed app/hive/main.js app/hive/mod.json app/hive/README.md
var PanelFiles embed.FS
