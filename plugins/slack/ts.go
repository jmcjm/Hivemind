package slack

import (
	"math"
	"math/big"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jmcjm/Hivemind/internal/pytext"
)

// A Slack ts ("1765000000.000100") is compared two ways, as the watch always has:
//
//   - fts, as a float, for markers and the "is it newer" questions: an unreadable ts is -1, so it is
//     never newer than anything;
//   - nts, as an exact number, where two spellings of one ts must be one ("1.10" and "1.1"), and
//     where a float would call 100.000001 and 100.000000 one message.

// fts is a ts as a float; -1 when it is not a number.
func fts(s string) float64 {
	s = pytext.Strip(s)
	if strings.ContainsAny(s, "xX_") { // Go reads hex floats and digit separators, Python does not
		return -1
	}
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return -1
	}
	return v
}

// ts is an exact, finite ts.
type ts struct{ r *big.Rat }

var decimalRE = regexp.MustCompile(`^[+-]?(\d+\.?\d*|\.\d+)([eE][+-]?\d+)?$`)

// nts reads a ts as an exact number; ok is false for anything that is not a finite decimal.
func nts(s string) (ts, bool) {
	s = pytext.Strip(s)
	if !decimalRE.MatchString(s) {
		return ts{}, false
	}
	r, ok := new(big.Rat).SetString(s)
	if !ok {
		return ts{}, false
	}
	return ts{r}, true
}

func (a ts) cmp(b ts) int { return a.r.Cmp(b.r) }

// key is the ts as a map key: one key for every spelling of the number.
func (a ts) key() string { return a.r.RatString() }

// tsLess reports whether a < b, both read exactly; false when either is not a number.
func tsLess(a, b string) bool {
	x, ok1 := nts(a)
	y, ok2 := nts(b)
	return ok1 && ok2 && x.cmp(y) < 0
}

// sameTS reports whether a and b are one ts.
func sameTS(a, b string) bool {
	x, ok1 := nts(a)
	y, ok2 := nts(b)
	return ok1 && ok2 && x.cmp(y) == 0
}

// fixed6 formats a unix time the way markers hold one written by the watch: six decimals.
func fixed6(t float64) string { return strconv.FormatFloat(t, 'f', 6, 64) }

// unixFloat is t as seconds with a fraction.
func unixFloat(t time.Time) float64 { return float64(t.UnixNano()) / 1e9 }

// clipLine is the text on one line, cut to at most n characters (characters, not bytes: a cut in
// the middle of a UTF-8 sequence would make a letter unwritable).
func clipLine(n int, s string) string {
	s = strings.Join(pytext.Fields(s), " ")
	return firstRunes(s, n)
}

// clipDots is the text on one line, at most n characters, ending in "..." when it was cut.
func clipDots(s string, n int) string {
	s = strings.Join(pytext.Fields(s), " ")
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return firstRunes(s, n-3) + "..."
}

func firstRunes(s string, n int) string {
	if n <= 0 {
		return ""
	}
	i := 0
	for j := range s {
		if i == n {
			return s[:j]
		}
		i++
	}
	return s
}

// clean takes control characters other than newline and tab out of a letter's text: the reader
// copies message text verbatim.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r < 0x20 && r != '\n' && r != '\t' {
			return ' '
		}
		return r
	}, s)
}

// localMinute is how a letter shows the moment of a ts: local time, to the minute.
func localMinute(t float64) string {
	if math.IsNaN(t) || math.IsInf(t, 0) {
		return "?"
	}
	return time.Unix(int64(math.Floor(t)), 0).Local().Format("2006-01-02 15:04")
}
