package accounts

import (
	"bytes"
	"encoding/json/jsontext"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/jmcjm/Hivemind/internal/pytext"
)

// Num is a JSON number of the cache as Python held it: an int, or a float when the literal had a
// fraction or an exponent. The distinction survives a rewrite of the file.
type Num struct {
	I       int64
	F       float64
	IsFloat bool
	big     string // an int literal past int64, kept as written; F holds its value
}

// Int is an integer Num.
func Int(i int64) Num { return Num{I: i} }

// Float64 is the value for arithmetic and comparisons.
func (n Num) Float64() float64 {
	if n.IsFloat || n.big != "" {
		return n.F
	}
	return float64(n.I)
}

// Truthy is Python's bool(n).
func (n Num) Truthy() bool { return n.Float64() != 0 }

// Secs is int(n), truncated toward zero.
func (n Num) Secs() int64 {
	if n.IsFloat || n.big != "" {
		return int64(n.F)
	}
	return n.I
}

// String is str(n) in Python: "12", "12.5", "1e+16".
func (n Num) String() string {
	if n.big != "" {
		return n.big
	}
	if !n.IsFloat {
		return strconv.FormatInt(n.I, 10)
	}
	return pyFloat(n.F)
}

// pyFloat is repr() of a Python float.
func pyFloat(f float64) string { return pytext.FloatRepr(f) }

// Entry is the cache's record of one account, with every field of the type the engine relies on.
// A hand-edited field of the wrong type is dropped on load, so it ends as "no data", never as a
// failure that refuses a spawn.
type Entry struct {
	// Measured is set when the entry holds a measurement: MeasuredAt and WeekPct then hold
	// numbers, the rest may be nil. The session fields are nil when the panel had no session limit.
	Measured     bool
	MeasuredAt   Num
	SessionPct   *Num
	SessionReset *Num
	SessionText  *string
	WeekPct      *Num
	WeekReset    *Num
	WeekText     *string
	// Models are the weekly limits of single models (the panel's "Current week (Fable)"), in the
	// panel's order. Information only: the ranking, the thresholds and the status never read
	// them. Stored as "model_weeks", a field the bash hive and older Go hives ignore.
	Models []ModelWeek

	Error    *string // the last measurement failed, and why
	ErrorAt  Num
	Unusable bool // the account cannot run Claude Code at all

	fresh bool // straight from the parser: written in the parser's field order
}

// ModelWeek is the weekly limit of one model, under the name the panel (or the engine) gives it.
type ModelWeek struct {
	Name  string
	Pct   Num
	Reset *Num
	Text  *string
}

// Cache is usage-cache.json: the entries in file order.
type Cache struct {
	names   []string
	entries map[string]Entry
}

// Get returns the entry of an account, empty when there is none.
func (c *Cache) Get(name string) Entry { return c.entries[name] }

// Set stores the entry of an account; a new one goes last.
func (c *Cache) Set(name string, e Entry) {
	if c.entries == nil {
		c.entries = map[string]Entry{}
	}
	if _, ok := c.entries[name]; !ok {
		c.names = append(c.names, name)
	}
	c.entries[name] = e
}

// LoadCache reads usage-cache.json. A missing, unreadable or malformed file is an empty cache.
func LoadCache(path string) *Cache {
	c := &Cache{entries: map[string]Entry{}}
	data, err := os.ReadFile(path)
	if err != nil {
		return c
	}
	root, err := decode(data)
	if err != nil || root.kind != kObject {
		return c
	}
	accs, ok := root.get("accounts")
	if !ok || accs.kind != kObject {
		return c
	}
	for _, m := range accs.obj {
		c.Set(m.name, clean(m.val))
	}
	return c
}

func clean(v *value) Entry {
	var e Entry
	if v.kind != kObject {
		return e
	}
	num := func(key string) *Num {
		if x, ok := v.get(key); ok && x.kind == kNumber {
			n := x.num
			return &n
		}
		return nil
	}
	text := func(key string) *string {
		if x, ok := v.get(key); ok && x.kind == kString {
			s := x.str
			return &s
		}
		return nil
	}
	isNull := func(key string) bool {
		x, ok := v.get(key)
		return !ok || x.kind == kNull
	}
	at, week := num("measured_at"), num("week_pct")
	if at != nil && week != nil && (isNull("session_pct") || num("session_pct") != nil) {
		e.Measured, e.MeasuredAt, e.WeekPct = true, *at, week
		e.SessionPct = num("session_pct")
		e.SessionReset, e.SessionText = num("session_reset"), text("session_reset_text")
		e.WeekReset, e.WeekText = num("week_reset"), text("week_reset_text")
		e.Models = modelWeeks(v)
	}
	if msg := text("error"); msg != nil {
		e.Error = msg
		if n := num("error_at"); n != nil && n.Truthy() {
			e.ErrorAt = *n
		}
		if x, ok := v.get("unusable"); ok && x.kind == kTrue {
			e.Unusable = true
		}
	}
	return e
}

