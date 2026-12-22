package hive

import (
	"bufio"
	"encoding/json/v2"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"testing"

	"github.com/jmcjm/Hivemind/internal/hc/core"
)

// A core that fails to answer for the recorded terminal is no word that the coordinator is gone:
// a second one must not be started beside it.
func TestCoordStartStopsOnAnUnclearAnswer(t *testing.T) {
	home := t.TempDir()
	t.Chdir(home) // a socket path is capped at 107 bytes
	const sock = "core.sock"
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	calls := make(chan string, 64)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			line, _ := bufio.NewReader(c).ReadBytes('\n')
			var req struct {
				Method string `json:"method"`
			}
			json.Unmarshal(line, &req)
			calls <- req.Method
			answer := `"result":{"address":"t2","terminals":[]}`
			switch req.Method {
			case "server.status":
				answer = `"result":{"core":{"id":"C"}}`
			case "terminal.get":
				answer = `"error":{"code":-32603,"message":"busy","data":{"kind":"internal"}}`
			}
			io.WriteString(c, `{"jsonrpc":"2.0","id":1,`+answer+"}\n")
			c.Close()
		}
	}()
	e, err := Load(func(k string) string { return map[string]string{"HOME": home}[k] }, io.Discard, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	e.Core = &core.Client{Socket: sock}
	if err := e.UseFront("", false, true); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(e.Front.Dir, 0o777); err != nil {
		t.Fatal(err)
	}
	if err := writeSession(e.coordPath(), &Session{Role: RoleCoord, Terminal: "t1", CoreID: "C", SessionID: "S1"}); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(e.coordPath())
	err = e.CoordStart(LaunchOptions{})
	close(calls)
	var got []string
	for m := range calls {
		got = append(got, m)
	}
	if err == nil || !strings.Contains(err.Error(), "nothing started") || slices.Contains(got, "terminal.run") {
		t.Errorf("CoordStart = %v after %v; want an error and no terminal.run", err, got)
	}
	if after, _ := os.ReadFile(e.coordPath()); string(after) != string(before) {
		t.Errorf("the record changed: %s", after)
	}
}
