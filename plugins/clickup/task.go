package clickup

import (
	"encoding/json/v2"
	"strconv"
	"strings"
	"time"
)

// Str is a JSON value read as text: a string as it is, a number as written, null or anything
// else as "". ClickUp gives ids and dates sometimes as strings, sometimes as numbers.
type Str string

func (s *Str) UnmarshalJSON(b []byte) error {
	*s = ""
	switch {
	case len(b) > 0 && b[0] == '"':
		var v string
		if err := json.Unmarshal(b, &v); err != nil {
			return err
		}
		*s = Str(v)
	case len(b) > 0 && (b[0] == '-' || b[0] >= '0' && b[0] <= '9'):
		*s = Str(b)
	}
	return nil
}

// Task is a ClickUp task, the fields hc-hive reads.
type Task struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	URL    string `json:"url"`
	Status struct {
		Status string `json:"status"`
		Type   string `json:"type"`
	} `json:"status"`
	Tags []struct {
		Name string `json:"name"`
	} `json:"tags"`
	Parent Str `json:"parent"`
	List   struct {
		ID Str `json:"id"`
	} `json:"list"`
	Space struct {
		ID Str `json:"id"`
	} `json:"space"`
	DateUpdated         Str     `json:"date_updated"`
	DateCreated         Str     `json:"date_created"`
	TextContent         *string `json:"text_content"`
	Description         *string `json:"description"`
	MarkdownDescription *string `json:"markdown_description"`
	Subtasks            []Task  `json:"subtasks"`
	Checklists          []struct {
		ID    Str    `json:"id"`
		Name  string `json:"name"`
		Items []struct {
			Name string `json:"name"`
		} `json:"items"`
	} `json:"checklists"`
	LinkedTasks []struct {
		TaskID Str `json:"task_id"`
		LinkID Str `json:"link_id"`
	} `json:"linked_tasks"`
	Assignees []struct {
		Username string `json:"username"`
		Email    string `json:"email"`
		ID       Str    `json:"id"`
	} `json:"assignees"`
}

// ParseTask reads a task from JSON.
func ParseTask(b []byte) (*Task, error) {
	var t Task
	if err := json.Unmarshal(b, &t); err != nil {
		return nil, err
	}
	return &t, nil
}

// StatusLow is the task's status in lower case.
func (t *Task) StatusLow() string { return strings.ToLower(t.Status.Status) }

// TagNames are the task's tags in lower case.
func (t *Task) TagNames() []string {
	out := make([]string, len(t.Tags))
	for i, g := range t.Tags {
		out[i] = strings.ToLower(g.Name)
	}
	return out
}

// HasTag reports whether the task has tag (lower case).
func (t *Task) HasTag(tag string) bool { return contains(t.TagNames(), tag) }

// Kind are the task's tags of one taxonomy kind, full, in the task's order.
func (t *Task) Kind(c *Config, kind string) []string {
	var out []string
	for _, n := range t.TagNames() {
		if c.KindOf(n) == kind {
			out = append(out, n)
		}
	}
	return out
}

// Short are the task's tags of one kind without the kind's prefix.
func (t *Task) Short(c *Config, kind string) []string {
	tags := t.Kind(c, kind)
	for i, g := range tags {
		tags[i] = strings.TrimPrefix(g, c.Prefix(kind))
	}
	return tags
}

// Closed reports whether the task is closed: a closed status type or a status of status_closed.
func (t *Task) Closed(c *Config) bool {
	return t.Status.Type == "closed" || c.StatusIs(t.StatusLow(), "closed")
}

// Updated is date_updated in milliseconds, 0 without one.
func (t *Task) Updated() int64 { return ms(string(t.DateUpdated)) }

func ms(s string) int64 {
	if s == "" {
		return 0
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0
	}
	return int64(f)
}

// localMinute is a time in milliseconds as the registry and 'ct show' print it.
func localMinute(msec int64) string {
	return time.Unix(msec/1000, 0).Local().Format("2006-01-02 15:04")
}

