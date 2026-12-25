package opencode

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// The hive-drone plugin, shipped inside the binary. hc-hive install writes it to
// $HIVE_DIR/engines/opencode/hive-drone; opencode resolves its @opencode/plugin import itself.
//
//go:embed plugin/index.ts plugin/package.json
var pluginFS embed.FS

// InstallPlugin writes the embedded plugin to <hiveDir>/engines/opencode/hive-drone. Every file is replaced
// atomically and only when its content differs.
func InstallPlugin(hiveDir string) error {
	dir := filepath.Join(hiveDir, PluginDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("cannot create %s", dir)
	}
	entries, _ := fs.ReadDir(pluginFS, "plugin")
	for _, e := range entries {
		data, _ := pluginFS.ReadFile("plugin/" + e.Name())
		p := filepath.Join(dir, e.Name())
		if old, err := os.ReadFile(p); err == nil && bytes.Equal(old, data) {
			continue
		}
		if err := tmpfile.Write(p, "."+e.Name()+".", data, 0o644); err != nil {
			return fmt.Errorf("cannot write %s", p)
		}
	}
	return nil
}
