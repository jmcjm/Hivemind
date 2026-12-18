// Package pyjson reads and writes the swarm's small JSON files (letters, meta.json) the way the
// bash hive's helpers did, so that a file written by either implementation reads the same in the
// other and comes out byte for byte the same when rewritten.
//
// The bash hive wrote them through two tools: Python's json module (letters: indent=1,
// ensure_ascii=False; a new meta.json: indent=1, ensure_ascii=True) and jq (meta_set: jq's
// default layout). Both keep an object's members in file order; a name that appears twice keeps
// its first place and its last value. Value keeps exactly that.
package pyjson

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jmcjm/Hivemind/internal/pytext"
)

// Kind is the JSON type of a Value.
type Kind int

const (
	Null Kind = iota
	False
	True
	Number
	String
	Object
	Array
)

// Value is a parsed JSON document.
type Value struct {
	Kind Kind
	Str  string   // String: the text
	Num  string   // Number: the literal as written
	Obj  []Member // Object: members in file order, names unique
	Arr  []*Value // Array
}

// Member is one name/value pair of an object.
type Member struct {
	Name  string
	Value *Value
}

// NewString returns a string value.
func NewString(s string) *Value { return &Value{Kind: String, Str: s} }

// NewObject returns an empty object.
func NewObject() *Value { return &Value{Kind: Object} }

// ErrInvalidUTF8 is returned for a file that is not UTF-8: Python's json.load(open(p)) fails on
// it before the JSON is even looked at.
var ErrInvalidUTF8 = errors.New("not valid UTF-8")

