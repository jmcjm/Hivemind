// Package shquote quotes a word for a POSIX shell the way bash's printf %q does, for the command
// line hc-hive hands to a remote shell over ssh.
package shquote

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Quote is bash 5.3's printf '%q' of s. The empty string is ”. A string holding a character
// that is not printable (a control character, DEL, a C1 control, a byte that is not UTF-8) is
// written whole as $'…', with \a \b \E \f \n \r \t \v \' \\ and octal \NNN for the other bytes
// of such characters. Any other string has its shell metacharacters backslash-escaped: '#' only
// at the start, '~' at the start or after '=' or ':'.
func Quote(s string) string {
	if s == "" {
		return "''"
	}
	if needsANSIC(s) {
		return ansiC(s)
	}
	var b strings.Builder
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		switch {
		case strings.ContainsRune(" '\"\\|&;()<>!{}*[]?^$`,", r),
			r == '#' && i == 0,
			r == '~' && (i == 0 || s[i-1] == '=' || s[i-1] == ':'):
			b.WriteByte('\\')
		}
		b.WriteString(s[i : i+w])
		i += w
	}
	return b.String()
}

// printable is iswprint in a UTF-8 locale for the characters that matter here: the C0 and C1
// controls and DEL are not printable.
func printable(r rune) bool {
	return !(r < 0x20 || r == 0x7f || r >= 0x80 && r < 0xa0)
}

func needsANSIC(s string) bool {
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && w == 1 || !printable(r) {
			return true
		}
		i += w
	}
	return false
}

func ansiC(s string) string {
	var b strings.Builder
	b.WriteString("$'")
	for i := 0; i < len(s); {
		r, w := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && w == 1, !printable(r):
			if e, ok := named[r]; ok && w == 1 {
				b.WriteString(e)
				break
			}
			for j := i; j < i+w; j++ {
				fmt.Fprintf(&b, `\%03o`, s[j])
			}
		case r == '\'':
			b.WriteString(`\'`)
		case r == '\\':
			b.WriteString(`\\`)
		default:
			b.WriteString(s[i : i+w])
		}
		i += w
	}
	b.WriteByte('\'')
	return b.String()
}

var named = map[rune]string{
	'\a': `\a`, '\b': `\b`, 0x1b: `\E`, '\f': `\f`, '\n': `\n`, '\r': `\r`, '\t': `\t`, '\v': `\v`,
}
