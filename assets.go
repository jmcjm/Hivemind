// Package hivemind holds the files the hive binary carries with it and writes out on
// `hive install`: the skill's data files and the CLAUDE.md section of a non-managed install;
// and the Herdr app's hive panel, which `hc-hive install` writes out.
package hivemind

import "embed"

// SkillFiles are the data files of the skill directory that the Go hive reads next to itself
// (coord-creed.md, both settings files, the accounts example) or that a reader of the skill
// needs (SKILL.md, the coordinator's CLAUDE.md template). Paths are skill/<name>.
//
//go:embed skill/SKILL.md skill/coord-creed.md skill/coord-CLAUDE.md skill/coord-settings.json
//go:embed skill/drone-settings.json skill/accounts.conf.example
var SkillFiles embed.FS

// ClaudeMDSnippet is the section a non-managed install appends to ~/.claude/CLAUDE.md.
//
//go:embed CLAUDE-md-snippet.md
var ClaudeMDSnippet []byte

// PanelFiles are the hive panel of the Herdr app. Paths are app/hive/<name>.
//
//go:embed app/hive/main.js app/hive/mod.json app/hive/README.md
var PanelFiles embed.FS
