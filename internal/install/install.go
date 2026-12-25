// Package install puts hc-hive on a machine: `hc-hive install` (RunHC), with the takeover of what a classic
// hive left there (TakeOver).
//
// Every write goes through a temporary file and a rename and happens only when the content differs, so a
// second run changes nothing.
package install

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/plugin"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// Options says what to install where.
type Options struct {
	Home    string // $HOME
	HiveDir string // what HIVE_SHARED_DIR names, "" when it is not set
	HCDir   string // hc-hive's own directory (HIVE_DIR, default ~/.hc-hive)
	Exe     string // the binary to install: normally the running one

	// AfterBinary, when set, is called once the binary is in place, and sets what the rest needs.
	AfterBinary func(*Options) error

	// Plugins are the machine's plugins, whose jobs get units; nil: none.
	Plugins *plugin.Registry

	// Completion holds the generated completion scripts, "bash" and "zsh".
	Completion map[string][]byte

	// Programs, found on PATH when empty.
	Systemctl, Zsh string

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

// BinDir holds the binary.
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
	ctx context.Context
}

func (r *run) ok(f string, a ...any)   { fmt.Fprintf(r.Out, "  ✓ "+f+"\n", a...) }
func (r *run) warn(f string, a ...any) { fmt.Fprintf(r.Err, "  ! "+f+"\n", a...) }

func (r *run) checkPath() {
	if !strings.Contains(":"+r.getenv("PATH")+":", ":"+r.BinDir()+":") {
		r.warn("%s is NOT in PATH — add to ~/.zshrc: export PATH=\"$HOME/.local/bin:$PATH\"", r.BinDir())
	}
}

// completionOf writes the generated scripts of the command cmd where the shells look on their own:
// bash-completion loads its user directory on the first Tab after the command, compinit autoloads every
// _<command> on fpath. Both scripts only ask '<command> __complete' what to offer, so they never go stale when
// the swarm changes. put writes a script.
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

func (r *run) systemctl(args ...string) (string, error) {
	out, err := exec.CommandContext(r.ctx, prog(r.Systemctl, "systemctl"), append([]string{"--user"}, args...)...).Output()
	return strings.TrimSpace(string(out)), err
}

// putFile writes data to path with mode when path does not already hold exactly that (a regular
// file with those bytes and that mode), through a temporary file and a rename. changed reports a write.
func putFile(path string, data []byte, mode os.FileMode) (changed bool, err error) {
	fi, statErr := os.Lstat(path)
	if statErr == nil && fi.Mode().IsRegular() {
		if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) && fi.Mode().Perm() == mode {
			return false, nil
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
