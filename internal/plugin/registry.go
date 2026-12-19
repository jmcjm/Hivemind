package plugin

import (
	"context"
	"encoding/json/v2"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// Timeouts of the ops: default and cap. The manifest may set its own within the cap.
const (
	opTimeout    = 5 * time.Second   // manifest, command completion
	gateTimeout  = 15 * time.Second  // brief-check: default and cap
	eventTimeout = 30 * time.Second  // event: default
	eventCap     = 120 * time.Second // event: cap, as drone-ping's clickup-sync today
	textTimeout  = 5 * time.Second
	textCap      = 10 * time.Second
	jobTimeout   = 15 * time.Minute // job: default
)

// timeoutOf is the manifest's duration s, def when it is empty or unreadable, never above max.
func timeoutOf(s string, def, max time.Duration) time.Duration {
	d := def
	if s != "" {
		if v, err := time.ParseDuration(s); err == nil && v > 0 {
			d = v
		}
	}
	return min(d, max)
}

// Problem is an enabled plugin that could not be loaded.
type Problem struct {
	Name string
	Err  error
}

func (p Problem) Error() string { return "plugin " + p.Name + ": " + p.Err.Error() }

// Registry holds the plugins HIVE_PLUGINS enables on this machine. It loads them on first use,
// so a command that never reaches a plugin runs no plugin process. The zero of a nil *Registry
// is a machine without plugins.
type Registry struct {
	cfg  *config.Config
	host Host
	// hiveBin is the hive binary a plugin calls back (HIVE_BIN).
	hiveBin string

	once     sync.Once
	plugins  []Plugin
	problems []Problem
}

// Load prepares the registry of the plugins HIVE_PLUGINS names (comma or space separated).
// Nothing is run until the registry is used.
func Load(cfg *config.Config, host Host, hiveBin string) *Registry {
	return &Registry{cfg: cfg, host: host, hiveBin: hiveBin}
}

// Names are the plugins HIVE_PLUGINS names, in its order, without repeats.
func Names(cfg *config.Config) []string {
	var out []string
	for _, n := range strings.FieldsFunc(cfg.String("HIVE_PLUGINS", ""), func(r rune) bool { return r == ',' || r == ' ' || r == '\t' }) {
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

// Host is the registry's host.
func (r *Registry) Host() Host {
	if r == nil {
		return nil
	}
	return r.host
}

// BinDir is where a machine keeps its plugin executables: $HIVE_DIR/plugins/bin.
func BinDir(hiveDir string) string { return filepath.Join(hiveDir, "plugins", "bin") }

// Find resolves an executable plugin name: $HIVE_DIR/plugins/bin/hive-<name>, else hive-<name> on
// PATH.
func Find(hiveDir, name string) (string, bool) {
	if !validName(name) {
		return "", false
	}
	p := filepath.Join(BinDir(hiveDir), "hive-"+name)
	if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
		return p, true
	}
	if p, err := exec.LookPath("hive-" + name); err == nil {
		if a, err := filepath.Abs(p); err == nil {
			p = a
		}
		return p, true
	}
	return "", false
}

func validName(n string) bool {
	if n == "" || len(n) > 32 {
		return false
	}
	for i, c := range n {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9' && i > 0, (c == '-' || c == '_') && i > 0:
		default:
			return false
		}
	}
	return true
}

// Env is what every plugin process gets on top of hive's environment.
func (r *Registry) env(name string) []string {
	return []string{"HIVE_DIR=" + r.cfg.Dir, "HIVE_BIN=" + r.hiveBin, "HIVE_PLUGIN=" + name,
		fmt.Sprintf("HIVE_PLUGIN_PROTOCOL=%d", hiveplugin.Protocol)}
}

func (r *Registry) load() {
	r.once.Do(func() {
		for _, n := range Names(r.cfg) {
			if b, ok := builtins[n]; ok {
				r.plugins = append(r.plugins, b)
				continue
			}
			x, err := r.Exec(n)
			if err != nil {
				r.problems = append(r.problems, Problem{Name: n, Err: err})
				continue
			}
			r.plugins = append(r.plugins, x)
		}
	})
}

// Exec loads the external plugin name: its executable and its manifest (from the cache when the
// executable has not changed since).
func (r *Registry) Exec(name string) (*Exec, error) {
	path, ok := Find(r.cfg.Dir, name)
	if !ok {
		return nil, fmt.Errorf("no compiled-in plugin and no executable hive-%s in %s or on PATH", name, BinDir(r.cfg.Dir))
	}
	env := r.env(name)
	m, err := r.cachedManifest(name, path, env)
	if err != nil {
		return nil, err
	}
	return &Exec{name: name, path: path, manifest: m, env: env}, nil
}

// FreshManifest asks the plugin for its manifest, past the cache, and refreshes the cache.
func (r *Registry) FreshManifest(name string) (Manifest, string, error) {
	if b, ok := builtins[name]; ok {
		return b.Manifest(), "", nil
	}
	path, ok := Find(r.cfg.Dir, name)
	if !ok {
		return Manifest{}, "", fmt.Errorf("no compiled-in plugin and no executable hive-%s in %s or on PATH", name, BinDir(r.cfg.Dir))
	}
	os.Remove(r.cacheFile(name))
	m, err := r.cachedManifest(name, path, r.env(name))
	return m, path, err
}

// cacheEntry is $HIVE_DIR/plugins/cache/<name>.json: the manifest of the executable it names,
// valid while that file keeps its size and mtime.
type cacheEntry struct {
	Path     string   `json:"path"`
	Size     int64    `json:"size"`
	MtimeNS  int64    `json:"mtime_ns"`
	Manifest Manifest `json:"manifest"`
}

func (r *Registry) cacheFile(name string) string {
	return filepath.Join(r.cfg.Dir, "plugins", "cache", name+".json")
}

func (r *Registry) cachedManifest(name, path string, env []string) (Manifest, error) {
	fi, err := os.Stat(path)
	if err != nil {
		return Manifest{}, err
	}
	cf := r.cacheFile(name)
	if b, err := os.ReadFile(cf); err == nil {
		var c cacheEntry
		if json.Unmarshal(b, &c) == nil && c.Path == path && c.Size == fi.Size() && c.MtimeNS == fi.ModTime().UnixNano() &&
			c.Manifest.Protocol == hiveplugin.Protocol && c.Manifest.Name == name {
			return c.Manifest, nil
		}
	}
	m, err := readManifest(context.Background(), name, path, env)
	if err != nil {
		return Manifest{}, err
	}
	if b, err := json.Marshal(cacheEntry{Path: path, Size: fi.Size(), MtimeNS: fi.ModTime().UnixNano(), Manifest: m}); err == nil {
		if os.MkdirAll(filepath.Dir(cf), 0o777) == nil {
			tmpfile.Write(cf, ".cache.", b, 0o644)
		}
	}
	return m, nil
}

// Plugins are the enabled plugins that loaded, in HIVE_PLUGINS order.
func (r *Registry) Plugins() []Plugin {
	if r == nil {
		return nil
	}
	r.load()
	return r.plugins
}

// Problems are the enabled plugins that did not load.
func (r *Registry) Problems() []Problem {
	if r == nil {
		return nil
	}
	r.load()
	return r.problems
}

// Get is the enabled plugin called name.
func (r *Registry) Get(name string) (Plugin, bool) {
	for _, p := range r.Plugins() {
		if p.Name() == name {
			return p, true
		}
	}
	return nil, false
}

// Enabled reports whether HIVE_PLUGINS names name.
func (r *Registry) Enabled(name string) bool {
	return r != nil && slices.Contains(Names(r.cfg), name)
}

// Subscribed reports whether an enabled plugin wants event ev.
func (r *Registry) Subscribed(ev string) bool {
	for _, p := range r.Plugins() {
		if _, ok := p.(EventSink); ok && p.Manifest().Wants(ev) {
			return true
		}
	}
	return false
}

// Strays are the executables hive-<x> in $HIVE_DIR/plugins/bin and on PATH, by name, the first
// found winning: each is the command `hive x`.
func Strays(hiveDir string) map[string]string {
	out := map[string]string{}
	dirs := append([]string{BinDir(hiveDir)}, filepath.SplitList(os.Getenv("PATH"))...)
	for _, d := range dirs {
		if d == "" {
			continue
		}
		entries, err := os.ReadDir(d)
		if err != nil {
			continue
		}
		for _, e := range entries {
			n, ok := strings.CutPrefix(e.Name(), "hive-")
			if !ok || !validName(n) {
				continue
			}
			if _, seen := out[n]; seen {
				continue
			}
			p := filepath.Join(d, e.Name())
			if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
				out[n] = p
			}
		}
	}
	return out
}
