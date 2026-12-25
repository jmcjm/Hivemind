// Package drone is what the swarm knows about a drone on disk (F/drones/<name>/): its name and its meta.json.
package drone

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/jmcjm/Hivemind/internal/lock"
	"github.com/jmcjm/Hivemind/internal/pyjson"
	"github.com/jmcjm/Hivemind/internal/tmpfile"
)

// Meta is a drone's meta.json. Every member is kept, in file order, including the ones this
// version of hc-hive does not know (plugins' keys, keys of a newer hc-hive), and written back with it.
//
// hc-hive's own keys are the members of its Session; clickup_task, modules and impact are ClickUp's.
type Meta struct {
	v *pyjson.Value
}

// ErrNotObject is a meta.json that is JSON but not an object.
var ErrNotObject = errors.New("meta.json is not a JSON object")

// ParseMeta reads a meta.json's content.
func ParseMeta(data []byte) (*Meta, error) {
	v, err := pyjson.Decode(data)
	if err != nil {
		return nil, err
	}
	if v.Kind != pyjson.Object {
		return nil, ErrNotObject
	}
	return &Meta{v: v}, nil
}

// LoadMeta reads the meta.json at path.
func LoadMeta(path string) (*Meta, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	m, err := ParseMeta(data)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// Set sets string members from key, value pairs: an existing member keeps its place, a new one
// is appended. An odd trailing key is ignored.
func (m *Meta) Set(kv ...string) {
	for i := 0; i+1 < len(kv); i += 2 {
		m.v.Set(kv[i], pyjson.NewString(kv[i+1]))
	}
}

// JQ is the file as the bash meta_set (jq) wrote it: two-space indent, trailing newline.
func (m *Meta) JQ() []byte { return pyjson.JQ(m.v) }

// SetMeta is the bash meta_set: it merges string members into the meta.json at path and
// rewrites it atomically (a temporary meta.json.XXXXXX next to it, the file's mode kept,
// renamed over it), in jq's layout. The file must exist. The read and the rewrite hold the
// drone's meta lock (lockMeta), so a hook and a command updating different keys at once both land.
func SetMeta(path string, kv ...string) error {
	unlock, err := lockMeta(path)
	if err != nil {
		return err
	}
	defer unlock()
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	m, err := LoadMeta(path)
	if err != nil {
		return err
	}
	m.Set(kv...)
	return tmpfile.Write(path, filepath.Base(path)+".", m.JQ(), fi.Mode().Perm())
}

// MetaLock is the lock file next to a meta.json that every read-modify-write of it holds.
const MetaLock = ".meta-lock"

// lockMeta takes the meta lock of the meta.json at path: a SessionStart hook recording the session
// id and a task setting ctx_limit each read the same file, and without it the later writer threw
// the other's key away (a lost session id makes revive start afresh).
func lockMeta(path string) (func(), error) {
	return lock.Flock(filepath.Join(filepath.Dir(path), MetaLock), 10*time.Second)
}
