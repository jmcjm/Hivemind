// Package install puts hive on a machine: `hive install [--managed]`.
//
// The binary carries everything it installs. It copies itself into the skill directory
// (~/.claude/skills/hivemind/hive, through ReplaceBinary, so a running watcher survives) with
// ~/.local/bin/hive a symlink to it, writes the skill's data files next to it (hive reads them
// next to its own resolved path), writes a shim under the name of every bash hook script so
// that settings files naming the scripts keep working, generates bash and zsh completion,
// renders the systemd units of the sweep and clean timers and of every `hive schedule` job, and
// creates the swarm directories and writes the hive-drone plugin opencode drones load.
//
// A plain install also does what the old install.sh did besides: checks herdr and claude, runs
// herdr's Claude Code integration, warns about herdr's own toasts and sounds, wires the
// coordinator hooks into ~/.claude/settings.json (deduplicated by hook name, see MergeSettings),
// appends the Hivemind section to ~/.claude/CLAUDE.md and gives the coordinator directory its
// CLAUDE.md template. --managed leaves all of that out: chezmoi owns those files on a managed
// machine, and its installer has checked herdr already.
//
// Every write goes through a temporary file and a rename and happens only when the content
// differs, so a second run changes nothing.
package install

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	hivemind "github.com/jmcjm/Hivemind"
	"github.com/jmcjm/Hivemind/internal/engine/opencode"
	"github.com/jmcjm/Hivemind/internal/hooks"
	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/internal/schedule"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
	"github.com/jmcjm/Hivemind/pkg/hiveplugin"
)

// Options says what to install where.
type Options struct {
	Managed bool

	Home    string // $HOME
	HiveDir string // the swarm's directory (HIVE_DIR, default ~/.herdr-hive); for RunHC what HIVE_SHARED_DIR names
	HCDir   string // RunHC: hc-hive's own directory (HIVE_DIR, default ~/.hc-hive)
	Exe     string // the hive binary to install: normally the running one

	// AfterBinary, when set, is called by RunHC once the binary is in place, and sets what the rest needs.
	AfterBinary func(*Options) error

	// Plugins are the machine's plugins: their jobs get units, their skill.doc text SKILL.local.md.
	// nil: none.
	Plugins *plugin.Registry

	// Completion holds the generated completion scripts, "bash" and "zsh".
	Completion map[string][]byte

	// Programs, found on PATH when empty.
	Systemctl, Herdr, Claude, Zsh string

	// Getenv reads the environment (XDG_DATA_HOME, XDG_CONFIG_HOME, PATH, ...); os.Getenv when nil.
	Getenv func(string) string

	Out, Err io.Writer
	Now      func() time.Time
}

func (o *Options) getenv(k string) string {
	if o.Getenv != nil {
		return o.Getenv(k)
	}
	return os.Getenv(k)
}

func prog(name, def string) string {
	if name != "" {
		return name
	}
	return def
}

// SkillDir is where the binary and its data files go.
func (o *Options) SkillDir() string { return filepath.Join(o.Home, ".claude", "skills", "hivemind") }

// BinDir holds the hive symlink on PATH.
func (o *Options) BinDir() string { return filepath.Join(o.Home, ".local", "bin") }

func (o *Options) dataHome() string {
	if x := o.getenv("XDG_DATA_HOME"); x != "" {
		return x
	}
	return filepath.Join(o.Home, ".local", "share")
}

func (o *Options) unitDir() string {
	if x := o.getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "systemd", "user")
	}
	return filepath.Join(o.Home, ".config", "systemd", "user")
}

type run struct {
	*Options
	ctx        context.Context
	stamp      string
	failed     bool
	staleUnits bool
}

func (r *run) ok(f string, a ...any)   { fmt.Fprintf(r.Out, "  ✓ "+f+"\n", a...) }
func (r *run) warn(f string, a ...any) { fmt.Fprintf(r.Err, "  ! "+f+"\n", a...) }
func (r *run) step(f string, a ...any) { fmt.Fprintf(r.Out, "== "+f+" ==\n", a...) }

// backupSuffix is what a plain install appends to a file it replaces; a managed install keeps no
// copies (chezmoi has the history).
func (r *run) backupSuffix() string {
	if r.Managed {
		return ""
	}
	return ".bak-" + r.stamp
}

