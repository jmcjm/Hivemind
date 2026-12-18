package sweep

import (
	"bytes"
	"os"
	"path/filepath"
	"strconv"
)

// Unknown is what BackgroundShells returns when the /proc scan itself failed. The caller must not
// read it as 0: one crash would turn a drone waiting on its tests into a false stall and restart
// its bgwait clock.
const Unknown = -1

// BackgroundShells counts the background shells the drone's Claude Code still runs: its Bash tool
// shells (their command line names Claude Code's shell snapshot) that are its direct children. Once
// the turn has ended these can only be run_in_background commands or monitors: the drone waits on
// its own tests, mutants or CI and will be woken when they finish.
//
// The drone's process is the claude (argv[0] basename) whose command line holds the session id;
// for an adopted drone, one whose environment holds HIVE_DRONE=<name>. It returns 0 when that
// process cannot be found (no /proc, a drone on another machine) and Unknown when the process
// table cannot be listed. proc is the process table's root (HIVE_PROC_ROOT, default /proc).
//
// /proc changes under the scan: a process that exits between the listing and the read of its
// cmdline leaves an empty argv. That is the norm while drones build and test, not an error.
func BackgroundShells(proc, sid, name string) int {
	if fi, err := os.Stat(filepath.Join(proc, "self")); err != nil || !fi.IsDir() {
		return 0
	}
	entries, err := os.ReadDir(proc)
	if err != nil {
		return Unknown
	}
	var pids []string
	for _, e := range entries {
		if isDigits(e.Name()) {
			pids = append(pids, e.Name())
		}
	}
	argv := func(p string) [][]byte {
		b, err := os.ReadFile(filepath.Join(proc, p, "cmdline"))
		if err != nil {
			return nil
		}
		return bytes.Split(b, []byte{0})
	}
	var claudes []string
	for _, p := range pids {
		a := argv(p)
		first := []byte{}
		if len(a) > 0 {
			first = a[0]
		}
		if filepath.Base(string(first)) == "claude" && len(first) > 0 && !bytes.HasSuffix(first, []byte("/")) {
			claudes = append(claudes, p)
		}
	}
	owner := ""
	if sid != "" { // spawn and revive pass the session id on the command line
		for _, p := range claudes {
			if containsArg(argv(p), []byte(sid)) {
				owner = p
				break
			}
		}
	}
	if owner == "" { // an adopted drone: revive gave it the swarm env
		want := []byte("HIVE_DRONE=" + name)
		for _, p := range claudes {
			b, err := os.ReadFile(filepath.Join(proc, p, "environ"))
			if err != nil {
				continue
			}
			if containsArg(bytes.Split(b, []byte{0}), want) {
				owner = p
				break
			}
		}
	}
	if owner == "" {
		return 0
	}
	n := 0
	for _, p := range pids {
		b, err := os.ReadFile(filepath.Join(proc, p, "stat"))
		if err != nil {
			continue
		}
		i := bytes.LastIndexByte(b, ')')
		if i < 0 {
			continue
		}
		f := bytes.Fields(b[i+1:])
		if len(f) < 2 || string(f[1]) != owner {
			continue
		}
		if bytes.Contains(bytes.Join(argv(p), []byte(" ")), []byte("/shell-snapshots/snapshot-")) {
			n++
		}
	}
	return n
}

// containsArg is Python's `x in list`: one element equal to x.
func containsArg(list [][]byte, x []byte) bool {
	for _, a := range list {
		if bytes.Equal(a, x) {
			return true
		}
	}
	return false
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	_, err := strconv.ParseUint(s, 10, 64)
	return err == nil
}
