package accounts

import (
	"bytes"
	"encoding/json/jsontext"
	"errors"
	"io"
	"strconv"
	"strings"
)

// value is a parsed JSON document that keeps what Python's json module keeps: the order of an
// object's members (a repeated name keeps its first place and its last value) and whether a
// number was written as an int or as a float.
type value struct {
	kind kind
	str  string
	num  Num
	obj  []member
	arr  []*value
}

type member struct {
	name string
	val  *value
}

type kind int

const (
	kNull kind = iota
	kFalse
	kTrue
	kNumber
	kString
	kObject
	kArray
)

func (v *value) get(name string) (*value, bool) {
	for _, m := range v.obj {
		if m.name == name {
			return m.val, true
		}
	}
	return nil, false
}

func decode(data []byte) (*value, error) {
	dec := jsontext.NewDecoder(bytes.NewReader(data), jsontext.AllowDuplicateNames(true))
	v, err := readValue(dec)
	if err != nil {
		return nil, err
	}
	if _, err := dec.ReadToken(); err != io.EOF {
		return nil, errors.New("trailing data after the JSON value")
	}
	return v, nil
}

func readValue(dec *jsontext.Decoder) (*value, error) {
	tok, err := dec.ReadToken()
	if err != nil {
		return nil, err
	}
	switch tok.Kind() {
	case 'n':
		return &value{kind: kNull}, nil
	case 'f':
		return &value{kind: kFalse}, nil
	case 't':
		return &value{kind: kTrue}, nil
	case '"':
		return &value{kind: kString, str: tok.String()}, nil
	case '0':
		return &value{kind: kNumber, num: parseNum(tok.String())}, nil
	case '{':
		v := &value{kind: kObject}
		for dec.PeekKind() != '}' {
			nt, err := dec.ReadToken()
			if err != nil {
				return nil, err
			}
			name := nt.String() // before the next read voids the token
			mv, err := readValue(dec)
			if err != nil {
				return nil, err
			}
			replaced := false
			for i := range v.obj {
				if v.obj[i].name == name {
					v.obj[i].val, replaced = mv, true
					break
				}
			}
			if !replaced {
				v.obj = append(v.obj, member{name, mv})
			}
		}
		if _, err := dec.ReadToken(); err != nil {
			return nil, err
		}
		return v, nil
	case '[':
		v := &value{kind: kArray}
		for dec.PeekKind() != ']' {
			ev, err := readValue(dec)
			if err != nil {
				return nil, err
			}
			v.arr = append(v.arr, ev)
		}
		if _, err := dec.ReadToken(); err != nil {
			return nil, err
		}
		return v, nil
	}
	return nil, errors.New("unexpected JSON token")
}

// parseNum reads a JSON number literal the way Python does: an int unless it has a fraction or
// an exponent.
func parseNum(lit string) Num {
	if !strings.ContainsAny(lit, ".eE") {
		if i, err := strconv.ParseInt(lit, 10, 64); err == nil {
			return Num{I: i}
		}
		f, _ := strconv.ParseFloat(lit, 64)
		return Num{F: f, big: lit}
	}
	f, _ := strconv.ParseFloat(lit, 64)
	return Num{F: f, IsFloat: true}
}
