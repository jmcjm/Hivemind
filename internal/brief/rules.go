// Package brief prepares what a drone is given: the boundary blocks a brief names ('Rules:'), the
// reporting protocol and footer appended to every brief, the drone's swarm protocol (its system
// prompt), and the few lines hc-hive reads back out of briefs and reports.
package brief

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/jmcjm/Hivemind/internal/config"
	"github.com/jmcjm/Hivemind/internal/pytext"
)

// Vocabulary is how briefs name their boundaries on this machine.
type Vocabulary struct {
	// Keywords map a directive keyword (lower case) to the heading its blocks get when the brief has
	// no boundaries section of its own, in the order configured. The first is the one refusals name.
	Keywords []Keyword
	// Prefixes are tried in order before a block's name: <prefix><name>.md. "" is the bare name.
	Prefixes []string
	// Common names the common block: its files (<name>.md, first found wins) and the directive
	// names that mean it.
	Common []string
}

// Keyword is a directive keyword and the heading its blocks are inserted under.
type Keyword struct {
	Word    string
	Heading string
}

// DefaultVocabulary is the upstream one: 'Rules:', '## Boundaries (absolute)', common.md.
var DefaultVocabulary = Vocabulary{
	Keywords: []Keyword{{Word: "Rules", Heading: "Boundaries (absolute)"}},
	Prefixes: []string{""},
	Common:   []string{"common"},
}

// VocabularyFrom reads the vocabulary from the settings:
//
//	HIVE_RULES_KEYWORDS=Rules:Boundaries (absolute),Granice:Granice (bezwzględne)
//	HIVE_RULES_FILE_PREFIXES=granice-,
//	HIVE_RULES_COMMON=granice-wspolne,wspolne,common
//
// An unset or empty key keeps the default. A keyword without ':<heading>' gets the default heading.
func VocabularyFrom(cfg *config.Config) Vocabulary {
	v := DefaultVocabulary
	if s := cfg.String("HIVE_RULES_KEYWORDS", ""); s != "" {
		var kws []Keyword
		for _, item := range strings.Split(s, ",") {
			word, head, ok := strings.Cut(item, ":")
			word, head = strings.TrimSpace(word), strings.TrimSpace(head)
			if !ok || head == "" {
				head = DefaultVocabulary.Keywords[0].Heading
			}
			if word != "" {
				kws = append(kws, Keyword{Word: word, Heading: head})
			}
		}
		if len(kws) > 0 {
			v.Keywords = kws
		}
	}
	if s, ok := cfg.Get("HIVE_RULES_FILE_PREFIXES"); ok && s != "" {
		v.Prefixes = nil
		for _, p := range strings.Split(s, ",") {
			p = strings.TrimSpace(p)
			if !slices.Contains(v.Prefixes, p) {
				v.Prefixes = append(v.Prefixes, p)
			}
		}
	}
	if s := cfg.String("HIVE_RULES_COMMON", ""); s != "" {
		var c []string
		for _, n := range strings.Split(s, ",") {
			if n = strings.TrimSpace(n); n != "" {
				c = append(c, n)
			}
		}
		if len(c) > 0 {
			v.Common = c
		}
	}
	return v
}

// Primary is the keyword refusals name, and its heading's first word ("Rules", "Boundaries").
func (v Vocabulary) Primary() (word, heading string) {
	k := v.Keywords[0]
	h, _, _ := strings.Cut(k.Heading, " ")
	return k.Word, h
}

// Python's \s for str patterns, and \w as letters, digits and underscore.
const (
	pyS = `[\t\n\v\f\r\x1c-\x1f \x{85}\x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}]`
	pyW = `[^\p{L}\p{N}_]`
)

var fenceRE = regexp.MustCompile("^ {0,3}(`{3,}|~{3,})")

