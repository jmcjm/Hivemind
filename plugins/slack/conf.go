package slack

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/jmcjm/Hivemind/internal/pytext"
)

// The files the watch reads and writes, all under $HIVE_DIR. Their names and formats are the ones
// the shell watch used, so a machine switches over without losing its place.
const (
	confName  = "slack-watch.conf"     // what to watch
	marksName = "slack-watch-last.txt" // '<key> <ts> [front]' per line
	workName  = "slack-watch"          // the state directory, mode 700
)

// Defaults of the tunables.
const (
	defaultModel       = "haiku"
	defaultCommand     = "claude"
	defaultFailLimit   = 3
	defaultOKLimit     = 2
	defaultReadTimeout = 300 // seconds the reads of one run may take, both readers together
	defaultKillAfter   = 20  // seconds a reader that ignores SIGTERM is given before SIGKILL
	tsAhead            = 30  // seconds a ts may be ahead of this machine's clock
	threadLookback     = 7 * 86400
	threadsMax         = 10
)

// dm is one 'dm <name> <channel> [front]' line.
type dm struct {
	Name    string
	Channel string
}

// Settings is slack-watch.conf.
//
//	dm <name> <channel id> [front]   a conversation to watch
//	self <user id>                   the owner: their own messages are never mailed
//	model <alias>                    the reader's model (default haiku)
//	command <path>                   the reader's executable (default claude)
//	account <name>                   the Claude Code account the reader runs on: default, or a
//	                                 named one at ~/.claude-<name>; unset: the job's own
//	fail_limit <n>                   failed runs in a row before the DOWN letter (default 3)
//	ok_limit <n>                     runs in a row that work before the OK letter (default 2)
//	read_timeout <seconds>           the reads of one run (default 300)
//	kill_after <seconds>             grace for a reader that ignores SIGTERM (default 20)
//
// '#' starts a comment. A line of any other shape is ignored, as the shell watch ignored it: the
// keys it did not know are skipped by it, so one file serves both while a machine switches.
type Settings struct {
	Path    string
	DMs     []dm
	DFront  map[string]string // channel → the front its dm line names (an existing one)
	Self    string
	Model   string
	Command string
	Account string
	tun     map[string]string
	// warnings about the file, printed with every run as the shell watch printed them
	warnings []string
}

// loadSettings reads the conf. fronts are the named fronts that exist.
func loadSettings(path string, fronts map[string]string) (*Settings, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	s := &Settings{Path: path, DFront: map[string]string{}, Model: defaultModel, tun: map[string]string{}}
	pos := map[string]int{}
	for _, line := range pytext.SplitLines(string(b)) {
		line, _, _ = strings.Cut(line, "#")
		w := pytext.Fields(line)
		switch {
		case (len(w) == 3 || len(w) == 4) && w[0] == "dm":
			if i, ok := pos[w[2]]; ok {
				s.DMs[i].Name = w[1]
			} else {
				pos[w[2]] = len(s.DMs)
				s.DMs = append(s.DMs, dm{Name: w[1], Channel: w[2]})
			}
			if len(w) == 4 {
				if _, ok := fronts[w[3]]; ok || w[3] == "default" {
					s.DFront[w[2]] = w[3]
				} else {
					s.warnings = append(s.warnings, fmt.Sprintf("front %s of %s (%s) does not exist — its messages are routed by the reader", w[3], w[1], w[2]))
				}
			}
		case len(w) == 2 && w[0] == "self":
			s.Self = w[1]
		case len(w) == 2 && w[0] == "model":
			s.Model = w[1]
		case len(w) == 2 && w[0] == "command":
			s.Command = w[1]
		case len(w) == 2 && w[0] == "account":
			s.Account = w[1]
		case len(w) == 2 && (w[0] == "fail_limit" || w[0] == "ok_limit" || w[0] == "read_timeout" || w[0] == "kill_after"):
			s.tun[w[0]] = w[1]
		}
	}
	return s, nil
}

// positive reads a whole number above zero; ok is false for anything else.
func positive(v string) (int, bool) {
	if v == "" || strings.Trim(v, "0123456789") != "" {
		return 0, false
	}
	n, err := strconv.Atoi(v)
	return n, err == nil && n > 0
}

// tunable is a number from the environment (HIVE_SLACK_<KEY>), else from the conf, else def. A
// value that is not a whole number above zero counts as unset.
func (s *Settings) tunable(getenv func(string) string, key string, def int) int {
	if n, ok := positive(getenv("HIVE_SLACK_" + strings.ToUpper(key))); ok {
		return n
	}
	if n, ok := positive(s.tun[key]); ok {
		return n
	}
	return def
}

// readFronts lists the named fronts ($HIVE_DIR/fronts/<name>/) with the first line of each one's
// description: what the reader routes a conversation's messages by.
func readFronts(hiveDir string) map[string]string {
	out := map[string]string{}
	entries, err := os.ReadDir(filepath.Join(hiveDir, "fronts"))
	if err != nil {
		return out
	}
	for _, e := range entries {
		d := filepath.Join(hiveDir, "fronts", e.Name())
		if fi, err := os.Stat(d); err != nil || !fi.IsDir() {
			continue
		}
		desc := ""
		if b, err := os.ReadFile(filepath.Join(d, "description")); err == nil {
			first, _, _ := strings.Cut(string(b), "\n")
			desc = pytext.Strip(first)
		}
		out[e.Name()] = desc
	}
	return out
}

func sortedKeys[V any](m map[string]V) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
