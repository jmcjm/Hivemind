package hooks

import (
	"io"

	"github.com/jmcjm/Hivemind/internal/pyjson"
)

// payload is a hook's JSON input. A payload that is not a JSON object reads as an empty one, as
// the bash hooks' Python treated it.
type payload struct {
	v *pyjson.Value
	// object is false for an unreadable payload or one that is not a JSON object.
	object bool
}

func readPayload(r io.Reader) payload {
	if r == nil {
		return payload{}
	}
	data, err := io.ReadAll(r)
	if err != nil || len(data) == 0 {
		return payload{}
	}
	v, err := pyjson.Decode(data)
	if err != nil || v.Kind != pyjson.Object {
		return payload{}
	}
	return payload{v: v, object: true}
}

// field is a member as the bash hive_hook_field printed it: str() of the value, "" when it is
// absent or null.
func (p payload) field(key string) string {
	m, ok := p.v.Get(key)
	if !ok || m.Kind == pyjson.Null {
		return ""
	}
	return m.PyStr()
}

// or is `d.get(key) or alt`, printed: a missing or false-like value (null, "", 0, false, empty
// list or object) gives alt.
func (p payload) or(key, alt string) string {
	m, ok := p.v.Get(key)
	if !ok || !m.Truthy() {
		return alt
	}
	return m.PyStr()
}

// truthy is bool(d.get(key)).
func (p payload) truthy(key string) bool {
	m, ok := p.v.Get(key)
	return ok && m.Truthy()
}

// subagent: the event comes from a subagent (agent_id present), not the session. agent_type alone
// is no mark: Claude Code sets it for a main session started with --agent too.
func (p payload) subagent() bool { return p.field("agent_id") != "" }
