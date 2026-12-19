package clickup

import (
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The suite's section "the retry guard" (test-clickup.sh, bash mode, cu_probe: cu_ready && cu_comment):
// before a retry that does not follow a 429 the write looks whether its attempt landed; a look that
// fails is one attempt and does not stop the retry; a 429 changed nothing, so its retry has no look.
func TestParityRetryGuard(t *testing.T) {
	w := newParityWorld(t)
	writeFile(t, filepath.Join(w.fake, "tasks", "tq103.json"),
		`{"id":"tq103","name":"Queue: comment","status":{"status":"backlog","type":"open"},"tags":[],"list":{"id":"9012345678"},"date_updated":"1000"}`+"\n")
	c := w.client(t, nil)

	cases := []struct {
		name, fail, text string
		looks            int
	}{
		{"a guard that fails is one attempt, then the write is retried",
			"503 1 POST /task/tq103/comment\n503 9 GET /task/tq103/comment\n", "guard probe one", 1},
		{"a 429 changed nothing: no guard before its retry",
			"429 1 POST /task/tq103/comment\n", "guard probe two", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			writeFile(t, filepath.Join(w.fake, "fail"), tc.fail)
			before := countPrefix(w.requests(t), "GET /task/tq103/comment")
			err := c.PostComment("tq103", tc.text, tc.text)
			looks := countPrefix(w.requests(t), "GET /task/tq103/comment") - before
			if err != nil {
				t.Errorf("PostComment: %v", err)
			}
			if looks != tc.looks {
				t.Errorf("looks before the retry: %d, want %d", looks, tc.looks)
			}
			if n := commentsHolding(t, w, "tq103", tc.text); n != 1 {
				t.Errorf("comments holding %q: %d, want 1", tc.text, n)
			}
		})
	}
}

// commentsHolding counts the fake's comments on a task whose text holds s.
func commentsHolding(t *testing.T, w *parityWorld, id, s string) int {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(w.fake, "comments", id+".json"))
	if err != nil {
		t.Fatal(err)
	}
	var list []struct {
		Text string `json:"comment_text"`
	}
	if err := json.Unmarshal(b, &list); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, x := range list {
		if strings.Contains(x.Text, s) {
			n++
		}
	}
	return n
}