// Run installs. It stops at the first step that cannot go on (no herdr on a plain install, a file
// it cannot write) and returns that error; warnings only print.
func Run(ctx context.Context, o Options) error {
	if o.Home == "" {
		return errors.New("install: no home directory")
	}
	if o.Exe == "" {
		return errors.New("install: no hive binary to install")
	}
	now := time.Now
	if o.Now != nil {
		now = o.Now
	}
	r := &run{Options: &o, ctx: ctx, stamp: now().Format("20060102-150405")}
	steps := []struct {
		title   string
		managed bool // also on a managed install
		fn      func() error
	}{
		{"requirements", false, r.requirements},
		// The binary goes first: the shims of skillFiles exec ~/.local/bin/hive, and while that is
		// still the bash hive (which has no `hook` command) every hook on the machine would do
		// nothing. A failed replace stops the run before any shim is written.
		{"hive in PATH", true, r.binary},
		{"skill files", true, r.skillFiles},
		{"opencode drone plugin", true, r.opencodePlugin},
		{"Tab completion", true, r.completion},
		{"herdr ↔ Claude Code integration", false, r.herdrIntegration},
		{"alerts for the human", false, r.alerts},
		{"coordinator hooks", false, r.settings},
		{"systemd timers", true, r.units},
		{"CLAUDE.md entry", false, r.claudeMD},
		{"verification", true, r.verify},
	}
	var todo []int
	for i, s := range steps {
		if s.managed || !o.Managed {
			todo = append(todo, i)
		}
	}
	for n, i := range todo {
		r.step("%d/%d %s", n+1, len(todo), steps[i].title)
		if err := steps[i].fn(); err != nil {
			return err
		}
	}
	return nil
}

func (r *run) requirements() error {
	herdr, err := exec.LookPath(prog(r.Herdr, "herdr"))
	if err != nil {
		return errors.New("herdr missing — install it from https://herdr.dev and run hive install again")
	}
	if _, err := exec.LookPath(prog(r.Claude, "claude")); err != nil {
		return errors.New("claude missing (Claude Code CLI)")
	}
	out, _ := exec.CommandContext(r.ctx, herdr, "--version").Output()
	ver := ""
	if f := strings.Fields(string(out)); len(f) >= 2 {
		ver = f[1]
	}
	r.ok("herdr %s", ver)
	mm := ver
	if parts := strings.SplitN(ver, ".", 3); len(parts) >= 2 {
		mm = parts[0] + "." + parts[1]
	}
	switch mm {
	case "0.8", "0.9":
	case "0.7":
		return errors.New("herdr 0.7.x will not work with this version (no agent prompt / agent start into an existing pane) — update herdr")
	default:
		r.warn("tested on herdr 0.8.x and 0.9.x — on another version check the 'herdr technicalities' section in SKILL.md")
	}
	if _, err := exec.LookPath("tmux"); err != nil {
		r.warn("tmux missing — optional, needed only to read account limits ('hive accounts --refresh' and the account pick)")
	}
	// A newer client refuses an older running server (protocol_mismatch) until it restarts.
	status, _ := exec.CommandContext(r.ctx, herdr, "status", "server").Output()
	if bytes.Contains(status, []byte("status: running")) {
		if exec.CommandContext(r.ctx, herdr, "workspace", "list").Run() == nil {
			r.ok("herdr server reachable")
		} else {
			r.warn("the running herdr server rejects this client (older than the client?) — hive will not work until it restarts: 'herdr server stop' (ends every pane process), then 'herdr'")
		}
	} else {
		r.warn("herdr server not running — start it ('herdr') before the smoke test")
	}
	return nil
}

