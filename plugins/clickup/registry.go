package clickup

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

// Cache timing, as the bash version had it.
const (
	RegistryTTL     = 600  // 'ct find' refreshes a cache older than this, the sync one not fully refreshed for this long
	RegistryStale   = 3600 // the gate refreshes the whole cache, not only its changed tasks, once its last full refresh is older
	RegistryOverlap = 120  // the changed tasks are those updated since the last refresh began, less this (clock skew)
)

const rowHeader = "id\tstatus\tfront\tmodules\tarea\tparent\tname\tupdated"

// Row is a task in registry.tsv: status lower case; front, modules and area short names, comma
// joined; updated "YYYY-MM-DD HH:MM" local time.
type Row struct {
	ID, Status, Front, Modules, Area, Parent, Name, Updated string
}

func (r Row) tsv() string {
	return strings.Join([]string{r.ID, r.Status, r.Front, r.Modules, r.Area, r.Parent, r.Name, r.Updated}, "\t")
}

func parseRow(line string) Row {
	f := strings.Split(line, "\t")
	for len(f) < 8 {
		f = append(f, "")
	}
	return Row{f[0], f[1], f[2], f[3], f[4], f[5], f[6], f[7]}
}

// Registry is the task cache, $HIVE_DIR/clickup/registry.tsv. Its mtime is the time the refresh
// that wrote it began: the next catch-up starts from there. registry.full's mtime is when the last
// full refresh began.
type Registry struct {
	Path, Full string
	cfg        *Config
}

// Registry is the client's task cache.
func (c *Client) Registry() *Registry {
	return &Registry{Path: filepath.Join(c.Cfg.Dir, "registry.tsv"), Full: filepath.Join(c.Cfg.Dir, "registry.full"), cfg: c.Cfg}
}

// Exists reports whether there is a cache.
func (r *Registry) Exists() bool { _, err := os.Stat(r.Path); return err == nil }

// ModTime is the cache's mtime.
func (r *Registry) ModTime() time.Time {
	fi, err := os.Stat(r.Path)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// age is the seconds since a file's mtime, a lot without the file.
func age(path string) int64 {
	fi, err := os.Stat(path)
	if err != nil {
		return 999999999
	}
	return time.Now().Unix() - fi.ModTime().Unix()
}

// Rows are the cache's rows, nil without a cache.
func (r *Registry) Rows() []Row {
	b, err := os.ReadFile(r.Path)
	if err != nil {
		return nil
	}
	return rowsOf(string(b))
}

// rowsOf are the rows of a registry file's text, the header skipped.
func rowsOf(text string) []Row {
	var out []Row
	for i, line := range strings.Split(text, "\n") {
		if i == 0 || line == "" {
			continue
		}
		out = append(out, parseRow(line))
	}
	return out
}

// write puts rows into the cache, the first row of an id winning, atomically, its mtime began.
func (r *Registry) write(rows []Row, began time.Time) error {
	if err := os.MkdirAll(filepath.Dir(r.Path), 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(r.Path), ".registry.")
	if err != nil {
		return err
	}
	var b strings.Builder
	b.WriteString(rowHeader + "\n")
	seen := map[string]bool{}
	for _, row := range rows {
		if row.ID == "" || seen[row.ID] {
			continue
		}
		seen[row.ID] = true
		b.WriteString(row.tsv() + "\n")
	}
	_, err = io.WriteString(tmp, b.String())
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(tmp.Name(), 0o644)
	}
	if err == nil {
		err = os.Chtimes(tmp.Name(), began, began)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), r.Path)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}

