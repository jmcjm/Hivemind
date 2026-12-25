// Package clickup is hc-hive's ClickUp task tracking, run as the external plugin hive-clickup
// (cmd/hive-clickup, exec protocol v1). It is the Go form of the bash skill/clickup.sh and
// skill/clickup-sync.sh, and it keeps their files: $HIVE_DIR/clickup/config, taxonomy.tsv,
// registry.tsv, sync.state and the rest are read and written in the same formats, so the bash and
// the Go version can take turns on one machine.
//
// ClickUp is the source of truth. registry.tsv caches the space's open tasks and those closed in
// the last 30 days: it is what 'ct find' searches and what collisions are counted on while ClickUp
// is down. Categories are tags from one taxonomy for every front (taxonomy.tsv):
//
//	front   exactly one per task: the front whose coordinator leads it
//	module  at least one: the systems the task touches; collisions are counted on them
//	area    exactly one: what the work is for; duplicates are searched in it
//	type    at most one: e.g. an analysis, done once it is delivered
//
// A tag outside the taxonomy is refused with the list of the right ones: a typo never becomes a tag.
//
// The API token never reaches argv, the environment of a child, a log, a letter or a file: it is
// read from token_cmd or token_file into memory and goes only into the Authorization header.
package clickup

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// Kinds are the taxonomy's kinds, in the order 'ct show' lists them.
var Kinds = []string{"front", "module", "area", "type"}

// defaultDescSections are the sections a task's description is written in; desc_sections in the
// config names others (a site writing its tasks in another language).
const defaultDescSections = "Problem|Findings|Next step|Report"

// Config is $HIVE_DIR/clickup/config with its defaults, and the taxonomy.
type Config struct {
	Dir      string // $HIVE_DIR/clickup
	Path     string // Dir/config
	Taxonomy string // Dir/taxonomy.tsv
	kv       map[string]string
	tax      []TaxRow
	kindOf   map[string]string // tag -> kind; a later row of the same tag wins
}

// TaxRow is one row of taxonomy.tsv: kind, tag, definition, epic, default front. Kind and tag are
// lower case. The definition and the default front are documentation: no code reads them.
type TaxRow struct {
	Kind, Tag, Definition, Epic, DefaultFront string
}

// ErrOff is the error of LoadConfig when tracking is off: no config file.
var ErrOff = errors.New("ClickUp tracking is off")

// Enabled reports whether tracking is on: the config file exists.
func Enabled(hiveDir string) bool {
	fi, err := os.Stat(filepath.Join(hiveDir, "clickup", "config"))
	return err == nil && !fi.IsDir()
}

// LoadConfig reads the config and the taxonomy. The error says what is missing, worded as the
// bash version worded it; errors.Is(err, ErrOff) when there is no config at all.
func LoadConfig(hiveDir string) (*Config, error) {
	c := &Config{Dir: filepath.Join(hiveDir, "clickup"), kv: map[string]string{}, kindOf: map[string]string{}}
	c.Path = filepath.Join(c.Dir, "config")
	c.Taxonomy = filepath.Join(c.Dir, "taxonomy.tsv")
	data, err := os.ReadFile(c.Path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w (no %s)", ErrOff, c.Path)
		}
		return nil, fmt.Errorf("cannot read %s: %v", c.Path, err)
	}
	// Each line splits on its first '=': a trailing '=' stays in the value. A line without one
	// sets its key to the empty value; a later duplicate wins.
	for _, line := range strings.Split(string(data), "\n") {
		if blankOrComment(line) {
			continue
		}
		k, v, _ := strings.Cut(line, "=")
		if k = strings.TrimSpace(k); k != "" {
			c.kv[k] = strings.TrimSpace(v)
		}
	}
	defaults := [][2]string{
		{"status_early", "to do"}, {"status_active", "in progress"}, {"status_closed", "complete | closed"},
		{"status_start", "in progress"}, {"status_done", "complete"},
		{"prefix_front", "front-"}, {"prefix_module", "mod-"}, {"prefix_area", "area-"}, {"prefix_type", "type-"},
		{"checklist", "Small steps"}, {"stale_testing_days", "7"}, {"stale_hold_days", "14"},
		{"desc_sections", defaultDescSections},
	}
	for _, d := range defaults {
		if c.kv[d[0]] == "" {
			c.kv[d[0]] = d[1]
		}
	}
	// Set but empty turns rule 1 of 'ct stale' off, so only an absent key takes the default.
	if _, ok := c.kv["stale_testing"]; !ok {
		c.kv["stale_testing"] = c.kv["status_unverified"]
	}
	if _, ok := c.kv["stale_testing_to"]; !ok {
		c.kv["stale_testing_to"] = c.kv["status_done"]
	}
	for _, k := range []string{"workspace", "space", "list"} {
		if c.kv[k] == "" {
			return nil, fmt.Errorf("%s has no '%s'", c.Path, k)
		}
	}
	if c.kv["token_cmd"]+c.kv["token_file"] == "" {
		return nil, fmt.Errorf("%s has neither 'token_cmd' nor 'token_file'", c.Path)
	}
	if fi, err := os.Stat(c.Taxonomy); err != nil || fi.Size() == 0 {
		return nil, fmt.Errorf("no taxonomy (%s) — see taxonomy.tsv.example", c.Taxonomy)
	}
	if err := c.readTaxonomy(); err != nil {
		return nil, err
	}
	return c, nil
}

func blankOrComment(line string) bool {
	t := strings.TrimLeft(line, " \t\r\v\f")
	return t == "" || t[0] == '#'
}