func (r *run) skillFiles() error {
	dir := r.SkillDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	var changed []string
	err := fs.WalkDir(hivemind.SkillFiles, "skill", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := hivemind.SkillFiles.ReadFile(p)
		if err != nil {
			return err
		}
		name := filepath.Base(p)
		c, err := putFile(filepath.Join(dir, name), data, 0o644, r.backupSuffix())
		if c {
			changed = append(changed, name)
		}
		return err
	})
	if err != nil {
		return err
	}
	// The bash hook scripts become shims of `hive hook <name>`: every settings file that names a
	// script (chezmoi's, drone-settings.json, coord-settings.json) runs the Go hook through it.
	for _, s := range hooks.ScriptNames {
		c, err := putFile(filepath.Join(dir, s), hooks.Shim(s, "$HOME/.local/bin/hive"), 0o755, r.backupSuffix())
		if err != nil {
			return err
		}
		if c {
			changed = append(changed, s)
		}
	}
	// The machine's additions to the skill: the site's text/skill.doc.md and the plugins' texts,
	// as SKILL.local.md, which SKILL.md points at. Nothing to add: no file.
	local := filepath.Join(dir, "SKILL.local.md")
	if doc := r.Plugins.Slot(r.ctx, r.HiveDir, plugin.TextCtx{Slot: hiveplugin.SlotSkillDoc}); doc != "" {
		c, err := putFile(local, []byte(doc+"\n"), 0o644, "")
		if err != nil {
			return err
		}
		if c {
			changed = append(changed, "SKILL.local.md")
		}
	} else if os.Remove(local) == nil {
		changed = append(changed, "SKILL.local.md (removed)")
	}
	if len(changed) > 0 {
		r.ok("skill in %s (%d file(s) written)", dir, len(changed))
	} else {
		r.ok("skill in %s (unchanged)", dir)
	}
	return nil
}

// opencodePlugin writes the hive-drone plugin opencode drones load: without it, or with another
// version's, spawning an opencode drone is refused. It is written whether or not opencode is on
// this machine, so installing opencode later needs no second hive install.
func (r *run) opencodePlugin() error {
	changed, err := opencode.InstallPlugin(r.HiveDir)
	if err != nil {
		return err
	}
	dir := filepath.Join(r.HiveDir, opencode.PluginDir)
	if changed {
		r.ok("opencode drone plugin in %s (version %s)", dir, opencode.PluginVersion())
	} else {
		r.ok("opencode drone plugin in %s (unchanged)", dir)
	}
	return nil
}

func (r *run) binary() error {
	dst := filepath.Join(r.SkillDir(), "hive")
	if !r.Managed {
		// A bash hive being replaced is kept, as install.sh kept every file it replaced.
		if fi, err := os.Lstat(dst); err == nil && fi.Mode().IsRegular() && !same(r.Exe, dst) {
			if old, err := os.ReadFile(dst); err == nil && bytes.HasPrefix(old, []byte("#!")) {
				_ = os.WriteFile(dst+r.backupSuffix(), old, 0o644)
			}
		}
	}
	c, err := ReplaceBinary(r.Exe, dst)
	if err != nil {
		return fmt.Errorf("cannot install the binary as %s: %v", dst, err)
	}
	if c {
		r.ok("binary %s", dst)
	} else {
		r.ok("binary %s (unchanged)", dst)
	}
	link := filepath.Join(r.BinDir(), "hive")
	if _, err := Symlink(dst, link); err != nil {
		return fmt.Errorf("cannot link %s: %v", link, err)
	}
	r.ok("symlink %s", link)
	r.checkPath()
	return nil
}

func (r *run) checkPath() {
	if !strings.Contains(":"+r.getenv("PATH")+":", ":"+r.BinDir()+":") {
		r.warn("%s is NOT in PATH — add to ~/.zshrc: export PATH=\"$HOME/.local/bin:$PATH\"", r.BinDir())
	}
}

// completion writes the generated scripts where the shells look on their own: bash-completion
// loads its user directory on the first Tab after the command, compinit autoloads every _<command> on
// fpath. Both scripts only ask '<command> __complete' what to offer, so they never go stale when the
// swarm changes. The files replace the hand-written ones of the bash hive.
func (r *run) completion() error {
	return r.completionOf("hive", func(path string, script []byte) error {
		_, err := putFile(path, script, 0o644, "")
		return err
	})
}

