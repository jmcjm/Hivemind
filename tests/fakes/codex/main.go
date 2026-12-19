// Command codex is the stand-in for codex in hive's tests, built by the test that needs it.
//
//	codex --version        prints "codex-cli <FAKE_CODEX_VERSION>" (default 0.179.0)
//	codex --help           a help text that lists --dangerously-bypass-hook-trust, unless
//	                       FAKE_CODEX_NO_HOOK_TRUST=1
//	codex login status     "Logged in using ChatGPT" (exit 0) when $CODEX_HOME/auth.json exists
//	                       (CODEX_HOME unset: ~/.codex), else "Not logged in" (exit 1), as codex does
//	codex <args>           appends one JSON line {"argv":[…],"env":{…}} to $FAKE_CODEX_LOG (the
//	                       CODEX_HOME, HIVE_* and TMPDIR variables)
package main

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"strings"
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
	case "login status":
		home := os.Getenv("CODEX_HOME")
		if home == "" {
			h, _ := os.UserHomeDir()
			home = filepath.Join(h, ".codex")
		}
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
