package peers

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jmcjm/Hivemind/internal/paths"
	"github.com/jmcjm/Hivemind/internal/plugin"
)

// The GitHub transport (the schiza channel): a thread is an issue. A new thread opens an issue,
// a reply comments on it. Every post starts with a header comment that carries the envelope
// without its text, and goes on as text a human reads on GitHub:
//
//	<!-- coord-fkwt -->                         only on the side whose posts carry the legacy marker
//	<!-- hive-peer v1 {"id":…,"from":…,…} -->
//	**<subject>**                               comments only; an issue has it as its title
//
//	<body>
//
//	<signature>
//
// Both sides post as the same GitHub account, so the author says nothing: a post is this
// machine's own when its header's from.machine is this machine. A post without a header (the
// old protocol) belongs to the side named by legacy_marker and legacy_from: with legacy_from
// unmarked (the default) posts carrying the marker on their first line are this machine's own
// and the others the peer's; with marked it is the other way round.

const headerPrefix = "<!-- hive-peer v1 "

var headerRe = regexp.MustCompile(`(?m)^<!-- hive-peer v1 (\{.*\}) -->[ \t]*$`)

// header is the envelope as the post header carries it: everything but body and attachments.
type header struct {
	ID        string `json:"id"`
	Thread    string `json:"thread"`
	InReplyTo string `json:"in_reply_to,omitempty"`
	From      Party  `json:"from"`
	To        Party  `json:"to"`
	Kind      string `json:"kind"`
	Subject   string `json:"subject"`
	SentAt    string `json:"sent_at,omitempty"`
	Receipt   string `json:"receipt,omitempty"`
}

// markerIsMine: the legacy marker is on this machine's old posts.
func markerIsMine(t Transport) bool { return t.Param("legacy_from", "unmarked") == "unmarked" }

// postText is the text of the post that carries e.
func postText(t Transport, e Envelope, comment bool) string {
	h := header{ID: e.ID, Thread: e.Thread, InReplyTo: e.InReplyTo, From: e.From, To: e.To, Kind: e.Kind,
		Subject: e.Subject, SentAt: e.SentAt, Receipt: e.Receipt}
	hb, _ := json.Marshal(h, jsontext.EscapeForHTML(true)) // "-->" cannot close the comment
	var b strings.Builder
	if m := t.Params["legacy_marker"]; m != "" && markerIsMine(t) {
		b.WriteString(m + "\n") // the old poller on the other side still knows whose post it is
	}
	b.WriteString(headerPrefix + string(hb) + " -->\n")
	if comment {
		b.WriteString("**" + e.Subject + "**\n")
	}
	b.WriteString("\n" + strings.TrimRight(e.Text(), "\n") + "\n")
	if s := t.Params["signature"]; s != "" {
		b.WriteString("\n" + s + "\n")
	}
	return b.String()
}

// gh runs gh api with args, input as the request body when not nil.
func (p *Peers) gh(ctx context.Context, input []byte, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, p.H.Setting("HIVE_PEER_GH", "gh"), append([]string{"api"}, args...)...)
	if input != nil {
		cmd.Stdin = bytes.NewReader(input)
	}
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	if err := cmd.Run(); err != nil {
		return nil, fmt.Errorf("gh api %s: %v: %s", args[len(args)-1], err, firstLineOf(errb.String()))
	}
	return out.Bytes(), nil
}

type ghPost struct {
	ID        int64  `json:"id"`
	Number    int    `json:"number"`
	Title     string `json:"title"`
	Body      string `json:"body"`
	CreatedAt string `json:"created_at"`
	IssueURL  string `json:"issue_url"`
	HTMLURL   string `json:"html_url"`
	// PullRequest is set on a pull request listed among issues; those are skipped.
	PullRequest jsontext.Value `json:"pull_request"`
}

// githubSend posts e: a comment on its thread's issue, or a new issue for a new thread.
func (p *Peers) githubSend(ctx context.Context, peer string, t Transport, e Envelope) (Reply, error) {
	repo := t.Params["repo"]
	st, _ := p.Store.Github(peer)
	if n, ok := st.Threads[e.Thread]; ok {
		body, _ := json.Marshal(map[string]string{"body": postText(t, e, true)})
		if _, err := p.gh(ctx, body, "-X", "POST", "repos/"+repo+"/issues/"+strconv.Itoa(n)+"/comments", "--input", "-"); err != nil {
			return Reply{}, err
		}
		return Reply{OK: true, ID: e.ID}, nil
	}
	req := map[string]any{"title": e.Subject, "body": postText(t, e, false)}
	if l := t.Params["label"]; l != "" {
		req["labels"] = []string{l}
	}
	body, _ := json.Marshal(req)
	out, err := p.gh(ctx, body, "-X", "POST", "repos/"+repo+"/issues", "--input", "-")
	if err != nil {
		return Reply{}, err
	}
	var post ghPost
	if json.Unmarshal(out, &post) != nil || post.Number == 0 {
		return Reply{}, fmt.Errorf("gh: the new issue's number is not in the reply")
	}
	p.Store.UpdateGithub(peer, func(st *GithubState, _ bool) error {
		st.Threads[e.Thread] = post.Number
		st.Titles[strconv.Itoa(post.Number)] = e.Subject
		return nil
	})
	return Reply{OK: true, ID: e.ID}, nil
}

