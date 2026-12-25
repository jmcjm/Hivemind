// Command codex is the stand-in for codex in hc-hive's tests, built by the test that needs it.
//
//	codex --version        prints "codex-cli <FAKE_CODEX_VERSION>" (default 0.179.0)
//	codex --help           a help text that lists --dangerously-bypass-hook-trust, unless
//	                       FAKE_CODEX_NO_HOOK_TRUST=1
//	codex login status     "Logged in using ChatGPT" (exit 0) when $CODEX_HOME/auth.json exists
//	                       (CODEX_HOME unset: ~/.codex), else "Not logged in" (exit 1), as codex does
//	codex app-server       a JSON-RPC responder on stdio for initialize, account/read and
//	                       account/rateLimits/read, in the account's CODEX_HOME: logged out
//	                       (account null, rate limits refused) without auth.json; the rate-limit
//	                       result is $CODEX_HOME/rate-limits.json. $CODEX_HOME/app-server.mode:
//	                       "hang" answers nothing, "error" refuses the rate limits, "exit" exits
//	                       at once with a line on stderr. A notification precedes every reply.
//	codex <args>           appends one JSON line {"argv":[…],"env":{…}} to $FAKE_CODEX_LOG (the
//	                       CODEX_HOME, HIVE_* and TMPDIR variables)
package main

import (
	"bufio"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func main() {
	args := os.Args[1:]
	logCall(args)
	switch strings.Join(args, " ") {
	case "--version":
		v := os.Getenv("FAKE_CODEX_VERSION")
		if v == "" {
			v = "0.179.0"
		}
		fmt.Printf("codex-cli %s\n", v)
	case "--help":
		fmt.Println("Codex CLI\n\nOptions:\n      --dangerously-bypass-approvals-and-sandbox")
		if os.Getenv("FAKE_CODEX_NO_HOOK_TRUST") != "1" {
			fmt.Println("      --dangerously-bypass-hook-trust\n          Run enabled hooks without requiring persisted hook trust for this invocation. DANGEROUS.")
		}
	case "app-server":
		appServer()
	case "login status":
		home := codexHome()
		if _, err := os.Stat(filepath.Join(home, "auth.json")); err != nil {
			fmt.Fprintln(os.Stderr, "Not logged in")
			os.Exit(1)
		}
		fmt.Fprintln(os.Stderr, "Logged in using ChatGPT")
	}
}

func logCall(args []string) {
	log := os.Getenv("FAKE_CODEX_LOG")
	if log == "" {
		return
	}
	env := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, _ := strings.Cut(kv, "=")
		if k == "CODEX_HOME" || strings.HasPrefix(k, "HIVE_") || k == "TMPDIR" {
			env[k] = v
		}
	}
	line, _ := json.Marshal(map[string]any{"argv": args, "env": env}, json.Deterministic(true))
	if f, err := os.OpenFile(log, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644); err == nil {
		f.Write(append(line, '\n'))
		f.Close()
	}
}

func codexHome() string {
	home := os.Getenv("CODEX_HOME")
	if home == "" {
		h, _ := os.UserHomeDir()
		home = filepath.Join(h, ".codex")
	}
	return home
}

func appServer() {
	home := codexHome()
	mode, _ := os.ReadFile(filepath.Join(home, "app-server.mode"))
	switch strings.TrimSpace(string(mode)) {
	case "exit":
		// As a terminal would show it: colour escapes and a line far too long for a table.
		fmt.Fprintln(os.Stderr, "\x1b[31mfake app-server: cannot start\x1b[0m"+strings.Repeat(" detail", 100))
		os.Exit(1)
	case "hang":
		time.Sleep(time.Hour)
	}
	_, authErr := os.Stat(filepath.Join(home, "auth.json"))
	sc := bufio.NewScanner(os.Stdin)
	for sc.Scan() {
		var req struct {
			ID     *int64 `json:"id"`
			Method string `json:"method"`
		}
		if json.Unmarshal(sc.Bytes(), &req) != nil || req.ID == nil {
			continue
		}
		fmt.Println(`{"method":"skills/changed","params":{}}`)
		reply := func(result string) { fmt.Printf("{\"id\":%d,\"result\":%s}\n", *req.ID, result) }
		fail := func(msg string) {
			m, _ := json.Marshal(msg)
			fmt.Printf("{\"error\":{\"code\":-32600,\"message\":%s},\"id\":%d}\n", m, *req.ID)
		}
		switch req.Method {
		case "initialize":
			reply(`{"userAgent":"fake","codexHome":` + string(must(json.Marshal(home))) + `}`)
		case "account/read":
			if authErr != nil {
				reply(`{"account":null,"requiresOpenaiAuth":true}`)
			} else {
				reply(`{"account":{"type":"chatgpt","email":"fake@example.com","planType":"plus"},"requiresOpenaiAuth":true}`)
			}
		case "account/rateLimits/read":
			switch {
			case authErr != nil:
				fail("codex account authentication required to read rate limits")
			case strings.TrimSpace(string(mode)) == "error":
				fail("rate limits are not available")
			default:
				data, err := os.ReadFile(filepath.Join(home, "rate-limits.json"))
				if err != nil || !jsontext.Value(data).IsValid() {
					fail("fake: no valid rate-limits.json")
				} else {
					reply(strings.TrimSpace(string(data)))
				}
			}
		default:
			fail("Invalid request: unknown variant `" + req.Method + "`")
		}
	}
}

func must(b []byte, _ error) []byte { return b }
