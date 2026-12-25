package clickup

import (
	"encoding/json/v2"
	"fmt"
	"strings"
)

// InvalidStatus is the outcome of a status its list does not have.
const InvalidStatus = 4

// Comment is a ClickUp comment, the fields hc-hive reads.
type Comment struct {
	ID   Str    `json:"id"`
	Text string `json:"comment_text"`
	Date Str    `json:"date"`
	User struct {
		Username string `json:"username"`
	} `json:"user"`
}

// Comments are a task's comments, newest first. ClickUp gives 25 a page; the next page starts from
// the oldest comment of the one before (start, start_id). Pages are read until one comes short,
// the comments so far satisfy enough (nil: never), or 20 pages (500 comments, well past what a task
// gathers, so a runaway task costs at most 20 calls); more is true when older comments were left
// unread. err is set when ClickUp fails on a page or the deadline passes: the comments read so far
// are returned all the same.
func (c *Client) Comments(id string, enough func([]Comment) bool) (all []Comment, more bool, err error) {
	q, state := "", "more"
	for page := 0; page < 20; page++ {
		if page > 0 && c.Spent() {
			err = &APIError{Unavailable, "the deadline passed"}
			break
		}
		b, cerr := c.Call("GET", "/task/"+id+"/comment"+q, nil)
		if cerr != nil {
			err = cerr
			break
		}
		var p struct {
			Comments []Comment `json:"comments"`
		}
		if json.Unmarshal(b, &p) != nil {
			err = &APIError{Unavailable, "GET /task/" + id + "/comment: unreadable answer"}
			break
		}
		// A page may begin with the comment it starts from: one seen already is not taken twice.
		seen := map[Str]bool{}
		for _, x := range all {
			if x.ID != "" {
				seen[x.ID] = true
			}
		}
		var fresh []Comment
		for _, x := range p.Comments {
			if x.ID == "" || !seen[x.ID] {
				fresh = append(fresh, x)
			}
		}
		all = append(all, fresh...)
		switch {
		case len(p.Comments) < 25 || len(fresh) == 0:
			state = "end"
		case enough != nil && enough(all):
			state = "enough"
		default:
			state = "more"
		}
		if len(all) > 0 {
			last := all[len(all)-1]
			q = "?start=" + string(last.Date) + "&start_id=" + uri(string(last.ID))
		}
		if state != "more" {
			break
		}
	}
	return all, state != "end", err
}

// norm is text with every run of white space one space, trimmed: how comments are compared.
func norm(s string) string { return strings.Join(strings.Fields(s), " ") }

// HasComment reports whether the task has a comment equal to text (white space aside), or with
// contains one holding it. An error when ClickUp could not be read to the end and the comment was
// not found in what was read.
func (c *Client) HasComment(id, text string, contains bool) (bool, error) {
	want := norm(text)
	match := func(list []Comment) bool {
		for _, x := range list {
			n := norm(x.Text)
			if contains && strings.Contains(n, want) || !contains && n == want {
				return true
			}
		}
		return false
	}
	list, _, err := c.Comments(id, match)
	if match(list) {
		return true, nil
	}
	if err != nil {
		return false, &APIError{Unavailable, err.Error()}
	}
	return false, nil
}

// PostComment comments on a task. Before a retry it looks for the marker the text carries (else
// for the text itself): an attempt that timed out may have landed, and a retry must not double it.
func (c *Client) PostComment(id, text, marker string) error {
	look, contains := text, false
	if marker != "" {
		look, contains = marker, true
	}
	body := struct {
		Text   string `json:"comment_text"`
		Notify bool   `json:"notify_all"`
	}{text, false}
	_, err := c.Guarded("POST", "/task/"+id+"/comment", body, func() bool {
		ok, _ := c.Once().HasComment(id, look, contains)
		return ok
	})
	return err
}

// CommentOnce comments unless the task has the comment (or its marker) already. When the look took
// what was left of the deadline the comment waits (an Unavailable error): the sync makes it.
func (c *Client) CommentOnce(id, text, marker string) error {
	look, contains := text, false
	if marker != "" {
		look, contains = marker, true
	}
	ok, err := c.HasComment(id, look, contains)
	if ok {
		return nil
	}
	if err != nil {
		return err
	}
	if c.Spent() {
		return &APIError{Unavailable, "the deadline passed"}
	}
	return c.PostComment(id, text, marker)
}

// EnsureTag creates a taxonomy tag the space does not have yet, coloured by its kind.
func (c *Client) EnsureTag(tag string) error {
	if c.spaceTags == nil {
		b, err := c.Call("GET", "/space/"+c.Cfg.Get("space")+"/tag", nil)
		if err != nil {
			return err
		}
		var v struct {
			Tags []struct {
				Name string `json:"name"`
			} `json:"tags"`
		}
		json.Unmarshal(b, &v)
		c.spaceTags = map[string]bool{}
		for _, t := range v.Tags {
			c.spaceTags[strings.ToLower(t.Name)] = true
		}
	}
	if c.spaceTags[tag] {
		return nil
	}
	type tagBody struct {
		Name string `json:"name"`
		FG   string `json:"tag_fg"`
		BG   string `json:"tag_bg"`
	}
	body := struct {
		Tag tagBody `json:"tag"`
	}{tagBody{tag, "#ffffff", c.Cfg.TagColor(tag)}}
	if _, err := c.Call("POST", "/space/"+c.Cfg.Get("space")+"/tag", body); err != nil {
		return err
	}
	c.spaceTags[tag] = true
	return nil
}