// completionOf is completion for the command cmd, hive or hc-hive (see RunHC); put writes a script.
func (r *run) completionOf(cmd string, put func(path string, script []byte) error) error {
	data := r.dataHome()
	bashFile := filepath.Join(data, "bash-completion", "completions", cmd)
	if err := os.MkdirAll(filepath.Dir(bashFile), 0o755); err != nil {
		return err
	}
	if err := put(bashFile, r.Completion["bash"]); err != nil {
		return err
	}
	r.ok("bash completion in %s (needs the bash-completion package)", bashFile)

	fnDir := filepath.Join(data, "zsh", "site-functions")
	if err := os.MkdirAll(fnDir, 0o755); err != nil {
		return err
	}
	zshScript := r.Completion["zsh"]
	if err := put(filepath.Join(fnDir, "_"+cmd), zshScript); err != nil {
		return err
	}
	zsh, err := exec.LookPath(prog(r.Zsh, "zsh"))
	if err != nil {
		r.ok("zsh completion in %s/_%s", fnDir, cmd)
		return nil
	}
	p := askZsh(zsh, r.Home)
	omzHome := p.omzHome
	if omzHome == "" {
		if omzHome = r.getenv("ZSH"); omzHome == "" {
			omzHome = filepath.Join(r.Home, ".oh-my-zsh")
		}
	}
	omzDst := filepath.Join(omzHome, "custom", "completions")
	if p.custom != "" {
		omzDst = filepath.Join(p.custom, "completions")
	}
	hint := fmt.Sprintf("add before compinit in ~/.zshrc: fpath=(\"%s\" $fpath)", fnDir)
	// A copy an earlier install left in oh-my-zsh is refreshed every time, so it never goes stale.
	if fi, err := os.Stat(filepath.Join(omzDst, "_"+cmd)); err == nil && fi.Mode().IsRegular() {
		if err := put(filepath.Join(omzDst, "_"+cmd), zshScript); err != nil {
			return err
		}
	}
	switch {
	case p.has(fnDir):
		r.ok("zsh completion in %s/_%s", fnDir, cmd)
	case isDir(omzHome):
		if err := os.MkdirAll(omzDst, 0o755); err != nil {
			return err
		}
		if err := put(filepath.Join(omzDst, "_"+cmd), zshScript); err != nil {
			return err
		}
		if p.has(omzDst) {
			r.ok("zsh completion in %s/_%s (oh-my-zsh; %s is not on fpath)", omzDst, cmd, fnDir)
		} else {
			r.warn("zsh completion is in %s/_%s and %s/_%s, but zsh's fpath has neither — %s", omzDst, cmd, fnDir, cmd, hint)
		}
	default:
		r.warn("zsh completion is in %s/_%s, which is not on fpath — %s", fnDir, cmd, hint)
	}
	return nil
}

// herdrIntegration: herdr's SessionStart hook reports session_id and transcript to herdr; hive
// revive and the coordinator scoping depend on it.
func (r *run) herdrIntegration() error {
	settings := filepath.Join(r.Home, ".claude", "settings.json")
	if data, err := os.ReadFile(settings); err == nil {
		_ = os.WriteFile(settings+".bak-"+r.stamp, data, 0o600)
	}
	herdr := prog(r.Herdr, "herdr")
	if err := exec.CommandContext(r.ctx, herdr, "integration", "install", "claude").Run(); err != nil {
		return errors.New("herdr integration install claude failed")
	}
	out, _ := exec.CommandContext(r.ctx, herdr, "integration", "status").Output()
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "claude: current") {
			r.ok("claude integration active (settings.json backup: settings.json.bak-%s)", r.stamp)
			return nil
		}
	}
	return errors.New("the claude integration of herdr does not report as active")
}

// alerts: hive alerts the human only when nobody hears coord mail. herdr's own toasts and sounds
// would announce every turn every drone ends; hive never turns them on, and only warns.
func (r *run) alerts() error {
	cfg := r.getenv("HERDR_CONFIG_PATH")
	if cfg == "" {
		x := r.getenv("XDG_CONFIG_HOME")
		if x == "" {
			x = filepath.Join(r.Home, ".config")
		}
		cfg = filepath.Join(x, "herdr", "config.toml")
	}
	reload := "then 'herdr server reload-config' for a running server"
	toast, sound, ok := HerdrPings(cfg)
	switch {
	case !ok:
		r.warn("could not read [ui.toast] delivery from %s", cfg)
	case toast == "off":
		r.ok("herdr toasts off — drones end their turns without a desktop notification")
	default:
		r.warn("herdr toasts are on ([ui.toast] delivery = %q in %s): herdr notifies you of every turn every drone ends and cannot exempt drone panes. hive does not need them — set delivery = \"off\", %s", toast, cfg, reload)
	}
	if ok {
		if sound {
			r.warn("herdr plays a sound for every turn every drone ends (background workspaces) — [ui.sound] enabled = false, or [ui.sound.agents] claude = \"off\", in %s silences it, %s", cfg, reload)
		} else {
			r.ok("herdr sounds off for Claude Code agents")
		}
	}
	if n, err := exec.LookPath("notify-send"); err == nil {
		r.ok("desktop notifier for hive's alerts: %s", n)
	} else if n, err := exec.LookPath("osascript"); err == nil {
		r.ok("desktop notifier for hive's alerts: %s", n)
	} else {
		r.warn("no desktop notifier (notify-send or osascript) — the alert for mail nobody hears can only be a herdr toast. Install libnotify (notify-send)")
	}
	return nil
}