// modelWeeks reads the "model_weeks" of an entry: a list of {name, pct, reset, reset_text}. An
// item without a name or a numeric pct is dropped, a missing or malformed list is none.
func modelWeeks(v *value) []ModelWeek {
	list, ok := v.get("model_weeks")
	if !ok || list.kind != kArray {
		return nil
	}
	var out []ModelWeek
	for _, it := range list.arr {
		if it.kind != kObject {
			continue
		}
		name, ok1 := it.get("name")
		pct, ok2 := it.get("pct")
		if !ok1 || !ok2 || name.kind != kString || name.str == "" || pct.kind != kNumber {
			continue
		}
		m := ModelWeek{Name: name.str, Pct: pct.num}
		if r, ok := it.get("reset"); ok && r.kind == kNumber {
			n := r.num
			m.Reset = &n
		}
		if t, ok := it.get("reset_text"); ok && t.kind == kString {
			s := t.str
			m.Text = &s
		}
		out = append(out, m)
	}
	return out
}

// Save writes the cache to path atomically, in the layout of Python's json.dump(indent=1,
// ensure_ascii=False): a temporary .usage-cache.* next to it, renamed over it.
func (c *Cache) Save(path string) error {
	var b bytes.Buffer
	enc := jsontext.NewEncoder(&b, jsontext.Multiline(true), jsontext.WithIndent(" "), jsontext.SpaceAfterColon(true),
		jsontext.EscapeForHTML(false), jsontext.EscapeForJS(false))
	w := &writer{enc: enc}
	w.tok(jsontext.BeginObject)
	w.tok(jsontext.String("accounts"))
	w.tok(jsontext.BeginObject)
	for _, name := range c.names {
		w.tok(jsontext.String(name))
		c.entries[name].write(w)
	}
	w.tok(jsontext.EndObject)
	w.tok(jsontext.EndObject)
	if w.err != nil {
		return w.err
	}
	data := bytes.TrimSuffix(b.Bytes(), []byte("\n"))
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".usage-cache.*")
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(f.Name())
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(f.Name())
		return err
	}
	if err := os.Rename(f.Name(), path); err != nil {
		os.Remove(f.Name())
		return err
	}
	return nil
}

type writer struct {
	enc *jsontext.Encoder
	err error
}

func (w *writer) tok(t jsontext.Token) {
	if w.err == nil {
		w.err = w.enc.WriteToken(t)
	}
}

func (w *writer) raw(v string) {
	if w.err == nil {
		w.err = w.enc.WriteValue(jsontext.Value(v))
	}
}

func (w *writer) field(name string, v string) {
	w.tok(jsontext.String(name))
	w.raw(v)
}

func numLit(n *Num) string {
	if n == nil {
		return "null"
	}
	switch s := n.String(); s {
	case "inf":
		return "Infinity"
	case "-inf":
		return "-Infinity"
	case "nan":
		return "NaN"
	default:
		return s
	}
}

func strLit(s *string) string {
	if s == nil {
		return "null"
	}
	return jsonString(*s, false)
}

func (e Entry) write(w *writer) {
	w.tok(jsontext.BeginObject)
	if e.Measured {
		at := e.MeasuredAt
		if !e.fresh {
			w.field("measured_at", numLit(&at))
		}
		w.field("session_pct", numLit(e.SessionPct))
		w.field("session_reset", numLit(e.SessionReset))
		w.field("session_reset_text", strLit(e.SessionText))
		w.field("week_pct", numLit(e.WeekPct))
		w.field("week_reset", numLit(e.WeekReset))
		w.field("week_reset_text", strLit(e.WeekText))
		if e.fresh {
			w.field("measured_at", numLit(&at))
		}
		if len(e.Models) > 0 {
			w.tok(jsontext.String("model_weeks"))
			writeModels(w, e.Models, false)
		}
	}
	if e.Error != nil {
		at := e.ErrorAt
		w.field("error", strLit(e.Error))
		w.field("error_at", numLit(&at))
		if e.Unusable {
			w.field("unusable", "true")
		}
	}
	w.tok(jsontext.EndObject)
}

// writeModels writes the model_weeks list; ascii escapes every non-ASCII character.
func writeModels(w *writer, ms []ModelWeek, ascii bool) {
	str := func(s *string) string {
		if s == nil {
			return "null"
		}
		return jsonString(*s, ascii)
	}
	w.tok(jsontext.BeginArray)
	for _, m := range ms {
		pct := m.Pct
		w.tok(jsontext.BeginObject)
		w.field("name", str(&m.Name))
		w.field("pct", numLit(&pct))
		w.field("reset", numLit(m.Reset))
		w.field("reset_text", str(m.Text))
		w.tok(jsontext.EndObject)
	}
	w.tok(jsontext.EndArray)
}

// jsonString is a JSON string literal as Python's json module writes it: \" \\ \b \f \n \r \t,
// other control characters as \u00XX, and with ascii every non-ASCII character as \uXXXX
// (surrogate pairs above U+FFFF).
func jsonString(s string, ascii bool) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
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
			case r < 0x20:
				fmt.Fprintf(&b, `\u%04x`, r)
			case ascii && r > 0xffff:
				r -= 0x10000
				fmt.Fprintf(&b, `\u%04x\u%04x`, 0xd800+(r>>10), 0xdc00+(r&0x3ff))
			case ascii && r > 0x7e:
				fmt.Fprintf(&b, `\u%04x`, r)
			default:
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}
