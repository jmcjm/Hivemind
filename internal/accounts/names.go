package accounts

import (
	"bufio"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jmcjm/Hivemind/internal/paths"
)

// Names lists the accounts a start may take, for a Tab: "default", every `account <name>` line of
// accounts.conf, and every ~/.claude-<name>/ holding a .credentials.json; sorted, unique. Nothing
// is validated: a broken accounts.conf still names its accounts.
func Names(m paths.Machine) []string {
	seen := map[string]bool{"default": true}
	if f, err := os.Open(m.AccountsConf); err == nil {
		sc := bufio.NewScanner(f)
		for sc.Scan() {
			if w := strings.Fields(sc.Text()); len(w) >= 2 && w[0] == "account" {
				seen[w[1]] = true
			}
		}
		f.Close()
	}
	if dirs, err := filepath.Glob(filepath.Join(m.Home, ".claude-*")); err == nil {
		for _, d := range dirs {
			if fi, err := os.Stat(filepath.Join(d, ".credentials.json")); err == nil && !fi.IsDir() {
				seen[strings.TrimPrefix(filepath.Base(d), ".claude-")] = true
			}
		}
	}
	out := make([]string, 0, len(seen))
	for n := range seen {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
