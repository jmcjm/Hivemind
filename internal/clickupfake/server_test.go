package clickupfake

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// call is one HTTP request and what it must answer. code 0 means the call must fail at the
// transport (no answer at all); body, when set, must be contained in the answer.
type call struct {
	method, path, body string
	auth               *string
	code               int
	want               string
}

// fixture is the directory every case starts from.
func fixture(t *testing.T) string {
	dir := t.TempDir()
	comments := make([]string, 30)
	for i := range comments {
		comments[i] = fmt.Sprintf(`{"id":"k%d","comment_text":"old %d","date":"1"}`, 29-i, 29-i)
	}
	files := map[string]string{
		"statuses.json":   `[{"status":"to do","type":"open"},{"status":"done","type":"closed"}]`,
		"space-tags.json": `[{"name":"x"}]`,
		"tasks/t1.json": `{"id":"t1","name":"One","status":{"status":"to do","type":"open"},"tags":[{"name":"b"}],
			"parent":null,"list":{"id":"L1"},"date_updated":"1000","custom":{"keep":1},"markdown_description":"# H",
			"checklists":[{"id":"clt10","name":"c","items":[]}]}`,
		"tasks/t2.json": `{"id":"t2","name":"Two","status":{"status":"done","type":"closed"},"tags":[],"parent":"t1",
			"list":{"id":"L1"},"date_updated":"3000"}`,
		"comments/t1.json": "[" + strings.Join(comments, ",") + "]",
	}
	for name, content := range files {
		writeFile(t, dir, name, content)
	}
	return dir
}

