// Package drone is what the swarm knows about one drone on disk (F/drones/<name>/): its
// meta.json, its state as herdr reports it, its report, and the guard that keeps hive from
// typing over a human in its prompt.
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
// version of hive does not know (plugins' keys, keys of a newer hive), and written back with it.
//
// Known keys: name, pane_id, session_id, cwd, account ("" = default), tmp, and either tab_id +
// home_workspace_id (a tab in the coordinator's workspace) or workspace_id (a workspace of its
// own); adopted: true for an adopted agent; clickup_task, modules, impact with ClickUp.
type Meta struct {
	v    *pyjson.Value
	path string
}

// NewMeta returns an empty meta.
func NewMeta() *Meta { return &Meta{v: pyjson.NewObject()} }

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
	m.path = path
	return m, nil
}

// Path is the file LoadMeta read the meta from, "" for a meta built or parsed in memory.
func (m *Meta) Path() string { return m.path }

// Get returns a member as the bash meta_get printed it: str() of the value ("True" for true,
// "None" for null), "" when the member is missing.
func (m *Meta) Get(key string) string {
	if v, ok := m.v.Get(key); ok {
		return v.PyStr()
	}
	return ""
}

// Has reports whether the member exists.
func (m *Meta) Has(key string) bool {
	_, ok := m.v.Get(key)
	return ok
}

// Keys lists the members in file order.
func (m *Meta) Keys() []string {
	out := make([]string, len(m.v.Obj))
	for i, mem := range m.v.Obj {
		out[i] = mem.Name
	}
	return out
}

// Set sets string members from key, value pairs: an existing member keeps its place, a new one
// is appended. An odd trailing key is ignored.
func (m *Meta) Set(kv ...string) {
	for i := 0; i+1 < len(kv); i += 2 {
		m.v.Set(kv[i], pyjson.NewString(kv[i+1]))
	}
}

// SetBool sets a boolean member (adopted).
func (m *Meta) SetBool(key string, b bool) {
	k := pyjson.False
	if b {
		k = pyjson.True
	}
	m.v.Set(key, &pyjson.Value{Kind: k})
}

// JQ is the file as the bash meta_set (jq) wrote it: two-space indent, trailing newline.
func (m *Meta) JQ() []byte { return pyjson.JQ(m.v) }

// Python is the file as the bash spawn, adopt and rename wrote it: json.dump(indent=1),
// non-ASCII escaped, no trailing newline.
func (m *Meta) Python() []byte { return pyjson.Python(m.v, 1, true) }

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

// CopyKey sets member key to the value it has in from, whatever its type; nothing when from has
// no such member.
func (m *Meta) CopyKey(from *Meta, key string) {
	if v, ok := from.v.Get(key); ok {
		m.v.Set(key, v)
	}
}