func (c *Config) readTaxonomy() error {
	f, err := os.Open(c.Taxonomy)
	if err != nil {
		return fmt.Errorf("no taxonomy (%s) — see taxonomy.tsv.example", c.Taxonomy)
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		if blankOrComment(line) {
			continue
		}
		col := strings.Split(line, "\t")
		get := func(i int) string {
			if i < len(col) {
				return strings.TrimSpace(col[i])
			}
			return ""
		}
		r := TaxRow{Kind: strings.ToLower(get(0)), Tag: strings.ToLower(get(1)), Definition: get(2), Epic: get(3), DefaultFront: get(4)}
		if r.Kind == "kind" || r.Tag == "" {
			continue
		}
		c.tax = append(c.tax, r)
		c.kindOf[r.Tag] = r.Kind
	}
	return sc.Err()
}

// Get is a config value as written ("" when absent).
func (c *Config) Get(key string) string { return c.kv[key] }

// Has reports whether the config sets key, empty or not.
func (c *Config) Has(key string) bool { _, ok := c.kv[key]; return ok }

// List is a '|'-separated value: lower case, trimmed, empty items dropped.
func (c *Config) List(key string) []string { return splitList(c.kv[key]) }

func splitList(v string) []string {
	var out []string
	for _, s := range strings.Split(v, "|") {
		if s = strings.TrimSpace(strings.ToLower(s)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// First is the first item of a list value, "" without one.
func (c *Config) First(key string) string {
	if l := c.List(key); len(l) > 0 {
		return l[0]
	}
	return ""
}

// Statuses are the configured statuses of a group: early, active, info, closed, start, done,
// unverified.
func (c *Config) Statuses(group string) []string { return c.List("status_" + group) }

// StatusIs reports whether status (lower case) is one of a group's.
func (c *Config) StatusIs(status, group string) bool { return contains(c.Statuses(group), status) }

// Prefix is a kind's tag prefix.
func (c *Config) Prefix(kind string) string { return c.kv["prefix_"+kind] }

// Short is a tag without its kind's prefix.
func (c *Config) Short(kind, tag string) string { return strings.TrimPrefix(tag, c.Prefix(kind)) }

// KindOf is the taxonomy kind of a tag, "" for a tag outside it.
func (c *Config) KindOf(tag string) string { return c.kindOf[tag] }

// Tags are the taxonomy's tags of one kind, in its order.
func (c *Config) Tags(kind string) []string {
	var out []string
	for _, r := range c.tax {
		if r.Kind == kind {
			out = append(out, r.Tag)
		}
	}
	return out
}

// AllTags are every tag of the taxonomy, in its order.
func (c *Config) AllTags() []string {
	var out []string
	for _, r := range c.tax {
		out = append(out, r.Tag)
	}
	return out
}

// Tag is the full tag for a value given with or without its prefix, case ignored; a value the
// taxonomy does not have is refused with the ones it has.
func (c *Config) Tag(kind, value string) (string, error) {
	v := strings.TrimSpace(strings.ToLower(value))
	known := c.Tags(kind)
	if contains(known, v) {
		return v, nil
	}
	if p := c.Prefix(kind); contains(known, p+v) {
		return p + v, nil
	}
	var b strings.Builder
	for _, t := range known {
		b.WriteString(c.Short(kind, t) + " ")
	}
	return "", fmt.Errorf("'%s' is no %s of the taxonomy — known: %s", value, kind, b.String())
}

// TagList is Tag for values separated by commas or white space.
func (c *Config) TagList(kind, values string) ([]string, error) {
	var out []string
	for _, v := range strings.FieldsFunc(values, func(r rune) bool { return r == ',' || isSpace(r) }) {
		t, err := c.Tag(kind, v)
		if err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, nil
}

// FrontTag is the tag of a front, the default one for "" or "default".
func (c *Config) FrontTag(front string) (string, error) {
	if front == "" {
		front = "default"
	}
	return c.Tag("front", front)
}

// Modules is a module list as short names, comma separated; a module outside the taxonomy is
// refused.
func (c *Config) Modules(values string) (string, error) {
	tags, err := c.TagList("module", values)
	if err != nil {
		return "", err
	}
	short := make([]string, len(tags))
	for i, t := range tags {
		short[i] = c.Short("module", t)
	}
	return strings.Join(short, ","), nil
}

// EpicOf is the epic the taxonomy names for an area tag.
func (c *Config) EpicOf(area string) string {
	for _, r := range c.tax {
		if r.Kind == "area" && r.Tag == area {
			return r.Epic
		}
	}
	return ""
}

// TagColor is the colour a new tag gets in the space, by its kind.
func (c *Config) TagColor(tag string) string {
	kind := ""
	for _, r := range c.tax {
		if r.Tag == tag {
			kind = r.Kind
			break
		}
	}
	switch kind {
	case "front":
		return "#1e88e5"
	case "module":
		return "#43a047"
	case "area":
		return "#fb8c00"
	case "type":
		return "#8e24aa"
	}
	return "#7b68ee"
}

// DescTemplate lists the sections a task's description is written in, one '## <name>' a line.
func (c *Config) DescTemplate() string {
	var lines []string
	for _, s := range strings.Split(c.kv["desc_sections"], "|") {
		if s = strings.TrimSpace(s); s != "" {
			lines = append(lines, "## "+s)
		}
	}
	return strings.Join(lines, "\n")
}

// Days is a whole number of days from the config; ok false when it is not one.
func (c *Config) Days(key string) (int, bool) {
	v := c.kv[key]
	if v == "" {
		return 0, false
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(v)
	return n, err == nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func isSpace(r rune) bool {
	return r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == '\v' || r == '\f'
}