// item is a post found by the poll.
type item struct {
	key     string // i<id> for an issue, c<id> for a comment
	created string
	issue   int
	title   string
	text    string
	react   string // the reactions endpoint
}

// list fetches the issues and comments created since the watermark (all of them on the first
// poll), oldest first.
func (p *Peers) list(ctx context.Context, repo, since string, titles map[string]string) ([]item, error) {
	q := ""
	if since != "" {
		q = "&since=" + since
	}
	var out []item
	for _, kind := range []string{"issues", "issues/comments"} {
		path := "repos/" + repo + "/" + kind + "?per_page=100&sort=created&direction=asc" + q
		if kind == "issues" {
			path += "&state=all"
		}
		b, err := p.gh(ctx, nil, "--paginate", "--jq", ".[]", path)
		if err != nil {
			return nil, err
		}
		sc := bufio.NewScanner(bytes.NewReader(b))
		sc.Buffer(make([]byte, 0, 64<<10), 16<<20)
		for sc.Scan() {
			line := bytes.TrimSpace(sc.Bytes())
			if len(line) == 0 {
				continue
			}
			var gp ghPost
			if err := json.Unmarshal(line, &gp); err != nil {
				return nil, fmt.Errorf("gh: unreadable %s entry: %v", kind, err)
			}
			if kind == "issues" {
				if len(gp.PullRequest) > 0 && string(gp.PullRequest) != "null" {
					continue
				}
				titles[strconv.Itoa(gp.Number)] = gp.Title
				out = append(out, item{key: "i" + strconv.FormatInt(gp.ID, 10), created: gp.CreatedAt, issue: gp.Number,
					title: gp.Title, text: gp.Body, react: "repos/" + repo + "/issues/" + strconv.Itoa(gp.Number) + "/reactions"})
				continue
			}
			n, _ := strconv.Atoi(gp.IssueURL[strings.LastIndexByte(gp.IssueURL, '/')+1:])
			out = append(out, item{key: "c" + strconv.FormatInt(gp.ID, 10), created: gp.CreatedAt, issue: n,
				text: gp.Body, react: "repos/" + repo + "/issues/comments/" + strconv.FormatInt(gp.ID, 10) + "/reactions"})
		}
	}
	for i := range out {
		if out[i].title == "" {
			out[i].title = titles[strconv.Itoa(out[i].issue)]
		}
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].created != out[b].created {
			return out[a].created < out[b].created
		}
		return out[a].key < out[b].key
	})
	return out, nil
}

// envelopeOf reads a post as an envelope from the peer; ok is false for this machine's own
// posts and for posts of a third machine.
func (p *Peers) envelopeOf(peer string, t Transport, it item, st *GithubState) (Envelope, bool) {
	text := strings.ReplaceAll(it.text, "\r\n", "\n")
	if m := headerRe.FindStringSubmatchIndex(text); m != nil {
		var h header
		if json.Unmarshal([]byte(text[m[2]:m[3]]), &h) != nil || h.From.Machine != peer {
			return Envelope{}, false
		}
		body := strings.TrimLeft(text[m[1]:], "\n")
		if strings.HasPrefix(body, "**"+h.Subject+"**\n") {
			body = strings.TrimPrefix(body, "**"+h.Subject+"**\n")
		}
		body = strings.TrimSpace(body)
		if s := t.Params["peer_signature"]; s != "" {
			body = strings.TrimSpace(strings.TrimSuffix(body, s))
		}
		if h.Receipt == "" {
			h.Receipt = ReceiptNone
		}
		return Envelope{V: 1, ID: h.ID, Thread: h.Thread, InReplyTo: h.InReplyTo, From: h.From, To: h.To, Kind: h.Kind,
			Subject: h.Subject, Body: clip(body), SentAt: h.SentAt, Receipt: h.Receipt}, true
	}
	marker := t.Params["legacy_marker"]
	if marker == "" {
		return Envelope{}, false
	}
	first, _, _ := strings.Cut(strings.TrimLeft(text, " \t\n"), "\n")
	marked := strings.Contains(first, marker)
	if marked == markerIsMine(t) {
		return Envelope{}, false // this machine's own old-style post
	}
	thread := ""
	for th, n := range st.Threads {
		if n == it.issue {
			thread = th
			break
		}
	}
	if thread == "" {
		thread = "gh-issue-" + strconv.Itoa(it.issue)
		st.Threads[thread] = it.issue
	}
	subject := fmt.Sprintf("#%d %s", it.issue, it.title)
	if strings.TrimSpace(it.title) == "" {
		subject = fmt.Sprintf("#%d", it.issue)
	}
	front := t.Param("front", paths.DefaultLabel)
	return Envelope{V: 1, ID: "gh-" + it.key, Thread: thread, From: Party{Machine: peer, Front: paths.DefaultLabel, Name: "coord"},
		To: Party{Machine: p.Self, Front: front, Name: "coord"}, Kind: KindPeer, Subject: subject,
		Body: clip(strings.TrimSpace(text)), SentAt: it.created, Receipt: ReceiptNone}, true
}