// noteWrite brings a task's row up to date with a write hive just made, so that 'ct find' does not
// show the old value until the cache is next refreshed. The cache keeps its time: the next catch-up
// still asks ClickUp for everything changed since. The rows and the time come from one opening, as
// in Catchup. A dry run wrote nothing; without a cache, or without the task in it, there is nothing
// to note, and a failure only leaves the row as it was.
func (c *Client) noteWrite(id string, change func(*Row)) {
	if c.DryRun != nil {
		return
	}
	r := c.Registry()
	f, err := os.Open(r.Path)
	if err != nil {
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return
	}
	b, err := io.ReadAll(f)
	if err != nil {
		return
	}
	rows := rowsOf(string(b))
	for i := range rows {
		if rows[i].ID == id {
			old := rows[i]
			if change(&rows[i]); rows[i] != old {
				r.write(rows, fi.ModTime())
			}
			return
		}
	}
}

// noteTag puts a tag added to a task, or removed from it, into its row.
func (c *Client) noteTag(row *Row, tag string, added bool) {
	kind := c.Cfg.KindOf(tag)
	field := map[string]*string{"front": &row.Front, "module": &row.Modules, "area": &row.Area}[kind]
	if field == nil {
		return
	}
	short := c.Cfg.Short(kind, tag)
	var list []string
	for _, x := range strings.Split(*field, ",") {
		if x != "" && x != short {
			list = append(list, x)
		}
	}
	if added {
		list = append(list, short)
	}
	*field = strings.Join(list, ",")
}

func rowsOfTasks(c *Config, tasks []*Task) []Row {
	out := make([]Row, len(tasks))
	for i, t := range tasks {
		out[i] = t.Row(c)
	}
	return out
}

// Refresh rewrites the whole cache: the open tasks plus those closed in the last 30 days.
func (c *Client) Refresh() error {
	r := c.Registry()
	began := time.Now()
	open, err := c.spaceTasks(false, 0)
	if err != nil {
		return err
	}
	closed, err := c.spaceTasks(true, (began.Unix()-30*86400)*1000)
	if err != nil {
		return err
	}
	if err := r.write(append(rowsOfTasks(c.Cfg, open), rowsOfTasks(c.Cfg, closed)...), began); err != nil {
		return err
	}
	if f, err := os.OpenFile(r.Full, os.O_CREATE|os.O_WRONLY, 0o644); err == nil {
		f.Close()
	}
	return os.Chtimes(r.Full, began, began)
}

// Catchup brings the cache up to date by the tasks updated since its last refresh, closed ones
// too; a full refresh when there is no cache or its last full refresh is older than
// RegistryStale. A task deleted or moved out of the space is in no listing: it stays in the cache
// until the next full refresh, so the gate checks a collision with it (Vanished). The rows it
// starts from and their time come from one opening of the cache: one written meanwhile (a slow
// full refresh of the sync, stamped when it began) is never merged under this catch-up's later
// time.
func (c *Client) Catchup() error {
	r := c.Registry()
	if !r.Exists() || age(r.Full) >= RegistryStale {
		return c.Refresh()
	}
	began := time.Now()
	f, err := os.Open(r.Path)
	if err != nil {
		return c.Refresh()
	}
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	b, err := io.ReadAll(f)
	f.Close()
	if err != nil {
		return err
	}
	since := (fi.ModTime().Unix() - RegistryOverlap) * 1000
	changed, err := c.spaceTasks(true, since)
	if err != nil {
		return err
	}
	return r.write(append(rowsOfTasks(c.Cfg, changed), rowsOf(string(b))...), began)
}

// Vanished are the tasks among the collisions ClickUp no longer has in the space (deleted, or moved
// out of it since the last full refresh), dropped from the cache. A task ClickUp does not answer
// for stays: a collision is never waived on a guess.
func (c *Client) Vanished(col []Collision) []string {
	var gone []string
	for _, x := range col {
		if x.ID == "" || x.Status == "?" { // only a drone's claim: the cache has no such task
			continue
		}
		t, _, err := c.GetTask(x.ID)
		if Code(err) == NotFound || err == nil && t.Space.ID != "" && string(t.Space.ID) != c.Cfg.Get("space") {
			gone = append(gone, x.ID)
		}
	}
	if len(gone) == 0 {
		return nil
	}
	r := c.Registry()
	var keep []Row
	for _, row := range r.Rows() {
		if !contains(gone, row.ID) {
			keep = append(keep, row)
		}
	}
	r.write(keep, r.ModTime())
	return gone
}