// Row is the task as a registry row.
func (t *Task) Row(c *Config) Row {
	return Row{
		ID: t.ID, Status: t.StatusLow(),
		Front: strings.Join(t.Short(c, "front"), ","), Modules: strings.Join(t.Short(c, "module"), ","),
		Area: strings.Join(t.Short(c, "area"), ","), Parent: string(t.Parent),
		Name: oneLine(t.Name), Updated: localMinute(t.Updated()),
	}
}

// oneLine is s with tabs and line breaks turned into spaces, for a TSV field or a table cell.
func oneLine(s string) string {
	return strings.NewReplacer("\t", " ", "\n", " ", "\r", " ").Replace(s)
}

// uri is s percent-encoded as jq's @uri does: everything but A-Z a-z 0-9 - _ . ~.
func uri(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if ch >= 'A' && ch <= 'Z' || ch >= 'a' && ch <= 'z' || ch >= '0' && ch <= '9' || ch == '-' || ch == '_' || ch == '.' || ch == '~' {
			b.WriteByte(ch)
		} else {
			b.WriteString("%" + strings.ToUpper(strconv.FormatInt(int64(ch)|0x100, 16)[1:]))
		}
	}
	return b.String()
}

// GetTask reads a task with its subtasks.
func (c *Client) GetTask(id string) (*Task, []byte, error) {
	b, err := c.Call("GET", "/task/"+id+"?include_subtasks=true", nil)
	if err != nil {
		return nil, nil, err
	}
	t, err := ParseTask(b)
	if err != nil {
		return nil, nil, &APIError{Unavailable, "GET /task/" + id + ": unreadable answer: " + err.Error()}
	}
	return t, b, nil
}

// spaceTasks are every task of the space (closed ones with includeClosed, those updated after
// sinceMs when it is not 0), decisions left out: they are no tasks. At most 50 pages.
func (c *Client) spaceTasks(includeClosed bool, sinceMs int64) ([]*Task, error) {
	q := "space_ids%5B%5D=" + c.Cfg.Get("space") + "&subtasks=true&include_closed=" + strconv.FormatBool(includeClosed)
	if sinceMs != 0 {
		q += "&date_updated_gt=" + strconv.FormatInt(sinceMs, 10)
	}
	dl := c.Cfg.Get("decision_list")
	var out []*Task
	for page := 0; page < 50; page++ {
		b, err := c.Call("GET", "/team/"+c.Cfg.Get("workspace")+"/task?"+q+"&page="+strconv.Itoa(page), nil)
		if err != nil {
			return nil, err
		}
		var p struct {
			Tasks    []*Task `json:"tasks"`
			LastPage bool    `json:"last_page"`
		}
		if err := json.Unmarshal(b, &p); err != nil {
			return nil, &APIError{Unavailable, "GET /team/…/task: unreadable answer: " + err.Error()}
		}
		for _, t := range p.Tasks {
			if dl == "" || string(t.List.ID) != dl {
				out = append(out, t)
			}
		}
		if len(p.Tasks) < 100 || p.LastPage {
			break
		}
	}
	return out, nil
}

// ListStatuses are a list's statuses in lower case (the space's when the list has none).
func (c *Client) ListStatuses(list string) ([]string, error) {
	read := func(path string) ([]string, error) {
		b, err := c.Call("GET", path, nil)
		if err != nil {
			return nil, err
		}
		var v struct {
			Statuses []struct {
				Status string `json:"status"`
			} `json:"statuses"`
		}
		json.Unmarshal(b, &v)
		var out []string
		for _, s := range v.Statuses {
			out = append(out, strings.ToLower(s.Status))
		}
		return out, nil
	}
	st, err := read("/list/" + list)
	if err != nil {
		return nil, err
	}
	if len(st) == 0 {
		return read("/space/" + c.Cfg.Get("space"))
	}
	return st, nil
}
