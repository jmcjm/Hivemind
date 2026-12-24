package install

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	hivemind "github.com/jmcjm/Hivemind"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// testedHC is the hc release the sandbox suite runs against (tests/hc-hive/fetch.sh).
const testedHC = "0.1.23"

// panelRecord, in the panel's directory, holds the sha256 of every file install wrote there: a
// file that no longer matches it was edited by the user. The app ignores hidden files.
const panelRecord = ".hc-hive-install"

// RunHC is `hc-hive install`: the binary as ~/.local/bin/hc-hive, with the one it replaces kept as
// hc-hive.prev, bash and zsh completion, the hive panel of the Herdr app where the app is set up,
// the directory shared with hive (HiveDir) if there is none, and the systemd units (hcunits.go). It
// reads Home, HiveDir, HCDir, Exe, Plugins, Completion, Systemctl, Zsh, Getenv, Out and Err.
//
// The rest needs no install: hc-hive writes its settings files, prompts and directories itself
// when it starts a coordinator or a drone, and its hooks ride in those settings files, so nothing
// of the user's (or of a dotfile manager's) is edited.
func RunHC(ctx context.Context, o Options) error {
	if o.Home == "" {
		return errors.New("no home directory")
	}
	r := &run{Options: &o, ctx: ctx}
	if err := r.hcBinary(); err != nil {
		return err
	}
	if err := r.completionOf("hc-hive", r.hcCompletion()); err != nil {
		return err
	}
	if err := r.panel(); err != nil {
		return err
	}
	// The gate, the rule blocks and accounts.conf are shared with hive, whose install makes their
	// directory; without hive nobody does, and the gate cannot take its lock.
	if err := os.MkdirAll(r.HiveDir, 0o755); err != nil {
		return err
	}
	if err := r.hcUnits(); err != nil {
		return err
	}
	r.hcRequirements()
	return nil
}

func (r *run) hcBinary() error {
	dst := filepath.Join(r.BinDir(), "hc-hive")
	prev := dst + ".prev"
	if err := os.MkdirAll(r.BinDir(), 0o755); err != nil {
		return err
	}
	// One install at a time, so the temporary files found here are of one that was killed.
	dir, err := os.Open(r.BinDir())
	if err != nil {
		return err
	}
	defer dir.Close()
	if err := syscall.Flock(int(dir.Fd()), syscall.LOCK_EX); err != nil {
		return fmt.Errorf("cannot lock %s: %v", r.BinDir(), err)
	}
	orphans, _ := filepath.Glob(filepath.Join(r.BinDir(), ".hc-hive.*new-*"))
	for _, f := range orphans {
		os.Remove(f)
	}

	data, err := os.ReadFile(r.Exe)
	if err != nil {
		return err
	}
	cur, err := os.ReadFile(dst)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("cannot keep the installed binary: %v", err)
	}
	keep := err == nil && !bytes.Equal(cur, data)
	// .prev is a copy, also of a binary behind a symlink. It is written before the swap, so an
	// install killed between the two is finished by the next one; only a rollback, whose source
	// is .prev itself, writes it after.
	rollback := same(r.Exe, prev)
	keepPrev := func() error {
		if err := tmpfile.Write(prev, ".hc-hive.prev.new-", cur, 0o755); err != nil {
			return fmt.Errorf("cannot keep the previous binary: %v", err)
		}
		return nil
	}
	if keep && !rollback {
		if err := keepPrev(); err != nil {
			return err
		}
	}
	changed, err := ReplaceBinary(r.Exe, dst)
	if err != nil {
		return fmt.Errorf("cannot install the binary as %s: %v", dst, err)
	}
	if keep && rollback {
		if err := keepPrev(); err != nil {
			return err
		}
	}
	switch {
	case keep:
		r.ok("binary %s (the previous one is %s)", dst, prev)
	case changed:
		r.ok("binary %s", dst)
	default:
		r.ok("binary %s (unchanged)", dst)
	}
	r.checkPath()
	return nil
}