// TagsChange adds and removes tags of a task; a tag it has (or lacks) already is left alone.
func (c *Client) TagsChange(t *Task, add, del []string) error {
	have := t.TagNames()
	var added, removed []string
	defer func() {
		if len(added)+len(removed) == 0 {
			return
		}
		c.noteWrite(t.ID, func(r *Row) {
			for _, g := range added {
				c.noteTag(r, g, true)
			}
			for _, g := range removed {
				c.noteTag(r, g, false)
			}
		})
	}()
	for _, g := range add {
		if g == "" || contains(have, g) {
			continue
		}
		if err := c.EnsureTag(g); err != nil {
			return err
		}
		if _, err := c.Call("POST", "/task/"+t.ID+"/tag/"+uri(g), nil); err != nil {
			return err
		}
		added = append(added, g)
	}
	for _, g := range del {
		if g == "" || !contains(have, g) {
			continue
		}
		if _, err := c.Call("DELETE", "/task/"+t.ID+"/tag/"+uri(g), nil); err != nil {
			return err
		}
		removed = append(removed, g)
	}
	return nil
}

// TagsSet leaves the task with exactly these tags of a kind.
func (c *Client) TagsSet(t *Task, kind string, tags []string) error {
	var del []string
	for _, g := range t.Kind(c.Cfg, kind) {
		if !contains(tags, g) {
			del = append(del, g)
		}
	}
	return c.TagsChange(t, tags, del)
}

// SetParent makes parent the task's parent.
func (c *Client) SetParent(t *Task, parent string) error {
	if string(t.Parent) == parent {
		return nil
	}
	if t.ID == parent {
		return fmt.Errorf("%s cannot be its own parent", t.ID)
	}
	_, err := c.Call("PUT", "/task/"+t.ID, struct {
		Parent string `json:"parent"`
	}{parent})
	if err == nil {
		c.noteWrite(t.ID, func(r *Row) { r.Parent = parent })
	}
	return err
}

// NormStatus is a status as drones write it, as a status name: done, complete and completed mean
// the first status of status_done.
func (c *Config) NormStatus(s string) string {
	s = strings.TrimSpace(strings.ToLower(s))
	switch s {
	case "done", "complete", "completed":
		return c.First("status_done")
	}
	return s
}

// StatusValid checks a status against a list's statuses: an *APIError with code InvalidStatus for
// one it does not have, Unavailable when ClickUp is down.
func (c *Client) StatusValid(list, status string) error {
	st, ok := c.statuses[list]
	if !ok {
		var err error
		if st, err = c.ListStatuses(list); err != nil {
			return &APIError{Unavailable, err.Error()}
		}
		c.statuses[list] = st
	}
	if contains(st, status) {
		return nil
	}
	return &APIError{InvalidStatus, fmt.Sprintf("status '%s' is not one of: %s", status, strings.Join(st, ", "))}
}

// SetStatus moves the task to status (normalised), validated against its list's statuses.
func (c *Client) SetStatus(t *Task, status string) error {
	status = c.Cfg.NormStatus(status)
	if t.StatusLow() == status {
		return nil
	}
	list := string(t.List.ID)
	if list == "" {
		list = c.Cfg.Get("list")
	}
	if err := c.StatusValid(list, status); err != nil {
		return err
	}
	_, err := c.Call("PUT", "/task/"+t.ID, struct {
		Status string `json:"status"`
	}{status})
	if err == nil {
		c.noteWrite(t.ID, func(r *Row) { r.Status = status })
	}
	return err
}

// SetFront hands a task to another front, with a comment saying why.
func (c *Client) SetFront(t *Task, front, why string) error {
	old := strings.Join(t.Kind(c.Cfg, "front"), ",")
	if old == front {
		return nil
	}
	if err := c.TagsSet(t, "front", []string{front}); err != nil {
		return err
	}
	if old == "" {
		old = "no front"
	}
	return c.PostComment(t.ID, "🤖 task handed over from "+old+" to "+front+": "+why, "")
}

// PRs are the pull requests the reports of drones named in the task's latest comments.
func (c *Client) PRs(id string) []string {
	b, err := c.Call("GET", "/task/"+id+"/comment", nil)
	if err != nil {
		return nil
	}
	var p struct {
		Comments []Comment `json:"comments"`
	}
	json.Unmarshal(b, &p)
	return prLines(p.Comments)
}

func prLines(list []Comment) []string {
	var out []string
	for _, x := range list {
		for _, l := range strings.Split(x.Text, "\n") {
			if pr, ok := strings.CutPrefix(l, "PR: "); ok && !contains(out, pr) {
				out = append(out, pr)
			}
		}
	}
	return out
}