func writeFile(t *testing.T, dir, name, content string) {
	t.Helper()
	p := filepath.Join(dir, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(dir, name string) string {
	b, _ := os.ReadFile(filepath.Join(dir, name))
	return string(b)
}

// jq reads a file the way the shell suite does, so the test sees the files as the suite will.
func jq(t *testing.T, dir, name, filter string) string {
	t.Helper()
	out, err := exec.Command("jq", "-c", filter, filepath.Join(dir, name)).Output()
	if err != nil {
		t.Fatalf("jq %s %s: %v", filter, name, err)
	}
	return strings.TrimSpace(string(out))
}

func TestServer(t *testing.T) {
	if _, err := exec.LookPath("jq"); err != nil {
		t.Skip("jq is not installed")
	}
	bad := "pk_wrong"
	type want struct{ file, filter, value string }
	cases := []struct {
		name    string
		faults  map[string]string
		timeout time.Duration
		calls   []call
		files   []want
		check   func(t *testing.T, dir string)
	}{
		{name: "bad token", calls: []call{{method: "GET", path: "/task/t1", auth: &bad, code: 401, want: "OAUTH_025"}}},
		{name: "unknown route", calls: []call{{method: "GET", path: "/nope", code: 404, want: "Route not found"}}},
		{name: "unknown task", calls: []call{{method: "GET", path: "/task/zz", code: 401, want: "OAUTH_027"}}},
		{name: "get task", calls: []call{
			{method: "GET", path: "/task/t1", code: 200, want: `"subtasks":[{"id":"t2"`},
			{method: "GET", path: "/task/t1?include_markdown_description=true", code: 200, want: `"markdown_description":"# H"`},
		}, check: func(t *testing.T, dir string) {
			// Without the flag the description is left out.
			resp := get(t, dir, "/task/t1")
			if strings.Contains(resp, "markdown_description") {
				t.Errorf("markdown_description without include_markdown_description: %s", resp)
			}
		}},
		{name: "put status, name and markdown", calls: []call{
			{method: "PUT", path: "/task/t1", body: `{"status":"done","name":"New","markdown_content":"## T\n**b** x"}`, code: 200, want: `"name": "New"`},
		}, files: []want{
			{"tasks/t1.json", ".status", `{"status":"done","type":"closed"}`},
			{"tasks/t1.json", ".text_content", `"T\nb x"`},
			{"tasks/t1.json", ".date_updated | type", `"string"`},
			{"tasks/t1.json", ".custom", `{"keep":1}`},
		}},
		{name: "put unknown status", calls: []call{
			{method: "PUT", path: "/task/t1", body: `{"status":"nope"}`, code: 400, want: "CRTSK_001"},
		}, files: []want{{"tasks/t1.json", ".date_updated", `"1000"`}}},
		{name: "comment pages", calls: []call{
			{method: "GET", path: "/task/t1/comment", code: 200, want: `{"comments":[{"id":"k29"`},
			{method: "GET", path: "/task/t1/comment?start=1&start_id=k5", code: 200, want: `{"comments":[{"id":"k4"`},
		}},
		{name: "post comment", calls: []call{
			{method: "POST", path: "/task/t1/comment", body: `{"comment_text":"hi"}`, code: 200, want: `{"id":"c1"}`},
			{method: "POST", path: "/task/t2/comment", body: `{"comment_text":"` + strings.Repeat("é", 40001) + `"}`, code: 413, want: "COMM_160"},
		}, files: []want{
			{"comments/t1.json", "length", "31"},
			{"comments/t1.json", ".[0] | [.comment_text, (.id | test(\"^c[0-9]+30$\")), (.date | type), .user.username]", `["hi",true,"string","tester"]`},
		}},
		{name: "checklists", calls: []call{
			{method: "POST", path: "/task/t1/checklist", body: `{"name":"second"}`, code: 200, want: `{"checklist":{"id":"clt11","name":"second","items":[]}}`},
			{method: "POST", path: "/checklist/clt10/checklist_item", body: `{"name":"it"}`, code: 200, want: `"items":[{"id":"clt10-0","name":"it"}]`},
			{method: "POST", path: "/checklist/nope/checklist_item", body: `{"name":"it"}`, code: 404, want: "CHECK_004"},
		}, files: []want{{"tasks/t1.json", "[.checklists[].id]", `["clt10","clt11"]`}}},
		{name: "tags", calls: []call{
			{method: "POST", path: "/task/t1/tag/a%20b", code: 200, want: "{}"},
			{method: "POST", path: "/task/t1/tag/b", code: 200},
		}, files: []want{{"tasks/t1.json", "[.tags[].name]", `["a b","b"]`}}},
		{name: "untag", calls: []call{{method: "DELETE", path: "/task/t1/tag/b", code: 200}},
			files: []want{{"tasks/t1.json", ".tags", `[]`}}},
		{name: "link", calls: []call{
			{method: "POST", path: "/task/t1/link/t2", code: 200, want: `{"task":{"id":"t1"`},
			{method: "POST", path: "/task/t1/link/t2", code: 200},
		}, files: []want{
			{"tasks/t1.json", ".linked_tasks", `[{"task_id":"t2","link_id":"t1"}]`},
			{"tasks/t2.json", ".linked_tasks", `[{"task_id":"t2","link_id":"t1"}]`},
		}},
		{name: "delete task", calls: []call{{method: "DELETE", path: "/task/t2", code: 204}}, check: func(t *testing.T, dir string) {
			if _, err := os.Stat(filepath.Join(dir, "tasks/t2.json")); err == nil {
				t.Error("t2 still there")
			}
		}},
		{name: "create tasks", calls: []call{
			{method: "POST", path: "/list/L1/task", body: `{"name":"N","tags":["p"],"markdown_content":"# M"}`, code: 200, want: `"id": "t101"`},
			{method: "POST", path: "/list/L1/task", body: `{"name":"N2","status":"bad"}`, code: 400, want: "CRTSK_001"},
			{method: "POST", path: "/list/L1/task", body: `{"name":"N3","status":"done","parent":"t1"}`, code: 200, want: `"id": "t103"`},
		}, files: []want{
			{"seq", ".", "103"},
			{"tasks/t101.json", "[.status.status, .tags, .text_content, .markdown_description, .parent, (.date_created == .date_updated)]",
				`["to do",[{"name":"p"}],"M","# M",null,true]`},
			{"tasks/t101.json", "keys_unsorted", `["id","name","url","parent","list","status","tags","text_content","date_updated","date_created","markdown_description"]`},
			{"tasks/t103.json", "[.status.type, .parent]", `["closed","t1"]`},
		}},
		{name: "list tasks", calls: []call{
			{method: "GET", path: "/list/L1/task", code: 200, want: `{"tasks":[{"id":"t1"`},
			{method: "GET", path: "/list/L1/task?include_closed=true", code: 200, want: `"id":"t2"`},
			{method: "GET", path: "/list/L1/task?page=1", code: 200, want: `{"tasks":[],"last_page":true}`},
		}},
		{name: "list and space", calls: []call{
			{method: "GET", path: "/list/L1", code: 200, want: `{"id":"L1","statuses":[{"status":"to do"`},
			{method: "GET", path: "/space/S1", code: 200, want: `{"id":"S1","statuses":[{"status":"to do"`},
			{method: "POST", path: "/space/S1/tag", body: `{"tag":{"name":"y"}}`, code: 200, want: "{}"},
			{method: "GET", path: "/space/S1/tag", code: 200, want: `{"tags":[{"name":"x"},{"name":"y"}]}`},
		}},
		{name: "team tasks", calls: []call{
			{method: "GET", path: "/team/9/task?tags%5B%5D=b", code: 200, want: `{"tasks":[{"id":"t1"`},
			{method: "GET", path: "/team/9/task?include_closed=true&date_updated_gt=2000", code: 200, want: `{"tasks":[{"id":"t2"`},
			{method: "GET", path: "/team/9/task?page=2", code: 200, want: `{"tasks":[],"last_page":true}`},
		}},
		{name: "down", faults: map[string]string{"down": ""}, calls: []call{{method: "GET", path: "/task/t1"}},
			check: func(t *testing.T, dir string) {
				if readFile(dir, "requests.log") != "" {
					t.Error("a request that never connected was logged")
				}
			}},
		{name: "hang", faults: map[string]string{"hang": ""}, timeout: 200 * time.Millisecond,
			calls: []call{{method: "GET", path: "/task/t1"}}},
		{name: "hangwrites", faults: map[string]string{"hangwrites": ""}, timeout: 200 * time.Millisecond, calls: []call{
			{method: "GET", path: "/task/t1", code: 200},
			{method: "PUT", path: "/task/t1", body: `{"name":"x"}`},
		}, files: []want{{"tasks/t1.json", ".name", `"One"`}}},
		{name: "slow and stall", faults: map[string]string{"slow": "0.05", "stall": "0.05 GET /task/*\n9 PUT /task/*\n"},
			calls: []call{{method: "GET", path: "/task/t1/comment", code: 200}}},
		{name: "stall past the client", faults: map[string]string{"stall": "5 GET /task/*/comment\n"}, timeout: 200 * time.Millisecond,
			calls: []call{{method: "GET", path: "/task/t1/comment"}}},
		{name: "429", faults: map[string]string{"429": "1"}, calls: []call{
			{method: "GET", path: "/task/t1", code: 429, want: "Rate limit"},
			{method: "GET", path: "/task/t1", code: 200},
		}, files: []want{{"429", ".", "0"}}},
		{name: "refuse", faults: map[string]string{"refuse": "1"}, calls: []call{
			{method: "GET", path: "/task/t1", code: 400, want: "INPUT_002"},
		}},
		{name: "lost", faults: map[string]string{"lost": "2"}, calls: []call{
			{method: "POST", path: "/task/t1/comment", body: `{"comment_text":"x"}`, code: 500},
			{method: "POST", path: "/list/L1/task", body: `{"name":"N"}`, code: 500},
			{method: "POST", path: "/checklist/clt10/checklist_item", body: `{"name":"i"}`, code: 200},
		}, files: []want{
			{"comments/t1.json", ".[0].comment_text", `"x"`},
			{"tasks/t101.json", ".name", `"N"`},
			{"lost", ".", "0"},
		}},
		{name: "fail", faults: map[string]string{"fail": "- 1 GET /task/*\n503 1 GET /task/*\n401 1 PUT /task/*\n"}, calls: []call{
			{method: "GET", path: "/task/t1", code: 200},
			{method: "GET", path: "/task/t1", code: 503, want: `{"err":"Internal"}`},
			{method: "PUT", path: "/task/t1", body: `{"name":"x"}`, code: 401, want: "OAUTH_025"},
			{method: "GET", path: "/task/t1", code: 200, want: `"name":"One"`},
		}, check: func(t *testing.T, dir string) {
			if got, want := readFile(dir, "fail"), "- 0 GET /task/*\n503 0 GET /task/*\n401 0 PUT /task/*\n"; got != want {
				t.Errorf("fail file = %q, want %q", got, want)
			}
		}},
		{name: "edit", faults: map[string]string{"edit": "GET /task/t1 t1 .name = \"Edited\" | .tags = []\nPUT /task/* t2 .name = \"later\"\n"}, calls: []call{
			{method: "GET", path: "/task/t1", code: 200, want: `"name":"Edited"`},
		}, check: func(t *testing.T, dir string) {
			if got, want := readFile(dir, "edit"), "PUT /task/* t2 .name = \"later\"\n"; got != want {
				t.Errorf("edit file = %q, want %q", got, want)
			}
		}},
		{name: "requests log", calls: []call{
			{method: "GET", path: "/task/t1?include_markdown_description=true", code: 200},
			{method: "POST", path: "/task/t1/comment", body: "{\"comment_text\":\"a\"}\n", code: 200},
		}, check: func(t *testing.T, dir string) {
			want := "GET /task/t1 \nPOST /task/t1/comment {\"comment_text\":\"a\"}\n"
			if got := readFile(dir, "requests.log"); got != want {
				t.Errorf("requests.log = %q, want %q", got, want)
			}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := fixture(t)
			for name, content := range tc.faults {
				writeFile(t, dir, name, content)
			}
			srv := httptest.NewServer(New(dir))
			defer srv.Close()
			client := &http.Client{Timeout: tc.timeout}
			if tc.timeout == 0 {
				client.Timeout = 5 * time.Second
			}
			for _, c := range tc.calls {
				req, err := http.NewRequest(c.method, srv.URL+Prefix+c.path, strings.NewReader(c.body))
				if err != nil {
					t.Fatal(err)
				}
				req.Header.Set("Authorization", Token)
				if c.auth != nil {
					req.Header.Set("Authorization", *c.auth)
				}
				resp, err := client.Do(req)
				if c.code == 0 {
					if err == nil {
						resp.Body.Close()
						t.Fatalf("%s %s answered %d, want a transport error", c.method, c.path, resp.StatusCode)
					}
					continue
				}
				if err != nil {
					t.Fatalf("%s %s: %v", c.method, c.path, err)
				}
				body, _ := io.ReadAll(resp.Body)
				resp.Body.Close()
				if resp.StatusCode != c.code || !strings.Contains(string(body), c.want) {
					t.Errorf("%s %s = %d %s, want %d containing %s", c.method, c.path, resp.StatusCode, body, c.code, c.want)
				}
				if resp.Header.Get("x-ratelimit-reset") == "" {
					t.Errorf("%s %s: no x-ratelimit-reset", c.method, c.path)
				}
			}
			for _, w := range tc.files {
				if got := jq(t, dir, w.file, w.filter); got != w.value {
					t.Errorf("jq %q %s = %s, want %s", w.filter, w.file, got, w.value)
				}
			}
			if tc.check != nil {
				tc.check(t, dir)
			}
		})
	}
}

// get is a plain authorised GET against a fresh server over dir, for checks outside the call list.
func get(t *testing.T, dir, path string) string {
	t.Helper()
	srv := httptest.NewServer(New(dir))
	defer srv.Close()
	req, _ := http.NewRequest("GET", srv.URL+Prefix+path, nil)
	req.Header.Set("Authorization", Token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b)
}