// hcCompletion writes a completion script unless its path holds something else than a script
// hc-hive generated, or is a symlink (a dotfile manager's): that stays as it is, with one warning.
func (r *run) hcCompletion() func(path string, script []byte) error {
	warned := map[string]bool{}
	return func(path string, script []byte) error {
		if fi, err := os.Lstat(path); err == nil {
			cur, _ := os.ReadFile(path)
			if bytes.Equal(cur, script) {
				return nil
			}
			if !fi.Mode().IsRegular() || !bytes.HasPrefix(cur, generatedHead(script)) {
				if !warned[path] {
					r.warn("%s is not a script hc-hive generated: left as it is (delete it and install again for the shipped one)", path)
				}
				warned[path] = true
				return nil
			}
		}
		_, err := putFile(path, script, 0o644, "")
		return err
	}
}

// generatedHead is a generated script up to the line that names what it is ("# bash completion V2
// for hc-hive"), the same in every version.
func generatedHead(script []byte) []byte {
	const name = " for hc-hive "
	i := bytes.Index(script, []byte(name))
	if i < 0 {
		return script
	}
	return script[:i+len(name)]
}

// panel writes app/hive into the app's mods. A file the user edited stays as it is.
func (r *run) panel() error {
	app := r.getenv("HERDR_APP_HOME")
	if app == "" {
		app = filepath.Join(r.Home, ".config", "herdr-app")
	}
	if !isDir(app) {
		r.ok("no Herdr app here (%s): its hive panel is left out", app)
		return nil
	}
	dir := filepath.Join(app, "mods", "hive")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	record, _ := os.ReadFile(filepath.Join(dir, panelRecord))
	ours := map[string]string{}
	for _, l := range strings.Split(string(record), "\n") {
		if sum, name, ok := strings.Cut(l, "  "); ok {
			ours[name] = sum
		}
	}
	files, err := fs.ReadDir(hivemind.PanelFiles, "app/hive")
	if err != nil {
		return err
	}
	var next bytes.Buffer
	written := 0
	for _, f := range files {
		data, err := hivemind.PanelFiles.ReadFile("app/hive/" + f.Name())
		if err != nil {
			return err
		}
		path := filepath.Join(dir, f.Name())
		cur, err := os.ReadFile(path)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		sum := fmt.Sprintf("%x", sha256.Sum256(data))
		switch {
		case err == nil && bytes.Equal(cur, data):
		case err == nil && fmt.Sprintf("%x", sha256.Sum256(cur)) != ours[f.Name()]:
			r.warn("%s is not as hc-hive installed it: left as it is (delete it and install again for the shipped one)", path)
			sum = ours[f.Name()]
		default:
			if _, err := putFile(path, data, 0o644, ""); err != nil {
				return err
			}
			written++
		}
		if sum != "" {
			fmt.Fprintf(&next, "%s  %s\n", sum, f.Name())
		}
	}
	if _, err := putFile(filepath.Join(dir, panelRecord), next.Bytes(), 0o644, ""); err != nil {
		return err
	}
	r.ok("app panel in %s (%d file(s) written)", dir, written)
	return nil
}

// hcRequirements only warns: the files are in place whatever is installed after them.
func (r *run) hcRequirements() {
	if _, err := exec.LookPath("claude"); err != nil {
		r.warn("claude (Claude Code) is not in PATH: hc-hive starts its sessions with it")
	}
	hc, err := exec.LookPath("hc")
	if err != nil {
		r.warn("hc (herdr-core) is not in PATH: hc-hive needs it, %s or newer", testedHC)
		return
	}
	ctx, cancel := context.WithTimeout(r.ctx, 10*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, hc, "--version").Output()
	ver := strings.TrimPrefix(strings.TrimSpace(string(out)), "hc ")
	switch {
	case err != nil:
		r.warn("hc --version failed: %v", err)
	case olderVersion(ver, testedHC):
		r.warn("hc %s is older than %s, the oldest hc-hive is tested with: update it", ver, testedHC)
	default:
		r.ok("hc %s", ver)
	}
}

// olderVersion compares dotted versions number by number; what is no number counts as 0.
func olderVersion(a, b string) bool {
	as, bs := strings.Split(a, "."), strings.Split(b, ".")
	for i := range bs {
		x, y := 0, 0
		if i < len(as) {
			x, _ = strconv.Atoi(as[i])
		}
		y, _ = strconv.Atoi(bs[i])
		if x != y {
			return x < y
		}
	}
	return false
}
