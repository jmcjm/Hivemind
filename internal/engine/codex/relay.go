package codex

import (
	"bufio"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"net"
	"net/http"

	"github.com/jmcjm/Hivemind/internal/engine"
)

// ThreadSettings are the drone's settings that go with each thread its clients open, over the
// socket: the instructions hold the owner's rules, and a command line is readable by every user of
// the machine. A resumed thread also takes the effort only from here, not from the server's config.
type ThreadSettings struct{ Instructions, Effort string }

// ThreadSettingsOf are the thread settings of a drone.
func ThreadSettingsOf(s engine.LaunchSpec) ThreadSettings {
	effort, _ := s.Setting("HIVE_CODEX_EFFORT")
	return ThreadSettings{Instructions: Instructions(s), Effort: effort}
}

// Add puts the settings into the params of thread/start, thread/resume or thread/fork.
func (t ThreadSettings) Add(params map[string]any) {
	params["developerInstructions"] = t.Instructions
	if t.Effort == "" {
		return
	}
	conf, _ := params["config"].(map[string]any)
	if conf == nil {
		conf = map[string]any{}
	}
	conf["model_reasoning_effort"] = t.Effort
	params["config"] = conf
}

// Relay hands the clients of ln, the drone's TUI, on to the app-server on the socket at server, and
// adds the settings to each thread they open. It returns when ln is closed.
func (t ThreadSettings) Relay(ln net.Listener, server string) {
	for {
		client, err := ln.Accept()
		if err != nil {
			return
		}
		go t.relay(client, server)
	}
}

func (t ThreadSettings) relay(client net.Conn, server string) {
	defer client.Close()
	conn, err := net.DialTimeout("unix", server, callTimeout)
	if err != nil {
		return
	}
	defer conn.Close()
	r := bufio.NewReader(client)
	req, err := http.ReadRequest(r)
	if err != nil {
		return
	}
	req.Header.Del("Sec-WebSocket-Extensions") // no compressed frames: they are read here
	if req.Write(conn) != nil {
		return
	}
	go func() {
		io.Copy(client, conn)
		client.Close()
	}()
	out := &AppServer{conn: conn}
	readMessages(r, func(op byte, b []byte) error {
		if op == opText {
			b = t.edit(b)
		}
		return out.frame(op, b)
	})
}

// edit adds the settings to a request that opens a thread; any other message stays as it is.
func (t ThreadSettings) edit(b []byte) []byte {
	var m struct {
		Method string         `json:"method"`
		Params map[string]any `json:"params"`
		Rest   jsontext.Value `json:",embed"`
	}
	var method struct {
		Method string `json:"method"`
	}
	if json.Unmarshal(b, &method) != nil {
		return b
	}
	switch method.Method {
	case "thread/start", "thread/resume", "thread/fork":
	default:
		return b
	}
	if json.Unmarshal(b, &m) != nil {
		return b
	}
	if m.Params == nil {
		m.Params = map[string]any{}
	}
	t.Add(m.Params)
	if out, err := json.Marshal(m); err == nil {
		return out
	}
	return b
}