func (v Vocabulary) patterns() (line, head *regexp.Regexp) {
	var kws, heads []string
	for _, k := range v.Keywords {
		kws = append(kws, regexp.QuoteMeta(k.Word))
		heads = append(heads, regexp.QuoteMeta(k.Word))
		h, _, _ := strings.Cut(k.Heading, " ")
		heads = append(heads, regexp.QuoteMeta(h))
	}
	line = regexp.MustCompile(`(?i)^ {0,3}(?:[>*_-]+` + pyS + `*)*(` + strings.Join(kws, "|") + `)[*_]*` + pyS + `*:[*_]*` + pyS + `*(.*)$`)
	head = regexp.MustCompile(`(?i)^#{1,6}` + pyS + `*` + pyW + `*` + pyS + `*(` + strings.Join(heads, "|") + `)` + pyS + `*([:(–—-].*)?$`)
	return line, head
}

// Expansion results.
var (
	// ErrNoBoundaries: the brief has neither a directive line nor a boundaries section.
	ErrNoBoundaries = errors.New("brief has no boundaries")
)

// RefusedError is a brief whose directive cannot be honoured: a block that does not exist, or a
// directive naming nothing without a common block. Its text is the reason given to the human.
type RefusedError struct{ Msg string }

func (e *RefusedError) Error() string { return e.Msg }

var nameSplit = regexp.MustCompile("[" + pyS[1:len(pyS)-1] + ",;`]+")
var blockName = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// Expand replaces the brief's directive lines ('Rules: repo review') by the text of the common
// block and of each named block from dir. All directive lines count; their names are merged in
// order. Lines inside ``` or ~~~ fences and indented code (4+ spaces) are text, not directives.
// When the brief has a boundaries heading ('## Boundaries', '## Rules (…)'; the word alone, not
// '### Rules of the game'), the blocks go to the top of that section; otherwise the first
// directive line becomes the keyword's heading and the blocks.
//
// It returns the expanded brief and the files used (nil when there was nothing to do: a brief with
// its own boundaries section and no directive). ErrNoBoundaries when the brief has neither, a
// *RefusedError for a block that does not exist.
func (v Vocabulary) Expand(orig []byte, dir string) ([]byte, []string, error) {
	brief := []byte(strings.TrimPrefix(string(orig), "\ufeff"))
	if !utf8.Valid(brief) {
		return nil, nil, &RefusedError{Msg: "the brief is not UTF-8 text"}
	}
	lines, at, head := v.scan(brief)
	if len(at) == 0 {
		if head >= 0 {
			return orig, nil, nil
		}
		return nil, nil, ErrNoBoundaries
	}
	first, kw := at[0].at, at[0].kw
	names := blockNames(at)
	var files, missing []string
	if f := v.find(dir, v.Common, false); f != "" {
		files = append(files, f)
	}
	for _, n := range names {
		if v.isCommon(n) {
			continue
		}
		f := ""
		if blockName.MatchString(n) {
			f = v.find(dir, []string{n}, true)
		}
		switch {
		case f == "":
			missing = append(missing, n)
		case !slices.Contains(files, f):
			files = append(files, f)
		}
	}
	if len(missing) > 0 {
		have := v.available(dir)
		h := strings.Join(have, " ")
		if h == "" {
			h = "nothing"
		}
		return nil, nil, &RefusedError{Msg: fmt.Sprintf("no boundary block for: %s (in %s: %s). Every line starting with '%s:' is a directive, a list item too: reword a sentence that starts so, or put it in a code fence",
			strings.Join(missing, " "), dir, h, kw)}
	}
	if len(files) == 0 {
		msg := fmt.Sprintf("'%s:' names no block and %s has no %s.md", kw, dir, v.Common[len(v.Common)-1])
		if len(v.Common) > 1 {
			var nor []string
			for _, c := range v.Common[:len(v.Common)-1] {
				nor = append(nor, c+".md")
			}
			msg += " (nor " + strings.Join(nor, ", ") + ")"
		}
		return nil, nil, &RefusedError{Msg: msg}
	}
	var text []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			return nil, nil, &RefusedError{Msg: err.Error()}
		}
		text = append(text, strings.Split(strings.Trim(string(b), "\n"), "\n")...)
		text = append(text, "")
	}
	for j := len(at) - 1; j >= 0; j-- {
		k := at[j].at
		lines = slices.Delete(lines, k, k+1)
		if head > k {
			head--
		}
	}
	if head >= 0 {
		lines = slices.Insert(lines, head+1, append([]string{""}, text...)...)
	} else {
		var ins []string
		if first > 0 && pytext.Strip(lines[first-1]) != "" {
			ins = append(ins, "")
		}
		ins = append(ins, "## "+v.heading(kw), "")
		lines = slices.Insert(lines, first, append(ins, text...)...)
	}
	return []byte(strings.Join(lines, "\n")), files, nil
}