// Decode parses one JSON value. The text must be valid UTF-8; an escaped lone surrogate
// ("\ud800") becomes U+FFFD. NaN and Infinity, which Python accepts, are rejected.
func Decode(data []byte) (*Value, error) {
	if !utf8.Valid(data) {
		return nil, ErrInvalidUTF8
	}
	dec := jsontext.NewDecoder(bytes.NewReader(data), jsontext.AllowDuplicateNames(true), jsontext.AllowInvalidUTF8(true))
	v, err := read(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.ReadToken(); err != io.EOF {
		return nil, errors.New("trailing data after the JSON value")
	}
	return v, nil
}

func read(dec *jsontext.Decoder) (*Value, error) {
	tok, err := dec.ReadToken()
	if err != nil {
		return nil, err
	}
	switch tok.Kind() {
	case 'n':
		return &Value{Kind: Null}, nil
	case 'f':
		return &Value{Kind: False}, nil
	case 't':
		return &Value{Kind: True}, nil
	case '"':
		return NewString(tok.String()), nil
	case '0':
		return &Value{Kind: Number, Num: tok.String()}, nil
	case '{':
		v := NewObject()
		for dec.PeekKind() != '}' {
			nt, err := dec.ReadToken()
			if err != nil {
				return nil, err
			}
			name := nt.String() // before the next read voids the token
			mv, err := read(dec)
			if err != nil {
				return nil, err
			}
			v.Set(name, mv)
		}
		if _, err := dec.ReadToken(); err != nil {
			return nil, err
		}
		return v, nil
	case '[':
		v := &Value{Kind: Array}
		for dec.PeekKind() != ']' {
			ev, err := read(dec)
			if err != nil {
				return nil, err
			}
			v.Arr = append(v.Arr, ev)
		}
		if _, err := dec.ReadToken(); err != nil {
			return nil, err
		}
		return v, nil
	}
	return nil, errors.New("unexpected JSON token")
}

// Get returns the member called name of an object.
func (v *Value) Get(name string) (*Value, bool) {
	if v == nil || v.Kind != Object {
		return nil, false
	}
	for _, m := range v.Obj {
		if m.Name == name {
			return m.Value, true
		}
	}
	return nil, false
}

// Set replaces the value of member name in place, or appends the member when there is none.
func (v *Value) Set(name string, val *Value) {
	for i := range v.Obj {
		if v.Obj[i].Name == name {
			v.Obj[i].Value = val
			return
		}
	}
	v.Obj = append(v.Obj, Member{name, val})
}

// PyStr is str() of the value in Python: the text of a string, True/False/None, a number as
// Python prints it. Objects and arrays come out as compact JSON (Python would print its repr;
// nothing the swarm stores there is read back that way).
func (v *Value) PyStr() string {
	switch v.Kind {
	case Null:
		return "None"
	case False:
		return "False"
	case True:
		return "True"
	case String:
		return v.Str
	case Number:
		if !strings.ContainsAny(v.Num, ".eE") {
			return v.Num
		}
		f, err := strconv.ParseFloat(v.Num, 64)
		if err != nil {
			return v.Num
		}
		return pytext.FloatRepr(f)
	}
	var b bytes.Buffer
	encode(&b, v, style{}, 0)
	return b.String()
}

// Truthy is bool() of the value in Python.
func (v *Value) Truthy() bool {
	switch v.Kind {
	case Null, False:
		return false
	case String:
		return v.Str != ""
	case Number:
		f, err := strconv.ParseFloat(v.Num, 64)
		return err != nil || f != 0
	case Object:
		return len(v.Obj) > 0
	case Array:
		return len(v.Arr) > 0
	}
	return true
}

// Python returns json.dumps(v, indent=indent, ensure_ascii=ascii): no trailing newline. Numbers
// keep the literal they were read with.
func Python(v *Value, indent int, ascii bool) []byte {
	var b bytes.Buffer
	encode(&b, v, style{indent: strings.Repeat(" ", indent), multiline: true, ascii: ascii}, 0)
	return b.Bytes()
}

// PythonLine returns json.dumps(v, ensure_ascii=ascii) without indent: one line, ", " and ": "
// between members.
func PythonLine(v *Value, ascii bool) []byte {
	var b bytes.Buffer
	encode(&b, v, style{spaced: true, ascii: ascii}, 0)
	return b.Bytes()
}

// JQ returns what `jq .` prints for v: two-space indent, non-ASCII as is, DEL escaped, and a
// trailing newline. Numbers keep the literal they were read with.
func JQ(v *Value) []byte {
	var b bytes.Buffer
	encode(&b, v, style{indent: "  ", multiline: true, jq: true}, 0)
	b.WriteByte('\n')
	return b.Bytes()
}

type style struct {
	indent    string
	multiline bool
	spaced    bool // one line with Python's default separators ", " and ": "
	ascii     bool // Python ensure_ascii
	jq        bool
}

func encode(b *bytes.Buffer, v *Value, s style, depth int) {
	switch v.Kind {
	case Null:
		b.WriteString("null")
	case False:
		b.WriteString("false")
	case True:
		b.WriteString("true")
	case Number:
		b.WriteString(v.Num)
	case String:
		b.WriteString(quote(v.Str, s))
	case Object:
		if len(v.Obj) == 0 {
			b.WriteString("{}")
			return
		}
		b.WriteByte('{')
		for i, m := range v.Obj {
			sep(b, s, depth+1, i)
			b.WriteString(quote(m.Name, s))
			if s.multiline || s.spaced {
				b.WriteString(": ")
			} else {
				b.WriteByte(':')
			}
			encode(b, m.Value, s, depth+1)
		}
		closing(b, s, depth)
		b.WriteByte('}')
	case Array:
		if len(v.Arr) == 0 {
			b.WriteString("[]")
			return
		}
		b.WriteByte('[')
		for i, e := range v.Arr {
			sep(b, s, depth+1, i)
			encode(b, e, s, depth+1)
		}
		closing(b, s, depth)
		b.WriteByte(']')
	}
}

func sep(b *bytes.Buffer, s style, depth, i int) {
	if i > 0 {
		b.WriteByte(',')
		if s.spaced {
			b.WriteByte(' ')
		}
	}
	if s.multiline {
		b.WriteByte('\n')
		b.WriteString(strings.Repeat(s.indent, depth))
	}
}

func closing(b *bytes.Buffer, s style, depth int) {
	if s.multiline {
		b.WriteByte('\n')
		b.WriteString(strings.Repeat(s.indent, depth))
	}
}

// Quote is a JSON string literal as Python's json module writes it with ensure_ascii=ascii.
func Quote(str string, ascii bool) string { return quote(str, style{ascii: ascii}) }

// quote writes \" \\ \b \f \n \r \t, other control characters as \u00XX; with ascii every
// character outside space..~ as \uXXXX (surrogate pairs above U+FFFF); for jq also DEL.
func quote(str string, s style) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range str {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			switch {
			case r < 0x20, r == 0x7f && (s.ascii || s.jq):
				fmt.Fprintf(&b, `\u%04x`, r)
			case s.ascii && r > 0xffff:
				r -= 0x10000
				fmt.Fprintf(&b, `\u%04x\u%04x`, 0xd800+(r>>10), 0xdc00+(r&0x3ff))
			case s.ascii && r > 0x7e:
				fmt.Fprintf(&b, `\u%04x`, r)
			default:
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
