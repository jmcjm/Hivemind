package peers

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// The test binary doubles as a fake gh: run as "gh" (a link to it) with FAKE_GH_STATE set, it
// serves the few `gh api` calls the GitHub transport makes from a JSON file that stands for one
// repository. Nothing ever reaches GitHub.

func TestMain(m *testing.M) {
	if os.Getenv("FAKE_GH_STATE") != "" {
		os.Exit(fakeGH(os.Args[1:]))
	}
	os.Exit(m.Run())
}

type fakeRepo struct {
	Next     int64        `json:"next"`
	Clock    int64        `json:"clock"` // seconds since 2026-12-01T00:00:00Z of the next post
	Issues   []fakeIssue  `json:"issues"`
	Comments []fakeCommnt `json:"comments"`
	Reacts   []string     `json:"reacts"`
}

type fakeIssue struct {
	ID        int64    `json:"id"`
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	Body      string   `json:"body"`
	Labels    []string `json:"labels"`
	CreatedAt string   `json:"created_at"`
}

type fakeCommnt struct {
	ID        int64  `json:"id"`
	Issue     int    `json:"issue"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
}

func stamp(sec int64) string {
	return fmt.Sprintf("2026-12-01T%02d:%02d:%02dZ", sec/3600, sec/60%60, sec%60)
}

func loadRepo(p string) fakeRepo {
	var r fakeRepo
	if b, err := os.ReadFile(p); err == nil {
		json.Unmarshal(b, &r)
	}
	if r.Next == 0 {
		r.Next = 1000
	}
	return r
}

func saveRepo(p string, r fakeRepo) {
	b, _ := json.Marshal(r, jsontext.Multiline(true))
	os.WriteFile(p, b, 0o644)
}

// addIssue and addComment plant posts as the other side (or a person) would make them.
func (r *fakeRepo) addIssue(title, body string) int {
	r.Next++
	n := len(r.Issues) + 1
	r.Issues = append(r.Issues, fakeIssue{ID: r.Next, Number: n, Title: title, Body: body, CreatedAt: stamp(r.Clock)})
	r.Clock++
	return n
}

func (r *fakeRepo) addComment(issue int, body string) int64 {
	r.Next++
	r.Comments = append(r.Comments, fakeCommnt{ID: r.Next, Issue: issue, Body: body, CreatedAt: stamp(r.Clock)})
	r.Clock++
	return r.Next
}

var issueComments = regexp.MustCompile(`^repos/([^/]+/[^/]+)/issues/(\d+)/comments$`)

func fakeGH(args []string) int {
	state := os.Getenv("FAKE_GH_STATE")
	if f, err := os.OpenFile(state+".log", os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644); err == nil {
		fmt.Fprintln(f, strings.Join(args, " "))
		f.Close()
	}
	if os.Getenv("FAKE_GH_FAIL") != "" {
		fmt.Fprintln(os.Stderr, "gh: HTTP 502: Bad Gateway")
		return 1
	}
	if len(args) == 0 || args[0] != "api" {
		fmt.Fprintln(os.Stderr, "fake gh: only api")
		return 2
	}
	args = args[1:]
	method, path, input := "GET", "", false
	for i := 0; i < len(args); i++ {
		switch args[i] {
		case "-X":
			method = args[i+1]
			i++
		case "--input":
			input = true
			i++
		case "--jq":
			i++
		case "--paginate":
		default:
			path = args[i]
		}
	}
	r := loadRepo(state)
	defer func() { saveRepo(state, r) }()
	var in map[string]any
	if input {
		b, _ := io.ReadAll(os.Stdin)
		json.Unmarshal(b, &in)
	}
	route, query, _ := strings.Cut(path, "?")
	since := ""
	for _, kv := range strings.Split(query, "&") {
		if v, ok := strings.CutPrefix(kv, "since="); ok {
			since = v
		}
	}
	out := func(v any) {
		b, _ := json.Marshal(v)
		fmt.Printf("%s\n", b)
	}
	switch {
	case method == "GET" && strings.HasSuffix(route, "/issues/comments"):
		repo := strings.TrimSuffix(strings.TrimPrefix(route, "repos/"), "/issues/comments")
		for _, c := range r.Comments {
			if c.CreatedAt >= since {
				out(map[string]any{"id": c.ID, "body": c.Body, "created_at": c.CreatedAt,
					"issue_url": "https://api.github.com/repos/" + repo + "/issues/" + strconv.Itoa(c.Issue)})
			}
		}
	case method == "GET" && strings.HasSuffix(route, "/issues"):
		for _, is := range r.Issues {
			if is.CreatedAt >= since {
				out(map[string]any{"id": is.ID, "number": is.Number, "title": is.Title, "body": is.Body, "created_at": is.CreatedAt})
			}
		}
	case method == "POST" && strings.HasSuffix(route, "/reactions"):
		c, _ := in["content"].(string)
		r.Reacts = append(r.Reacts, route+" "+c)
		out(map[string]any{"content": c})
	case method == "POST" && issueComments.MatchString(route):
		n, _ := strconv.Atoi(issueComments.FindStringSubmatch(route)[2])
		body, _ := in["body"].(string)
		id := r.addComment(n, body)
		out(map[string]any{"id": id})
	case method == "POST" && strings.HasSuffix(route, "/issues"):
		title, _ := in["title"].(string)
		body, _ := in["body"].(string)
		n := r.addIssue(title, body)
		if ls, ok := in["labels"].([]any); ok {
			for _, l := range ls {
				s, _ := l.(string)
				r.Issues[n-1].Labels = append(r.Issues[n-1].Labels, s)
			}
		}
		out(map[string]any{"number": n, "id": r.Issues[n-1].ID})
	default:
		fmt.Fprintf(os.Stderr, "fake gh: %s %s not served\n", method, path)
		return 2
	}
	return 0
}
