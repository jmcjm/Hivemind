package clickupfake

import (
	"bytes"
	"errors"
	"io"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"

	"encoding/json/jsontext"
)

// The bash fake transformed its files with jq, and the test suite reads them back with jq, so the
// values here follow jq's data model rather than Go's: objects keep their member order (jq prints
// members in insertion order), numbers keep their literal text, and equality and sorting follow
// jq's total order. A value is one of nil, bool, string, number, []any or *object.

// number is a JSON number kept as its literal text, so a rewrite does not reformat it.
type number string

// object is a JSON object that remembers the order its members were added in.
type object struct {
	keys []string
	vals map[string]any
}

func newObject() *object { return &object{vals: map[string]any{}} }

// obj builds an object from alternating keys and values, in that order.
func obj(kv ...any) *object {
	o := newObject()
	for i := 0; i+1 < len(kv); i += 2 {
		o.set(kv[i].(string), kv[i+1])
	}
	return o
}

// set updates a member in place or appends it, as jq's `.k = v` and `. + {k: v}` do.
func (o *object) set(k string, v any) {
	if _, ok := o.vals[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.vals[k] = v
}

func (o *object) get(k string) (any, bool) {
	v, ok := o.vals[k]
	return v, ok
}

func (o *object) del(k string) {
	if _, ok := o.vals[k]; !ok {
		return
	}
	delete(o.vals, k)
	o.keys = slices.DeleteFunc(o.keys, func(s string) bool { return s == k })
}

// field is jq's `.k`: a member of an object, null for anything else.
func field(v any, k string) any {
	if o, ok := v.(*object); ok {
		return o.vals[k]
	}
	return nil
}

// truthy is jq's notion of truth: everything but null and false.
func truthy(v any) bool { return v != nil && v != false }

// array is jq's `. // []` for a value expected to be an array.
func array(v any) []any {
	a, _ := v.([]any)
	return a
}

// parseStream decodes every JSON value in b, as jq does when it reads a file.
func parseStream(b []byte) ([]any, error) {
	d := jsontext.NewDecoder(bytes.NewReader(b), jsontext.AllowDuplicateNames(true))
	var out []any
	for {
		if d.PeekKind() == 0 {
			if _, err := d.ReadToken(); errors.Is(err, io.EOF) {
				return out, nil
			} else if err != nil {
				return nil, err
			}
		}
		v, err := decode(d)
		if err != nil {
			return nil, err
		}
		out = append(out, v)
	}
}

// parse decodes the first JSON value in b; an empty input is an error, as for jq --argjson.
func parse(b []byte) (any, error) {
	vs, err := parseStream(b)
	if err != nil {
		return nil, err
	}
	if len(vs) == 0 {
		return nil, errors.New("no JSON value")
	}
	return vs[0], nil
}

func decode(d *jsontext.Decoder) (any, error) {
	switch d.PeekKind() {
	case '{':
		if _, err := d.ReadToken(); err != nil {
			return nil, err
		}
		o := newObject()
		for d.PeekKind() != '}' {
			k, err := d.ReadToken()
			if err != nil {
				return nil, err
			}
			// A token is only valid until the next decoder call, so the name is taken out first.
			name := k.String()
			v, err := decode(d)
			if err != nil {
				return nil, err
			}
			o.set(name, v)
		}
		_, err := d.ReadToken()
		return o, err
	case '[':
		if _, err := d.ReadToken(); err != nil {
			return nil, err
		}
		a := []any{}
		for d.PeekKind() != ']' {
			v, err := decode(d)
			if err != nil {
				return nil, err
			}
			a = append(a, v)
		}
		_, err := d.ReadToken()
		return a, err
	case '0':
		v, err := d.ReadValue()
		return number(string(v)), err
	default:
		t, err := d.ReadToken()
		if err != nil {
			return nil, err
		}
		switch t.Kind() {
		case '"':
			return t.String(), nil
		case 't', 'f':
			return t.Bool(), nil
		}
		return nil, nil
	}
}

// encode writes v compactly (jq -c) or indented by two spaces (jq's default file output).
func encode(v any, indent bool) []byte {
	return appendValue(nil, v, indent, 0)
}

func appendValue(b []byte, v any, indent bool, depth int) []byte {
	newline := func(b []byte, depth int) []byte {
		if !indent {
			return b
		}
		b = append(b, '\n')
		return append(b, strings.Repeat("  ", depth)...)
	}
	switch v := v.(type) {
	case nil:
		return append(b, "null"...)
	case bool:
		return strconv.AppendBool(b, v)
	case number:
		return append(b, v...)
	case string:
		b, _ = jsontext.AppendQuote(b, v)
		return b
	case []any:
		if len(v) == 0 {
			return append(b, "[]"...)
		}
		b = append(b, '[')
		for i, e := range v {
			if i > 0 {
				b = append(b, ',')
			}
			b = newline(b, depth+1)
			b = appendValue(b, e, indent, depth+1)
		}
		b = newline(b, depth)
		return append(b, ']')
	case *object:
		if len(v.keys) == 0 {
			return append(b, "{}"...)
		}
		b = append(b, '{')
		for i, k := range v.keys {
			if i > 0 {
				b = append(b, ',')
			}
			b = newline(b, depth+1)
			b, _ = jsontext.AppendQuote(b, k)
			b = append(b, ':')
			if indent {
				b = append(b, ' ')
			}
			b = appendValue(b, v.vals[k], indent, depth+1)
		}
		b = newline(b, depth)
		return append(b, '}')
	}
	panic("clickupfake: unexpected value type")
}

// rank places a value's type in jq's order: null < false < true < numbers < strings < arrays < objects.
func rank(v any) int {
	switch v := v.(type) {
	case nil:
		return 0
	case bool:
		if v {
			return 2
		}
		return 1
	case number:
		return 3
	case string:
		return 4
	case []any:
		return 5
	}
	return 6
}

func numval(n number) float64 {
	f, _ := strconv.ParseFloat(string(n), 64)
	return f
}

// compare is jq's total order, which `==`, `unique`, `unique_by` and `sort` all rest on.
func compare(a, b any) int {
	if ra, rb := rank(a), rank(b); ra != rb {
		return ra - rb
	}
	switch a := a.(type) {
	case number:
		x, y := numval(a), numval(b.(number))
		switch {
		case x < y:
			return -1
		case x > y:
			return 1
		}
		return 0
	case string:
		return strings.Compare(a, b.(string))
	case []any:
		bb := b.([]any)
		for i := 0; i < len(a) && i < len(bb); i++ {
			if c := compare(a[i], bb[i]); c != 0 {
				return c
			}
		}
		return len(a) - len(bb)
	case *object:
		bo := b.(*object)
		ka, kb := slices.Sorted(slices.Values(a.keys)), slices.Sorted(slices.Values(bo.keys))
		if c := slices.Compare(ka, kb); c != 0 {
			return c
		}
		for _, k := range ka {
			if c := compare(a.vals[k], bo.vals[k]); c != 0 {
				return c
			}
		}
	}
	return 0
}

func equal(a, b any) bool { return compare(a, b) == 0 }

// uniqueBy is jq's unique_by(f): sorted by f, the first element of each run of equal keys kept.
func uniqueBy(a []any, f func(any) any) []any {
	s := slices.Clone(a)
	sort.SliceStable(s, func(i, j int) bool { return compare(f(s[i]), f(s[j])) < 0 })
	out := []any{}
	for i, e := range s {
		if i == 0 || !equal(f(e), f(s[i-1])) {
			out = append(out, e)
		}
	}
	return out
}

// length is jq's `length`; ok is false where jq would fail or bash's `-le` would reject the answer.
func length(v any) (n int, ok bool) {
	switch v := v.(type) {
	case nil:
		return 0, true
	case string:
		return len([]rune(v)), true
	case []any:
		return len(v), true
	case *object:
		return len(v.keys), true
	case number:
		f := math.Abs(numval(v))
		if f != math.Trunc(f) {
			return 0, false
		}
		return int(f), true
	}
	return 0, false
}

// tonumber is jq's `tonumber`.
func tonumber(v any) (float64, bool) {
	switch v := v.(type) {
	case number:
		return numval(v), true
	case string:
		f, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return f, err == nil
	}
	return 0, false
}

// raw is jq -r of a scalar: a string as it is, anything else as compact JSON.
func raw(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return string(encode(v, false))
}
