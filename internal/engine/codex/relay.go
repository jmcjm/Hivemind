package codex

import (
	"bufio"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"io"
	"net"
	"net/http"
	"sync"

	"github.com/jmcjm/Hivemind/internal/engine"
)

// ThreadSettings are the agent's settings that go with each thread its clients open, over the
// socket: the instructions hold the owner's rules, and a command line is readable by every user of
// the machine. A resumed thread also takes the effort only from here, not from the server's config.
type ThreadSettings struct {
	Instructions, Effort string
	// CompactPrompt replaces codex's request for a summary when it compacts a thread; "" keeps it.
	CompactPrompt string
	// Opened, when set, is told of each thread a client of Relay has opened, but for subagents' and
	// ephemeral ones: the conversation the TUI shows, before its first prompt too.
	Opened func(thread string)
	// Notified, when set beside Opened, gets every notification the server sends such a client.
	Notified func(method string, params []byte)
}

// ThreadSettingsOf are the thread settings of an agent.
func ThreadSettingsOf(s engine.LaunchSpec) ThreadSettings {
	effort, _ := s.Setting("HIVE_CODEX_EFFORT")
	return ThreadSettings{Instructions: Instructions(s), Effort: effort}
}

// Add puts the settings into the params of thread/start, thread/resume or thread/fork.
func (t ThreadSettings) Add(params map[string]any) {
	params["developerInstructions"] = t.Instructions
	for k, v := range map[string]string{"model_reasoning_effort": t.Effort, "compact_prompt": t.CompactPrompt} {
		if v == "" {
			continue
		}
		conf, _ := params["config"].(map[string]any)
		if conf == nil {
			conf = map[string]any{}
		}
		conf[k] = v
		params["config"] = conf
	}
}

// Relay hands the clients of ln, the agent's TUI, on to the app-server on the socket at server, and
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
	var asked openings
	go func() {
		if t.Opened == nil {
			io.Copy(client, conn)
		} else {
			t.watch(io.TeeReader(conn, client), &asked)
		}
		client.Close()
	}()
	out := &AppServer{conn: conn}
	readMessages(r, func(op byte, b []byte) error {
		if op == opText {
			if t.Opened != nil {
				asked.note(b)
			}
			b = t.edit(b)
		}
		return out.frame(op, b)
	})
}

// openings are the ids of a client's requests to open a thread that the server has not answered.
type openings struct {
	mu  sync.Mutex
	ids map[string]bool
}

func (o *openings) note(request []byte) {
	var m struct {
		ID     jsontext.Value `json:"id"`
		Method string         `json:"method"`
	}
	if json.Unmarshal(request, &m) != nil || !opensThread(m.Method) {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.ids == nil {
		o.ids = map[string]bool{}
	}
	o.ids[string(m.ID)] = true
}

func (o *openings) answered(id jsontext.Value) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	was := o.ids[string(id)]
	delete(o.ids, string(id))
	return was
}

// watch reads what the server sends a client and tells Opened of the threads the client asked for.
func (t ThreadSettings) watch(server io.Reader, asked *openings) {
	defer io.Copy(io.Discard, server) // reading is what hands the bytes on to the client
	r := bufio.NewReader(server)
	if _, err := http.ReadResponse(r, nil); err != nil {
		return
	}
	readMessages(r, func(op byte, b []byte) error {
		var head struct {
			ID     jsontext.Value `json:"id"`
			Method string         `json:"method"`
			Params jsontext.Value `json:"params"`
		}
		if op != opText || json.Unmarshal(b, &head) != nil {
			return nil
		}
		if head.ID == nil && t.Notified != nil {
			t.Notified(head.Method, head.Params)
		}
		if head.ID == nil || head.Method != "" || !asked.answered(head.ID) {
			return nil
		}
		var m struct {
			Result struct {
				Thread struct {
					ID        string  `json:"id"`
					Parent    *string `json:"parentThreadId"`
					Ephemeral bool    `json:"ephemeral"`
				} `json:"thread"`
			} `json:"result"`
		}
		if json.Unmarshal(b, &m) != nil {
			return nil
		}
		if th := m.Result.Thread; th.ID != "" && th.Parent == nil && !th.Ephemeral {
			t.Opened(th.ID)
		}
		return nil
	})
}

func opensThread(method string) bool {
	return method == "thread/start" || method == "thread/resume" || method == "thread/fork"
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
	if !opensThread(method.Method) {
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
