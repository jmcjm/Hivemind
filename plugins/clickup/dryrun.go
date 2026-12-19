package clickup

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// dryOverlay is what a dry run's simulated writes changed, per task id: a later read of the task
// (or of its comments) in the same run sees them, as it would see the real writes. Only the writes
// the sync makes are kept: a task's status, its tags and its comments.
type dryOverlay struct {
	status   map[string]string
	tags     map[string][]tagChange
	comments map[string][]Comment
	n        int
}

type tagChange struct {
	tag string
	add bool
}

// EnableDryRun makes the client a dry run's: every call but a GET goes to note in place of
// ClickUp, is never sent and succeeds with an empty body; what it would have changed is applied to
// the answers of the GETs after it.
func (c *Client) EnableDryRun(note func(method, path string, body []byte)) {
	c.DryRun = note
	c.dry = &dryOverlay{status: map[string]string{}, tags: map[string][]tagChange{}, comments: map[string][]Comment{}}
}

// taskPath splits /task/<id>[/<what>[/<arg>]][?query] into its parts; ok is false for another path.
func taskPath(path string) (id, what, arg, query string, ok bool) {
	path, query, _ = strings.Cut(path, "?")
	f := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(f) < 2 || f[0] != "task" || f[1] == "" {
		return "", "", "", "", false
	}
	id = f[1]
	if len(f) > 2 {
		what = f[2]
	}
	if len(f) > 3 {
		arg, _ = url.PathUnescape(f[3])
	}
	return id, what, arg, query, true
}

// note keeps what a simulated write changes.
func (o *dryOverlay) note(method, path string, body []byte) {
	id, what, arg, _, ok := taskPath(path)
	if !ok {
		return
	}
	switch {
	case method == "PUT" && what == "":
		var v struct {
			Status *string `json:"status"`
		}
		if json.Unmarshal(body, &v) == nil && v.Status != nil {
			o.status[id] = *v.Status
		}
	case what == "tag" && arg != "" && (method == "POST" || method == "DELETE"):
		o.tags[id] = append(o.tags[id], tagChange{arg, method == "POST"})
	case method == "POST" && what == "comment":
		var v struct {
			Text string `json:"comment_text"`
		}
		if json.Unmarshal(body, &v) == nil {
			o.n++
			cm := Comment{ID: Str("dry-run-" + strconv.Itoa(o.n)), Text: v.Text, Date: Str(strconv.FormatInt(time.Now().UnixMilli(), 10))}
			o.comments[id] = append([]Comment{cm}, o.comments[id]...) // newest first
		}
	}
}

// patch applies the simulated writes to a GET's answer: a task's status and tags, the first page
// of its comments. An answer it cannot read is left as it is.
func (o *dryOverlay) patch(cfg *Config, path string, out []byte) []byte {
	id, what, _, query, ok := taskPath(path)
	if !ok {
		return out
	}
	var obj map[string]jsontext.Value
	if json.Unmarshal(out, &obj) != nil {
		return out
	}
	switch {
	case what == "":
		_, hasStatus := o.status[id]
		if !hasStatus && len(o.tags[id]) == 0 {
			return out
		}
		if st, ok := o.status[id]; ok {
			typ := "custom"
			if cfg.StatusIs(st, "closed") {
				typ = "closed"
			}
			b, _ := json.Marshal(map[string]string{"status": st, "type": typ})
			obj["status"] = b
		}
		if changes := o.tags[id]; len(changes) > 0 {
			var tags []map[string]jsontext.Value
			json.Unmarshal(obj["tags"], &tags)
			name := func(t map[string]jsontext.Value) string {
				var s string
				json.Unmarshal(t["name"], &s)
				return s
			}
			for _, ch := range changes {
				var keep []map[string]jsontext.Value
				for _, t := range tags {
					if name(t) != ch.tag {
						keep = append(keep, t)
					}
				}
				if ch.add {
					b, _ := json.Marshal(ch.tag)
					keep = append(keep, map[string]jsontext.Value{"name": b})
				}
				tags = keep
			}
			if tags == nil {
				tags = []map[string]jsontext.Value{}
			}
			obj["tags"], _ = json.Marshal(tags)
		}
	case what == "comment" && query == "" && len(o.comments[id]) > 0:
		var list []jsontext.Value
		json.Unmarshal(obj["comments"], &list)
		var added []jsontext.Value
		for _, cm := range o.comments[id] {
			b, _ := json.Marshal(cm)
			added = append(added, b)
		}
		obj["comments"], _ = json.Marshal(append(added, list...))
	default:
		return out
	}
	b, err := json.Marshal(obj)
	if err != nil {
		return out
	}
	return b
}
