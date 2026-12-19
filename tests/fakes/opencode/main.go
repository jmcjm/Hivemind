// Command opencode is the stand-in for opencode in hive's tests, built by the test that needs it.
//
//	opencode --version     prints "opencode v<FAKE_OPENCODE_VERSION>" (default 2.5.1); exits with
//	                       FAKE_OPENCODE_VERSION_RC when set
//	opencode session export <id> …
//	                       prints the file $FAKE_OPENCODE_EXPORT; fails when it is unset
//	opencode <args>        appends one JSON line {"argv":[…],"env":{…}} to $FAKE_OPENCODE_LOG (the
//	                       OPENCODE_*, HIVE_* and TMPDIR variables) and refuses a --session that does
//	                       not start with "ses", the way opencode 2.5.1 does
package main

import (
	"encoding/json/v2"
	"fmt"
	"os"
	"strconv"
	"strings"
)

func main() {
	args := os.Args[1:]
	if len(args) == 1 && (args[0] == "--version" || args[0] == "-v") {
		v := os.Getenv("FAKE_OPENCODE_VERSION")
		if v == "" {
			v = "2.5.1"
		}
		fmt.Printf("opencode v%s\n", v)
		if rc, err := strconv.Atoi(os.Getenv("FAKE_OPENCODE_VERSION_RC")); err == nil {
			os.Exit(rc)
		}
		return
	}
	if len(args) >= 3 && args[0] == "session" && args[1] == "export" {
		b, err := os.ReadFile(os.Getenv("FAKE_OPENCODE_EXPORT"))
		if err != nil {
			fmt.Fprintf(os.Stderr, "Session not found: %s\n", args[2])
			os.Exit(1)
		}
		os.Stdout.Write(b)
		return
	}
	if log := os.Getenv("FAKE_OPENCODE_LOG"); log != "" {
		env := map[string]string{}
		for _, kv := range os.Environ() {
			k, v, _ := strings.Cut(kv, "=")
			if strings.HasPrefix(k, "OPENCODE_") || strings.HasPrefix(k, "HIVE_") || k == "TMPDIR" {
				env[k] = v
			}
		}
		line, _ := json.Marshal(map[string]any{"argv": args, "env": env}, json.Deterministic(true))
		if f, err := os.OpenFile(log, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644); err == nil {
			f.Write(append(line, '\n'))
			f.Close()
		}
	}
	for i, a := range args {
		if (a == "--session" || a == "-s") && i+1 < len(args) && !strings.HasPrefix(args[i+1], "ses") {
			fmt.Fprintln(os.Stderr, `Expected a string starting with "ses"`)
			os.Exit(1)
		}
	}
}