func (r *run) settings() error {
	path := filepath.Join(r.Home, ".claude", "settings.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	res, err := mergeSettingsFile(path, path+".bak-hook-"+r.stamp)
	if err != nil {
		return fmt.Errorf("failed to update the coordinator hooks: %v", err)
	}
	if res.Changed {
		r.ok("coordinator hooks — %s (backup: settings.json.bak-hook-%s)", res, r.stamp)
	} else {
		r.ok("coordinator hooks — %s", res)
	}
	return nil
}

func (r *run) systemctl(args ...string) (string, error) {
	out, err := exec.CommandContext(r.ctx, prog(r.Systemctl, "systemctl"), append([]string{"--user"}, args...)...).Output()
	return strings.TrimSpace(string(out)), err
}

// units renders the timers' units, every schedule job's units, and enables the timers. Without a
// systemd user session it says how to schedule the sweep by hand.
func (r *run) units() error {
	state, _ := r.systemctl("is-system-running")
	switch state {
	case "", "offline", "unknown":
		r.warn("no systemd user session — timers not installed. Schedule the sweep yourself, with the session bus or its alerts cannot reach the desktop: */5 * * * * DBUS_SESSION_BUS_ADDRESS=unix:path=/run/user/%d/bus %s sweep", os.Getuid(), filepath.Join(r.SkillDir(), "hive"))
		return nil
	}
	dir := r.unitDir()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	exe := filepath.Join(r.SkillDir(), "hive")
	reload := false
	put := func(name string, data []byte) error {
		c, err := putFile(filepath.Join(dir, name), data, 0o644, "")
		reload = reload || c
		return err
	}
	tus := timerUnits(r.Home, r.HiveDir, exe)
	for _, t := range tus {
		if err := put(t.name+".service", []byte(t.service)); err != nil {
			return err
		}
		if err := put(t.name+".timer", []byte(t.timer)); err != nil {
			return err
		}
	}
	sch := &schedule.Scheduler{Dir: filepath.Join(r.HiveDir, "schedule"), Hive: exe, HiveDir: r.HiveDir}
	jobs := 0
	for _, n := range sch.Names() {
		j, err := sch.Load(n)
		if err != nil {
			r.warn("schedule job %s: %v — its units are left as they are", n, err)
			continue
		}
		svc, tmr := sch.UnitFiles(*j)
		if _, err := os.Stat(filepath.Join(dir, schedule.Unit(n)+".timer")); err != nil {
			continue // removed or never installed: not brought back
		}
		if err := put(schedule.Unit(n)+".service", svc); err != nil {
			return err
		}
		if err := put(schedule.Unit(n)+".timer", tmr); err != nil {
			return err
		}
		jobs++
	}
	// The bash hive's ClickUp safety net: ClickUp is the external plugin hive-clickup now, and
	// its timer stays only where ClickUp is configured.
	clickupPlugin := r.Plugins.Enabled("clickup")
	if _, err := os.Stat(filepath.Join(r.HiveDir, "clickup", "config")); errors.Is(err, os.ErrNotExist) && !clickupPlugin {
		if _, err := os.Stat(filepath.Join(dir, "hive-clickup-sync.timer")); err == nil {
			r.systemctl("disable", "--now", "hive-clickup-sync.timer")
			os.Remove(filepath.Join(dir, "hive-clickup-sync.timer"))
			os.Remove(filepath.Join(dir, "hive-clickup-sync.service"))
			reload = true
			r.ok("hive-clickup-sync.timer removed (no ClickUp config in %s)", filepath.Join(r.HiveDir, "clickup"))
		}
	}
	// The jobs of the enabled plugins: hive-<plugin>-<job>.service/.timer. Units of a job that is
	// gone (its plugin disabled, the job dropped from its manifest) are disabled and removed.
	pluginTimers, err := r.pluginUnits(dir, exe, put)
	if err != nil {
		return err
	}
	reload = reload || r.staleUnits
	if reload {
		if _, err := r.systemctl("daemon-reload"); err != nil {
			r.warn("systemctl --user daemon-reload failed: %v", err)
		}
	}
	for _, t := range tus {
		if t.needsHiveConf {
			if _, err := os.Stat(filepath.Join(r.HiveDir, "hive.conf")); err != nil {
				r.warn("%s.timer not enabled: no %s (without it hive clean deletes for real; HIVE_CLEAN_TIMER=dry-run there only lists)", t.name, filepath.Join(r.HiveDir, "hive.conf"))
				continue
			}
		}
		if _, err := r.systemctl("is-enabled", "-q", t.name+".timer"); err == nil {
			r.ok("%s.timer active (%s)", t.name, t.enabledMessage)
			continue
		}
		if _, err := r.systemctl("enable", "--now", t.name+".timer"); err != nil {
			r.warn("could not enable %s.timer — run: systemctl --user enable --now %s.timer", t.name, t.name)
			continue
		}
		r.ok("%s.timer enabled (%s)", t.name, t.enabledMessage)
	}
	if jobs > 0 {
		r.ok("%d schedule job(s) run %s", jobs, exe)
	}
	for _, t := range pluginTimers {
		if _, err := r.systemctl("enable", "--now", t); err != nil {
			r.warn("could not enable %s — run: systemctl --user enable --now %s", t, t)
			continue
		}
		r.ok("%s enabled (plugin job)", t)
	}
	return nil
}

// pluginUnits writes the units of the enabled plugins' jobs and returns their timers; it removes
// the units of plugin jobs no longer there (r.staleUnits then says a reload is due).
func (r *run) pluginUnits(dir, exe string, put func(string, []byte) error) ([]string, error) {
	for _, p := range r.Plugins.Problems() {
		r.warn("%s — its jobs' units are left as they are", p)
	}
	want := map[string]bool{}
	var timers []string
	for _, u := range r.Plugins.JobUnits(plugin.UnitStyle{Prefix: "hive-", Mark: plugin.UnitPrefix, Exe: unitPath(r.Home, exe), Env: unitPATH}) {
		want[u.Name] = true
		if err := put(u.Name, []byte(u.Content)); err != nil {
			return nil, err
		}
		if strings.HasSuffix(u.Name, ".timer") {
			timers = append(timers, u.Name)
		}
	}
	broken := map[string]bool{}
	for _, p := range r.Plugins.Problems() {
		broken[p.Name] = true
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		n := e.Name()
		if want[n] || !strings.HasPrefix(n, "hive-") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil || !bytes.HasPrefix(b, []byte(plugin.UnitPrefix)) {
			continue
		}
		// A plugin that did not load keeps its units: a broken binary must not cost the timers.
		owner, _, _ := strings.Cut(strings.TrimPrefix(string(b), plugin.UnitPrefix), " ")
		if broken[owner] {
			continue
		}
		if strings.HasSuffix(n, ".timer") {
			r.systemctl("disable", "--now", n)
		}
		if os.Remove(filepath.Join(dir, n)) == nil {
			r.staleUnits = true
			r.ok("%s removed (its plugin job is gone)", n)
		}
	}
	return timers, nil
}

func (r *run) claudeMD() error {
	path := filepath.Join(r.Home, ".claude", "CLAUDE.md")
	cur, err := os.ReadFile(path)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if bytes.Contains(cur, []byte("## Hivemind — commanding a swarm of agents in herdr")) ||
		bytes.Contains(cur, []byte("## Hivemind — dowodzenie rojem agentów w herdr")) {
		if bytes.Contains(cur, []byte(`Monitor(command: "hive watch"`)) {
			r.warn("the Hivemind section in %s still arms a Monitor, which is no longer needed — update it from CLAUDE-md-snippet.md (hive install never rewrites it)", path)
		} else {
			r.ok("Hivemind section already present — skipping")
		}
		return nil
	}
	var out []byte
	if err == nil {
		_ = os.WriteFile(path+".bak-"+r.stamp, cur, 0o600)
		out = append(append(out, cur...), '\n')
	}
	out = append(out, hivemind.ClaudeMDSnippet...)
	if _, err := putFile(path, out, 0o644, ""); err != nil {
		return err
	}
	r.ok("Hivemind section appended to %s", path)
	return nil
}

func (r *run) verify() error {
	exe := filepath.Join(r.SkillDir(), "hive")
	out, err := exec.CommandContext(r.ctx, exe, "version").Output()
	if err != nil {
		return fmt.Errorf("the installed %s does not start: %v", exe, err)
	}
	r.ok("%s", strings.TrimSpace(string(out)))
	for _, d := range []string{"drones", "mail", "rules", "coord"} {
		if err := os.MkdirAll(filepath.Join(r.HiveDir, d), 0o755); err != nil {
			return err
		}
	}
	r.ok("swarm directories ready in %s", r.HiveDir)
	coordMD := filepath.Join(r.HiveDir, "coord", "CLAUDE.md")
	if !r.Managed {
		if _, err := os.Lstat(coordMD); err == nil {
			r.ok("coordinator CLAUDE.md already present — left as it is")
		} else {
			data, _ := hivemind.SkillFiles.ReadFile("skill/coord-CLAUDE.md")
			if err := os.WriteFile(coordMD, data, 0o644); err != nil {
				return err
			}
			r.ok("coordinator CLAUDE.md template in %s", filepath.Dir(coordMD))
		}
	}
	// Homes written before the mail listener tell the coordinator to arm a Monitor. They are the user's.
	mds, _ := filepath.Glob(filepath.Join(r.HiveDir, "coord", "*", "CLAUDE.md"))
	for _, f := range append([]string{coordMD}, mds...) {
		if data, err := os.ReadFile(f); err == nil && bytes.Contains(data, []byte(`Monitor(command: "hive`)) {
			r.warn("%s still tells the coordinator to arm a Monitor for mail — remove those lines, mail wakes it by itself now", f)
		}
	}
	return nil
}

// putFile writes data to path with mode when path does not already hold exactly that (a regular
// file with those bytes and that mode), through a temporary file and a rename. A differing file
// is first kept as path+backup when backup is not empty. changed reports a write.
func putFile(path string, data []byte, mode os.FileMode, backup string) (changed bool, err error) {
	fi, statErr := os.Lstat(path)
	if statErr == nil && fi.Mode().IsRegular() {
		if old, err := os.ReadFile(path); err == nil {
			if bytes.Equal(old, data) && fi.Mode().Perm() == mode {
				return false, nil
			}
			if backup != "" && !bytes.Equal(old, data) {
				if err := os.WriteFile(path+backup, old, fi.Mode().Perm()); err != nil {
					return false, err
				}
			}
		}
	}
	if err := tmpfile.Write(path, "."+filepath.Base(path)+".", data, mode); err != nil {
		return false, err
	}
	return true, nil
}

func isDir(p string) bool {
	fi, err := os.Stat(p)
	return err == nil && fi.IsDir()
}

// Stage writes a test stage into dir: what tests/lib/env.sh calls a skill directory for a compiled
// hive. It holds the binary exe as dir/hive, the embedded data files, and a shim per hook script
// that execs the hive next to itself (the suites run with a throwaway HOME, where no hive is
// installed). The release workflow runs the parity suites against such a stage.
func Stage(exe, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if _, err := ReplaceBinary(exe, filepath.Join(dir, "hive")); err != nil {
		return err
	}
	err := fs.WalkDir(hivemind.SkillFiles, "skill", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := hivemind.SkillFiles.ReadFile(p)
		if err == nil {
			_, err = putFile(filepath.Join(dir, filepath.Base(p)), data, 0o644, "")
		}
		return err
	})
	if err != nil {
		return err
	}
	for _, s := range hooks.ScriptNames {
		if _, err := putFile(filepath.Join(dir, s), hooks.Shim(s, ""), 0o755, ""); err != nil {
			return err
		}
	}
	return nil
}
