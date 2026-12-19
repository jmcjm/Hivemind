package opencode

import (
	"bytes"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// The hive-drone plugin, shipped inside the binary. hive install writes it to
// $HIVE_DIR/engines/opencode/hive-drone; opencode resolves its @opencode/plugin import itself.
//
//go:embed plugin/index.ts plugin/package.json
var pluginFS embed.FS

// StampFile is the plugin directory's version stamp: the hash of the files the binary ships.
// Check compares it with the binary's own, so a hive upgraded without `hive install` refuses to
// start a drone on an older plugin.
const StampFile = "VERSION"

// pluginFiles are the plugin's files by name, sorted.
func pluginFiles() (names []string, data map[string][]byte) {
	data = map[string][]byte{}
	entries, _ := fs.ReadDir(pluginFS, "plugin")
	for _, e := range entries {
		b, _ := pluginFS.ReadFile("plugin/" + e.Name())
		names = append(names, e.Name())
		data[e.Name()] = b
	}
	sort.Strings(names)
	return names, data
}

// PluginVersion is the stamp of the embedded plugin: sha256 over each file's name and content.
func PluginVersion() string {
	names, data := pluginFiles()
	h := sha256.New()
	for _, n := range names {
		fmt.Fprintf(h, "%s\x00%d\x00", n, len(data[n]))
		h.Write(data[n])
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// InstallPlugin writes the embedded plugin and its stamp to <hiveDir>/engines/opencode/hive-drone.
// Every file is replaced atomically and only when its content differs; changed reports whether
// anything was written.
func InstallPlugin(hiveDir string) (changed bool, err error) {
	dir := filepath.Join(hiveDir, PluginDir)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return false, fmt.Errorf("cannot create %s", dir)
	}
	names, data := pluginFiles()
	data[StampFile] = []byte(PluginVersion() + "\n")
	names = append(names, StampFile) // the stamp last: a half-written install never looks current
	for _, n := range names {
		p := filepath.Join(dir, n)
		if old, err := os.ReadFile(p); err == nil && bytes.Equal(old, data[n]) {
			continue
		}
		if err := tmpfile.Write(p, "."+n+".", data[n], 0o644); err != nil {
			return changed, fmt.Errorf("cannot write %s", p)
		}
		changed = true
	}
	return changed, nil
}

// checkPlugin reports why the plugin in hiveDir cannot serve a drone: missing, or of another
// version than this binary's.
func checkPlugin(hiveDir string) error {
	dir := filepath.Join(hiveDir, PluginDir)
	if _, err := os.Stat(filepath.Join(dir, "index.ts")); err != nil {
		return fmt.Errorf("the hive-drone plugin is not installed in %s — run 'hive install'; without it an opencode drone sends no mail", dir)
	}
	stamp, err := os.ReadFile(filepath.Join(dir, StampFile))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("cannot read %s", filepath.Join(dir, StampFile))
	}
	if got := string(bytes.TrimSpace(stamp)); got != PluginVersion() {
		if got == "" {
			got = "none"
		}
		return fmt.Errorf("the hive-drone plugin in %s is version %s, this hive ships %s — run 'hive install'", dir, got, PluginVersion())
	}
	return nil
}
