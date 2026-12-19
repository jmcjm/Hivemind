package hooks

import (
	"bytes"
	"io"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/jmcjm/Hivemind/internal/pyjson"
)

// lastContext is the context size of a Claude Code session, read from its transcript (bash
// ctx_size.py): the input of the last main-thread API call, input_tokens +
// cache_read_input_tokens + cache_creation_input_tokens. It reads the last 4 MiB, then the last
// 32 MiB, then the whole file, until a reading is found. Subagent calls (isSidechain) are not the
// session's context; a synthetic entry (an API error written as a message: model "<synthetic>",
// usage all zero) is no call. ok is false when the transcript holds no such message.
func lastContext(path string) (tokens int64, ok bool) {
	f, err := os.Open(path)
	if err != nil {
		return 0, false
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return 0, false
	}
	size := fi.Size()
	for _, chunk := range []int64{4 << 20, 32 << 20, size} {
		start := size - chunk
		if start < 0 {
			start = 0
		}
		data := make([]byte, size-start)
		if _, err := f.ReadAt(data, start); err != nil && err != io.EOF {
			return 0, false
		}
		var best int64
		found := false
		for _, line := range bytes.Split(data, []byte{'\n'}) {
			if n, ok := usageOf(line); ok {
				best, found = n, true
			}
		}
		if found {
			return best, true
		}
		if chunk >= size {
			break
		}
	}
	return 0, false
}

var (
	assistantTok = []byte(`"assistant"`)
	usageTok     = []byte(`"usage"`)
)

// usageOf reads one transcript line: the input size of a main-thread assistant message, ok false
// for anything else or a size of 0.
func usageOf(line []byte) (int64, bool) {
	if !bytes.Contains(line, assistantTok) || !bytes.Contains(line, usageTok) {
		return 0, false
	}
	e, err := pyjson.Decode(line)
	if err != nil || e.Kind != pyjson.Object {
		return 0, false
	}
	if t, ok := e.Get("type"); !ok || t.Kind != pyjson.String || t.Str != "assistant" {
		return 0, false
	}
	for _, k := range []string{"isSidechain", "isApiErrorMessage"} {
		if v, ok := e.Get(k); ok && v.Truthy() {
			return 0, false
		}
	}
	m, ok := e.Get("message")
	if !ok || m.Kind != pyjson.Object {
		return 0, false
	}
	if model, ok := m.Get("model"); ok && model.Kind == pyjson.String && model.Str == "<synthetic>" {
		return 0, false
	}
	u, ok := m.Get("usage")
	if !ok || u.Kind != pyjson.Object {
		return 0, false
	}
	var n int64
	for _, k := range []string{"input_tokens", "cache_read_input_tokens", "cache_creation_input_tokens"} {
		v, ok := u.Get(k)
		if !ok {
			continue
		}
		n += pyInt(v)
	}
	if n > 0 {
		return n, true
	}
	return 0, false
}

// pyInt is int(v or 0) in Python for the values a usage member holds: a number (a float is
// truncated), a numeric string, a boolean. Anything else counts 0.
func pyInt(v *pyjson.Value) int64 {
	switch v.Kind {
	case pyjson.True:
		return 1
	case pyjson.Number:
		if i, err := strconv.ParseInt(v.Num, 10, 64); err == nil {
			return i
		}
		if f, err := strconv.ParseFloat(v.Num, 64); err == nil && !math.IsInf(f, 0) {
			return int64(f)
		}
	case pyjson.String:
		if i, err := strconv.ParseInt(strings.TrimSpace(v.Str), 10, 64); err == nil {
			return i
		}
	}
	return 0
}
