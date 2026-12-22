package codex

import (
	"bufio"
	"encoding/binary"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// AppServer is a client of a codex app-server that listens on a Unix socket: JSON-RPC, one
// message per WebSocket text frame. A TUI started with --remote on the same socket is another
// client, and sees what this one does to its thread.
type AppServer struct {
	conn net.Conn
	r    *bufio.Reader
	on   func(method string, params []byte)

	write   sync.Mutex
	mu      sync.Mutex
	next    int64
	waiting map[int64]chan rpcReply
	err     error
}

// callTimeout bounds one call: the server answers at once, a turn is not waited for.
const callTimeout = 20 * time.Second

// DialAppServer connects to the server on the socket at path. on gets every notification, one at
// a time; it must not call the server itself. Without a server there the error comes at once.
func DialAppServer(path string, on func(method string, params []byte)) (*AppServer, error) {
	conn, err := net.DialTimeout("unix", path, callTimeout)
	if err != nil {
		return nil, err
	}
	c := &AppServer{conn: conn, r: bufio.NewReader(conn), on: on, waiting: map[int64]chan rpcReply{}}
	if err := c.upgrade(); err != nil {
		conn.Close()
		return nil, err
	}
	go c.read()
	err = c.Call("initialize", map[string]any{
		"clientInfo":   map[string]string{"name": "hc-hive", "version": "1"},
		"capabilities": map[string]bool{"experimentalApi": true},
	}, nil)
	if err == nil {
		err = c.send(map[string]any{"method": "initialized"})
	}
	if err != nil {
		conn.Close()
		return nil, err
	}
	return c, nil
}

func (c *AppServer) Close() { c.conn.Close() }

// Err is why the connection ended, nil while it stands.
func (c *AppServer) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.err
}

// Call runs method and reads its result into out (nil: not wanted).
func (c *AppServer) Call(method string, params, out any) error {
	ch := make(chan rpcReply, 1)
	c.mu.Lock()
	if c.err != nil {
		defer c.mu.Unlock()
		return c.err
	}
	c.next++
	id := c.next
	c.waiting[id] = ch
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		delete(c.waiting, id)
		c.mu.Unlock()
	}()
	if err := c.send(map[string]any{"id": id, "method": method, "params": params}); err != nil {
		return err
	}
	select {
	case r, ok := <-ch:
		switch {
		case !ok:
			return c.Err()
		case r.Error != nil:
			return fmt.Errorf("codex app-server: %s: %s", method, r.Error.Message)
		case out != nil:
			return json.Unmarshal(r.Result, out)
		}
		return nil
	case <-time.After(callTimeout):
		return fmt.Errorf("codex app-server: %s: no answer", method)
	}
}

// HookTrust is the -c word that makes a server take the hooks it lists for cwd as trusted, "" when
// it has none. It stands for --dangerously-bypass-hook-trust, which a TUI on a server honours for a
// new thread only: on a resume it stops at a "Hooks need review" dialog.
func (c *AppServer) HookTrust(cwd string) (string, error) {
	var r struct {
		Data []struct {
			Hooks []struct {
				Key         string `json:"key"`
				CurrentHash string `json:"currentHash"`
			} `json:"hooks"`
		} `json:"data"`
	}
	if err := c.Call("hooks/list", map[string]any{"cwds": []string{cwd}}, &r); err != nil {
		return "", err
	}
	var words []string
	for _, d := range r.Data {
		for _, h := range d.Hooks {
			words = append(words, tomlString(h.Key)+"={trusted_hash="+tomlString(h.CurrentHash)+"}")
		}
	}
	if len(words) == 0 {
		return "", nil
	}
	return "hooks.state={" + strings.Join(words, ",") + "}", nil
}

func (c *AppServer) upgrade() error {
	c.conn.SetDeadline(time.Now().Add(callTimeout))
	defer c.conn.SetDeadline(time.Time{})
	// The key only has to be 16 bytes; the server's proof of it guards against HTTP caches, of
	// which a Unix socket has none.
	if _, err := io.WriteString(c.conn, "GET / HTTP/1.1\r\nHost: localhost\r\nUpgrade: websocket\r\nConnection: Upgrade\r\n"+
		"Sec-WebSocket-Key: aGMtaGl2ZS1jbGllbnQhIQ==\r\nSec-WebSocket-Version: 13\r\n\r\n"); err != nil {
		return err
	}
	resp, err := http.ReadResponse(c.r, nil)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return fmt.Errorf("codex app-server: no WebSocket: %s", resp.Status)
	}
	return nil
}

