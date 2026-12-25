package install

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// zshPaths is what the user's own interactive zsh says about where completion functions load from.
type zshPaths struct {
	fpath           []string
	omzHome, custom string
}

// askZsh asks the user's interactive zsh, .zshrc included, for its fpath and its oh-my-zsh paths:
// the .zshrc oh-my-zsh writes sets ZSH_CUSTOM without exporting it, so only zsh itself knows it.
// Each answer line carries a prefix, which keeps anything .zshrc prints out of it; the leading
// empty line ends a greeting that does not end in a newline. The answer goes to a file, not a
// pipe: a process .zshrc leaves in the background keeps zsh's stdout open, and reading a pipe
// would wait for it forever. A .zshrc that exits, execs or hangs (killed after 15 s) leaves
// whatever arrived before.
func askZsh(zsh, home string) zshPaths {
	f, err := os.CreateTemp("", "hive-zsh-answer-*")
	if err != nil {
		return zshPaths{}
	}
	defer os.Remove(f.Name())
	defer f.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, zsh, "-ic", `print -rl -- "" "custom:${ZSH_CUSTOM-}" "omz:${ZSH-}" "${(@)fpath/#/fpath:}"`)
	cmd.Stdout = f
	cmd.Env = append(os.Environ(), "HOME="+home)
	cmd.WaitDelay = 2 * time.Second
	_ = cmd.Run()
	data, _ := os.ReadFile(f.Name())
	var p zshPaths
	for _, line := range strings.Split(string(data), "\n") {
		switch {
		case strings.HasPrefix(line, "fpath:"):
			p.fpath = append(p.fpath, strings.TrimPrefix(line, "fpath:"))
		case strings.HasPrefix(line, "omz:") && p.omzHome == "":
			p.omzHome = strings.TrimPrefix(line, "omz:")
		case strings.HasPrefix(line, "custom:") && p.custom == "":
			p.custom = strings.TrimPrefix(line, "custom:")
		}
	}
	return p
}

func (p zshPaths) has(dir string) bool {
	for _, d := range p.fpath {
		if filepath.Clean(d) == filepath.Clean(dir) {
			return true
		}
	}
	return false
}

// completion writes the generated scripts where the shells look on their own: bash-completion loads its user
// directory on the first Tab after the command, compinit autoloads every _<command> on fpath. Both scripts only ask
// 'hc-hive __complete' what to offer, so they never go stale when the swarm changes.
func (r *run) completion() error {
	const cmd = "hc-hive"
	put := r.putCompletion()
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

// putCompletion writes a completion script unless its path holds something else than a script
// hc-hive generated, or is a symlink (a dotfile manager's): that stays as it is, with one warning.
func (r *run) putCompletion() func(path string, script []byte) error {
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
		_, err := putFile(path, script)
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