// RegistryReady is a cache no older than maxAge seconds when ClickUp answers, else the cache as it
// is with a warning on warn (cached true). An error when there is neither.
func (c *Client) RegistryReady(maxAge int64, warn io.Writer) (cached bool, err error) {
	r := c.Registry()
	if r.Exists() && age(r.Path) < maxAge {
		return false, nil
	}
	err = c.Ready()
	if err == nil {
		if err = c.Refresh(); err == nil {
			return false, nil
		}
	}
	say(warn, "%v", err)
	if !r.Exists() {
		return false, fmt.Errorf("ClickUp unreachable and no cache (%s)", r.Path)
	}
	say(warn, "ClickUp unreachable — using the cache from %s", r.ModTime().Format("2006-01-02 15:04"))
	return true, nil
}

// anyOf reports whether the comma list have holds any of want (comma separated); an empty want
// matches everything.
func anyOf(have, want string) bool {
	if want == "" {
		return true
	}
	for _, w := range strings.Split(want, ",") {
		if strings.Contains(","+have+",", ","+w+",") {
			return true
		}
	}
	return false
}

// FilterRows are the rows with any of the modules, the area and the front (short names, comma
// separated; empty matches everything), closed ones only withClosed.
func (r *Registry) FilterRows(rows []Row, modules, area, front string, withClosed bool) []Row {
	closed := r.cfg.Statuses("closed")
	var out []Row
	for _, x := range rows {
		if anyOf(x.Front, front) && anyOf(x.Modules, modules) && anyOf(x.Area, area) && (withClosed || !contains(closed, x.Status)) {
			out = append(out, x)
		}
	}
	return out
}

// Match are the rows whose name holds at least half of the words, best first. A word counts from
// 3 letters and is cut to its first 6, so inflected endings still match.
func Match(rows []Row, words ...string) []Row {
	var stems []string
	for _, w := range strings.FieldsFunc(strings.ToLower(strings.Join(words, " ")), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if rs := []rune(w); len(rs) >= 3 {
			stems = append(stems, string(rs[:min(6, len(rs))]))
		}
	}
	if len(stems) == 0 {
		return nil
	}
	need := (len(stems) + 1) / 2
	type hit struct {
		n    int
		line string
		row  Row
	}
	var hits []hit
	for _, x := range rows {
		name, n := strings.ToLower(x.Name), 0
		for _, s := range stems {
			if strings.Contains(name, s) {
				n++
			}
		}
		if n >= need {
			hits = append(hits, hit{n, x.tsv(), x})
		}
	}
	// sort -k1,1nr, then sort's last resort: the whole line.
	sort.Slice(hits, func(i, j int) bool {
		if hits[i].n != hits[j].n {
			return hits[i].n > hits[j].n
		}
		return hits[i].line < hits[j].line
	})
	out := make([]Row, len(hits))
	for i, h := range hits {
		out[i] = h.row
	}
	return out
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// PrintRows writes the table of rows with its header.
func PrintRows(w io.Writer, rows []Row) {
	fmt.Fprintf(w, "%-11s %-20s %-10s %-16s %-18s %-11s %s\n", "id", "status", "front", "modules", "area", "parent", "name")
	for _, x := range rows {
		fmt.Fprintf(w, "%-11s %-20s %-10s %-16s %-18s %-11s %s\n", x.ID, x.Status, dash(x.Front), dash(x.Modules), dash(x.Area), dash(x.Parent), x.Name)
	}
}

// say writes a diagnostic line, prefixed as every one of the plugin's.
func say(w io.Writer, format string, a ...any) {
	if w != nil {
		fmt.Fprintf(w, "clickup: "+commands(format)+"\n", a...)
	}
}