// WebSocket opcodes (RFC 6455).
const (
	opContinuation = 0
	opText         = 1
	opClose        = 8
	opPing         = 9
	opPong         = 10
)

func (c *AppServer) send(msg any) error {
	b, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	return c.frame(opText, b)
}

// frame writes one unfragmented frame. A client's frames carry a mask; a key of zeros is one that
// changes nothing.
func (c *AppServer) frame(op byte, b []byte) error {
	h := []byte{0x80 | op}
	switch n := len(b); {
	case n < 126:
		h = append(h, 0x80|byte(n))
	case n < 1<<16:
		h = binary.BigEndian.AppendUint16(append(h, 0x80|126), uint16(n))
	default:
		h = binary.BigEndian.AppendUint64(append(h, 0x80|127), uint64(n))
	}
	h = append(h, 0, 0, 0, 0)
	c.write.Lock()
	defer c.write.Unlock()
	c.conn.SetWriteDeadline(time.Now().Add(callTimeout))
	_, err := c.conn.Write(append(h, b...))
	return err
}

func (c *AppServer) read() {
	err := c.readAll()
	c.conn.Close()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.err = fmt.Errorf("codex app-server: connection lost: %w", err)
	for id, ch := range c.waiting {
		delete(c.waiting, id)
		close(ch)
	}
}

func (c *AppServer) readAll() error {
	return readMessages(c.r, func(op byte, b []byte) error {
		switch op {
		case opClose:
			return io.EOF
		case opPing:
			return c.frame(opPong, b)
		case opText:
			c.handle(b)
		}
		return nil
	})
}

// readMessages reads frames from r and gives on each message, put together from its fragments, until
// on or the connection fails.
func readMessages(r io.Reader, on func(op byte, b []byte) error) error {
	var msg []byte
	var msgOp byte
	for {
		fin, op, b, err := readFrame(r)
		if err != nil {
			return err
		}
		if op < opClose { // control frames are never fragmented, and may come between fragments
			if op != opContinuation {
				msgOp = op
			}
			msg = append(msg, b...)
			if !fin {
				continue
			}
			op, b, msg = msgOp, msg, nil
		}
		if err := on(op, b); err != nil {
			return err
		}
	}
}

func readFrame(r io.Reader) (fin bool, op byte, b []byte, err error) {
	var h [2]byte
	if _, err = io.ReadFull(r, h[:]); err != nil {
		return
	}
	n := uint64(h[1] & 0x7f)
	switch n {
	case 126:
		var l [2]byte
		if _, err = io.ReadFull(r, l[:]); err != nil {
			return
		}
		n = uint64(binary.BigEndian.Uint16(l[:]))
	case 127:
		var l [8]byte
		if _, err = io.ReadFull(r, l[:]); err != nil {
			return
		}
		n = binary.BigEndian.Uint64(l[:])
	}
	if n > 1<<30 {
		return false, 0, nil, errors.New("frame too large")
	}
	var mask [4]byte
	if h[1]&0x80 != 0 {
		if _, err = io.ReadFull(r, mask[:]); err != nil {
			return
		}
	}
	b = make([]byte, n)
	if _, err = io.ReadFull(r, b); err != nil {
		return
	}
	for i := range b {
		b[i] ^= mask[i%4]
	}
	return h[0]&0x80 != 0, h[0] & 0x0f, b, nil
}

func (c *AppServer) handle(b []byte) {
	var m rpcReply
	var p struct {
		Params jsontext.Value `json:"params"`
	}
	if json.Unmarshal(b, &m) != nil || json.Unmarshal(b, &p) != nil {
		return
	}
	if m.Method != "" {
		if m.ID == nil { // a request to the client (an approval) is the TUI's to answer
			c.on(m.Method, p.Params)
		}
		return
	}
	if m.ID == nil {
		return
	}
	c.mu.Lock()
	ch := c.waiting[*m.ID]
	delete(c.waiting, *m.ID)
	c.mu.Unlock()
	if ch != nil {
		ch <- m
	}
}