type directive struct {
	at        int
	kw, names string
}

// scan splits the brief into lines and finds its directive lines and its boundaries heading (-1:
// none). Lines inside fences are text.
func (v Vocabulary) scan(brief []byte) (lines []string, at []directive, head int) {
	lineRE, headRE := v.patterns()
	// Read as Python's text mode reads: universal newlines, \r\n and \r become \n.
	unix := strings.ReplaceAll(strings.ReplaceAll(string(brief), "\r\n", "\n"), "\r", "\n")
	lines = strings.Split(unix, "\n")
	head = -1
	fence := ""
	for i, l := range lines {
		if m := fenceRE.FindStringSubmatch(l); m != nil {
			if fence == "" {
				fence = strings.Repeat(m[1][:1], 3)
				continue
			}
			if strings.HasPrefix(m[1], fence) {
				fence = ""
				continue
			}
		}
		if fence != "" {
			continue
		}
		isHead := headRE.MatchString(l)
		if head < 0 && isHead {
			head = i
		}
		if m := lineRE.FindStringSubmatch(l); m != nil && !isHead {
			at = append(at, directive{i, m[1], m[2]})
		}
	}
	return lines, at, head
}

// blockNames are the block names the directives name, merged in order.
func blockNames(at []directive) []string {
	var names []string
	for _, d := range at {
		for _, n := range nameSplit.Split(strings.Trim(d.names, " *_`."), -1) {
			if n != "" && !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	return names
}

// Names are the boundary block names a brief's directive lines name ('Rules: repo review' gives
// repo, review), in order, as Expand reads them; nil for a brief without directives. A brief
// gate gets them so that no plugin parses the directive itself.
func (v Vocabulary) Names(orig []byte) []string {
	brief := []byte(strings.TrimPrefix(string(orig), "\ufeff"))
	if !utf8.Valid(brief) {
		return nil
	}
	_, at, _ := v.scan(brief)
	return blockNames(at)
}

func (v Vocabulary) heading(kw string) string {
	for _, k := range v.Keywords {
		if strings.EqualFold(k.Word, kw) {
			return k.Heading
		}
	}
	return v.Keywords[0].Heading
}

func (v Vocabulary) isCommon(n string) bool {
	for _, c := range v.Common {
		if strings.EqualFold(c, n) {
			return true
		}
		for _, p := range v.Prefixes {
			if p != "" && strings.EqualFold(strings.TrimPrefix(c, p), n) {
				return true
			}
		}
	}
	return false
}

// find returns the first existing regular file among the candidates: <prefix><name>.md for every
// prefix when prefixed, else <name>.md.
func (v Vocabulary) find(dir string, names []string, prefixed bool) string {
	for _, n := range names {
		pre := []string{""}
		if prefixed {
			pre = v.Prefixes
		}
		for _, p := range pre {
			f := filepath.Join(dir, p+n+".md")
			if fi, err := os.Stat(f); err == nil && fi.Mode().IsRegular() {
				return f
			}
		}
	}
	return ""
}

// available lists the block names in dir: every *.md without its extension and its prefix.
func (v Vocabulary) available(dir string) []string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []string
	for _, e := range entries {
		n, ok := strings.CutSuffix(e.Name(), ".md")
		if !ok {
			continue
		}
		out = append(out, v.stripPrefix(n))
	}
	sort.Strings(out)
	return out
}

func (v Vocabulary) stripPrefix(n string) string {
	for _, p := range v.Prefixes {
		if p != "" && strings.HasPrefix(n, p) {
			return strings.TrimPrefix(n, p)
		}
	}
	return n
}

// Listing is what the refusal of a brief without boundaries lists: `ls dir | sed 's/\.md$//'`,
// the prefixes taken off, each followed by a space.
func (v Vocabulary) Listing(dir string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return ""
	}
	var b strings.Builder
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") {
			continue
		}
		b.WriteString(strings.TrimSuffix(v.stripPrefix(e.Name()), ".md") + " ")
	}
	return b.String()
}
