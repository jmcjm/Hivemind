package install

import (
	"context"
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