// clip keeps a post within the size limit; the rest is on GitHub.
func clip(s string) string {
	if len(s) <= MaxText-200 {
		return s
	}
	cut := MaxText - 200
	for cut > 0 && (s[cut]&0xc0) == 0x80 {
		cut--
	}
	return s[:cut] + "\n\n[… cut here: the rest is on GitHub]"
}

// Poll delivers what the peer posted since the last poll. The first poll only sets the
// watermark to the newest existing post and delivers no history. A post moves the watermark
// once it is delivered, refused or recognised as not the peer's; a delivery that fails stops
// the poll there, so the next run tries it again. Each delivered post gets an eyes reaction.
func (p *Peers) Poll(ctx context.Context, peer string, t Transport) (delivered int, err error) {
	repo := t.Params["repo"]
	st, ok := p.Store.Github(peer)
	items, err := p.list(ctx, repo, st.Watermark, st.Titles)
	if err != nil {
		return 0, err
	}
	if !ok {
		for _, it := range items {
			advance(&st, it)
		}
		if st.Watermark == "" {
			st.Watermark = p.Now().UTC().Format(time.RFC3339)
		}
		return 0, p.Store.UpdateGithub(peer, func(cur *GithubState, _ bool) error {
			cur.Watermark, cur.Keys = st.Watermark, st.Keys
			for k, v := range st.Titles {
				cur.Titles[k] = v
			}
			return nil
		})
	}
	var stop error
	for _, it := range items {
		if it.created < st.Watermark || (it.created == st.Watermark && contains(st.Keys, it.key)) {
			continue
		}
		e, mine := p.envelopeOf(peer, t, it, &st)
		if mine {
			st.Threads[e.Thread] = it.issue
			r, code := p.Receive(ctx, Inbound{Env: e, Peer: peer, Via: "github", Trust: "github"})
			if code == 1 {
				stop = errors.New(r.Error)
				break
			}
			if code == 0 && !r.Duplicate {
				delivered++
				p.gh(ctx, []byte(`{"content":"eyes"}`), "-X", "POST", it.react, "--input", "-")
			}
		}
		advance(&st, it)
	}
	if err := p.Store.UpdateGithub(peer, func(cur *GithubState, _ bool) error {
		cur.Watermark, cur.Keys = st.Watermark, st.Keys
		for k, v := range st.Threads {
			cur.Threads[k] = v
		}
		for k, v := range st.Titles {
			cur.Titles[k] = v
		}
		return nil
	}); err != nil {
		return delivered, err
	}
	return delivered, stop
}

func advance(st *GithubState, it item) {
	switch {
	case it.created > st.Watermark:
		st.Watermark, st.Keys = it.created, []string{it.key}
	case it.created == st.Watermark && !contains(st.Keys, it.key):
		st.Keys = append(st.Keys, it.key)
	}
}

func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// pollAll polls every peer with a github transport. A peer whose poll keeps failing is reported
// to the default front's coordinator once an hour, and once more when it works again.
func (p *Peers) pollAll(ctx context.Context) error {
	var errs []string
	for _, name := range p.Conf.Order {
		t, ok := p.Conf.Peers[name].Github()
		if !ok {
			continue
		}
		_, err := p.Poll(ctx, name, t)
		now := p.Now().Unix()
		p.Store.UpdateGithub(name, func(st *GithubState, _ bool) error {
			switch {
			case err != nil && st.FailingSince == 0:
				st.FailingSince = now
				fallthrough
			case err != nil && now-st.FailNotice >= 3600:
				st.FailNotice = now
				p.H.Send(ctx, plugin.Mail{From: "peers", To: "coord", Kind: "msg",
					Subject: "PEERS: the GitHub poll of " + name + " fails", Body: err.Error() + "\n\nNo new letter about it for an hour unless it recovers."})
			case err == nil && st.FailingSince != 0:
				st.FailingSince, st.FailNotice = 0, 0
				p.H.Send(ctx, plugin.Mail{From: "peers", To: "coord", Kind: "msg",
					Subject: "PEERS: the GitHub poll of " + name + " works again"})
			}
			return nil
		})
		if err != nil {
			errs = append(errs, name+": "+err.Error())
		}
	}
	if len(errs) > 0 {
		return errors.New(strings.Join(errs, "; "))
	}
	return nil
}
