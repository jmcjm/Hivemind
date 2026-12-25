package codex

import (
	"path/filepath"
	"sort"
)

// Rollout is the file codex records thread id in, under the account's
// sessions/YYYY/MM/DD/rollout-<local time>-<id>.jsonl; ok is false when it has none.
func Rollout(accountDir, id string) (string, bool) {
	if !uuidRE.MatchString(id) {
		return "", false
	}
	m, _ := filepath.Glob(filepath.Join(accountDir, "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl"))
	if len(m) == 0 {
		return "", false
	}
	sort.Strings(m)
	return m[len(m)-1], true
}
