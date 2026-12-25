package accounts

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/jmcjm/Hivemind/internal/pytext"
)

// This engine began as embedded Python. The helpers below reproduce the few Python string behaviours that its
// messages, the table and the cache file depend on. The str helpers live in internal/pytext; these names keep the engine's code short.

func pyStrip(s string) string        { return pytext.Strip(s) }
func pyRStrip(s string) string       { return pytext.RStrip(s) }
func pyFields(s string) []string     { return pytext.Fields(s) }
func pySplitLines(s string) []string { return pytext.SplitLines(s) }

// pySpaceClass is Python's white space as a regexp character class body.
const pySpaceClass = pytext.SpaceClass

// pyRepr is repr() of a str: single quotes unless the text holds a single quote and no double one.
func pyRepr(s string) string {
	q := byte('\'')
	if strings.IndexByte(s, '\'') >= 0 && strings.IndexByte(s, '"') < 0 {
		q = '"'
	}
	var b strings.Builder
	b.WriteByte(q)
	for _, r := range s {
		switch {
		case r == rune(q) || r == '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case r == '\n':
			b.WriteString(`\n`)
		case r == '\r':
			b.WriteString(`\r`)
		case r == '\t':
			b.WriteString(`\t`)
		case r < 0x20 || r == 0x7f:
			fmt.Fprintf(&b, `\x%02x`, r)
		case r >= 0x80 && !strconv.IsPrint(r):
			switch {
			case r <= 0xff:
				fmt.Fprintf(&b, `\x%02x`, r)
			case r <= 0xffff:
				fmt.Fprintf(&b, `\u%04x`, r)
			default:
				fmt.Fprintf(&b, `\U%08x`, r)
			}
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte(q)
	return b.String()
}

// pyLen is len() of a str: code points, not bytes.
func pyLen(s string) int { return utf8.RuneCountInString(s) }

// pyLJust is str.ljust(width).
func pyLJust(s string, width int) string {
	if n := pyLen(s); n < width {
		return s + strings.Repeat(" ", width-n)
	}
	return s
}

// pyDecode decodes bytes as Python's decode('utf-8', errors='replace') does for the common
// cases: every byte that does not start a valid sequence becomes U+FFFD.
func pyDecode(b []byte) string {
	if utf8.Valid(b) {
		return string(b)
	}
	var sb strings.Builder
	for len(b) > 0 {
		r, w := utf8.DecodeRune(b)
		if r == utf8.RuneError && w == 1 {
			sb.WriteRune(utf8.RuneError)
		} else {
			sb.Write(b[:w])
		}
		b = b[w:]
	}
	return sb.String()
}

// isASCIIDigits reports whether s is one or more of 0-9.
func isASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
