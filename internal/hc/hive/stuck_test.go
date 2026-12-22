package hive

import (
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/jmcjm/Hivemind/internal/hc/core"
	"github.com/jmcjm/Hivemind/internal/mail"
)

// The minutes at which a drone's letters come, with the default settings and a look every minute.
// The brief is there a second before minute 0.
func TestStuck(t *testing.T) {
	const shell = "1 shell still running"
	type span struct {
		from, to   int // the looks, in minutes; none between two spans
		state, msg string
		since      int    // when the core saw the state begin
		first      string // what happens at from: a new brief, a letter, a report
	}
	for _, c := range []struct {
		name  string
		spans []span
		want  []int
	}{
		{"idle: after two minutes, and again after an hour", []span{{5, 70, "done", "", 5, ""}}, []int{7, 67}},
		{"idle for long when the brief comes", []span{{0, 5, "idle", "", -30, ""}}, []int{2}},
		{"a letter it has not read yet", []span{{1, 2, "idle", "", 1, ""}, {3, 9, "idle", "", 1, "letter"}}, []int{5}},
		{"back in the state", []span{{1, 4, "idle", "", 1, ""}, {5, 6, "working", "", 5, ""}, {7, 12, "idle", "", 7, ""}}, []int{3, 9}},
		{"back in the state between two looks", []span{{1, 4, "blocked", "", 1, ""}, {5, 12, "blocked", "", 5, ""}}, []int{3, 7}},
		{"a new brief it does not take up", []span{{1, 10, "idle", "", 1, ""}, {11, 20, "idle", "", 1, "brief"}}, []int{3, 13}},
		{"a new brief in the second of the last look", []span{{1, 11, "idle", "", 1, ""}, {11, 20, "idle", "", 1, "brief"}}, []int{3, 13}},
		{"a report", []span{{1, 90, "idle", "", 1, "report"}}, nil},
		{"one long turn", []span{{0, 130, "working", "", 0, ""}}, []int{60, 120}},
		{"a turn across a suspend, of which 15 minutes count", []span{{0, 10, "working", "", 0, ""}, {550, 590, "working", "", 0, ""}}, []int{585}},
		{"a turn begun out of a background wait", []span{{0, 20, "working", "", 0, ""}, {21, 40, "working", shell, 0, ""}, {41, 105, "working", "", 0, ""}}, []int{101}},
		{"a background wait", []span{{0, 1, "working", "", 0, ""}, {2, 130, "working", shell, 0, ""}}, []int{122}},
		{"silent since its start", []span{{0, 70, "", "", 0, ""}}, []int{2, 62}},
		{"silent, then again in a new terminal", []span{{0, 5, "", "", 0, ""}, {6, 12, "", "", 6, ""}}, []int{2, 8}},
		{"silent for a moment while a core restart brings it back", []span{{10, 11, "", "", 0, ""}, {12, 13, "working", "", 12, ""}}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			e, err := Load(func(k string) string { return map[string]string{"HOME": home}[k] }, io.Discard, io.Discard)
			if err != nil {
				t.Fatal(err)
			}
			start := time.Now().Truncate(time.Second)
			minute := func(n int) time.Time { return start.Add(time.Duration(n) * time.Minute) }
			at := 0
			e.Now = func() time.Time { return minute(at) }
			dir, coord := e.Front.DroneDir("d"), e.Front.Mailbox("coord")
			put := func(path string) {
				os.MkdirAll(filepath.Dir(path), 0o777)
				if err := os.WriteFile(path, []byte("{}"), 0o666); err != nil {
					t.Fatal(err)
				}
				os.Chtimes(path, minute(at), minute(at))
			}
			put(filepath.Join(dir, "brief.md"))
			os.Chtimes(filepath.Join(dir, "brief.md"), start.Add(-time.Second), start.Add(-time.Second))
			var got []int
			for _, s := range c.spans {
				at = s.from
				switch s.first {
				case "brief", "report":
					put(filepath.Join(dir, s.first+".md"))
				case "letter":
					put(filepath.Join(e.Front.Mailbox("d"), "1-coord.json"))
				}
				since := uint64(minute(s.since).UnixMilli())
				term := core.Terminal{Address: "t2", State: "live", CreatedMS: &since}
				if s.state != "" {
					term.StatusMS, term.Status = &since, &core.AgentStatus{App: "claude-code", State: s.state, Msg: s.msg}
				}
				for ; at <= s.to; at++ {
					before := len(mail.List(coord))
					e.stuck("d", term)
					if len(mail.List(coord)) > before {
						got = append(got, at)
					}
				}
			}
			if !slices.Equal(got, c.want) {
				t.Errorf("letters at minutes %v, want %v", got, c.want)
			}
		})
	}
}
