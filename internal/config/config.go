// Package config reads the swarm's settings: the process environment and $HIVE_DIR/hive.conf.
//
// hive.conf holds KEY=VALUE lines. It is read, never sourced. Every HIVE_* key is accepted (the
// bash version honoured only HIVE_CLEAN_* and HIVE_DISK_*). An environment variable that is set,
// even to the empty string, wins over the file. Within the file the first line for a key wins,
// as it did in bash, where the first line exported the variable and later lines saw it set.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// FileName is the settings file inside HIVE_DIR.
const FileName = "hive.conf"

// Keys that describe the calling process rather than the machine. hive.conf cannot set them:
// HIVE_DIR is where the file itself lives, and a HIVE_FRONT or HIVE_DRONE from the file would
// pin or impersonate every process on the machine.
var processKeys = map[string]bool{"HIVE_DIR": true, "HIVE_FRONT": true, "HIVE_DRONE": true}

var lineRE = regexp.MustCompile(`^[[:space:]]*(HIVE_[A-Z0-9_]+)=(.*)$`)

// Config is the merged view of the environment and hive.conf.
type Config struct {
	// Dir is HIVE_DIR: the environment's value, or $HOME/.herdr-hive when unset or empty.
	Dir string
	// Home is $HOME.
	Home string

	lookup func(string) (string, bool)
	file   map[string]string
	// Warn receives the "not a whole number" lines. os.Stderr unless replaced.
	Warn io.Writer
	// LoadErr is why hive.conf exists but could not be read; nil when it was read or is missing.
	// Its settings are then unknown: whatever would delete on a default (the cleanup timer) must
	// not take the defaults for the owner's settings.
	LoadErr error
}

// Load reads the process environment and $HIVE_DIR/hive.conf. A missing file is not an error.
// An unreadable one is reported on Warn and treated as empty, as bash went on after its read
// error: version and completion must work regardless.
func Load() (*Config, error) {
	return LoadEnv(os.LookupEnv)
}

// LoadEnv is Load with the environment supplied by lookup.
func LoadEnv(lookup func(string) (string, bool)) (*Config, error) {
	home, _ := lookup("HOME")
	dir, _ := lookup("HIVE_DIR")
	if dir == "" {
		dir = filepath.Join(home, ".herdr-hive")
	}
	c := &Config{Dir: dir, Home: home, lookup: lookup, file: map[string]string{}, Warn: os.Stderr}
	data, err := os.ReadFile(filepath.Join(dir, FileName))
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return c, nil
	case err != nil:
		fmt.Fprintf(c.Warn, "hive: settings ignored: %v\n", err)
		c.LoadErr = err
		return c, nil
	}
	c.file = Parse(data, home)
	return c, nil
}

// Parse returns the HIVE_* keys of a hive.conf. Per line: optional leading blanks, KEY=VALUE;
// trailing whitespace is cut from the value, one level of matching "…" or '…' is stripped, and a
// leading ~/ becomes home/. Lines that do not match are ignored, and so are the process keys
// (HIVE_DIR, HIVE_FRONT, HIVE_DRONE). The first line for a key wins.
func Parse(data []byte, home string) map[string]string {
	out := map[string]string{}
	// Split by hand rather than with a bufio.Scanner: a line of any length is read, where the
	// scanner stopped at its buffer limit and silently dropped every later line.
	for _, raw := range bytes.Split(data, []byte("\n")) {
		m := lineRE.FindStringSubmatch(strings.TrimSuffix(string(raw), "\r"))
		if m == nil {
			continue
		}
		k, v := m[1], strings.TrimRight(m[2], " \t\r\n\v\f")
		if processKeys[k] {
			continue
		}
		if _, seen := out[k]; seen {
			continue
		}
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		if strings.HasPrefix(v, "~/") {
			v = home + "/" + v[2:]
		}
		out[k] = v
	}
	return out
}

// Env returns a variable of the process environment only, never of hive.conf. For the values
// that describe the calling process: HIVE_FRONT, HIVE_DRONE, HERDR_PANE_ID.
func (c *Config) Env(key string) (string, bool) {
	return c.lookup(key)
}

// File returns a setting as hive.conf has it, whatever the environment says.
func (c *Config) File(key string) (string, bool) {
	v, ok := c.file[key]
	return v, ok
}

// Inherit takes the named settings, all without names, from other's hive.conf where c's own has no line
// for them.
func (c *Config) Inherit(other *Config, keys ...string) {
	if len(keys) == 0 {
		keys = slices.Collect(maps.Keys(other.file))
	}
	for _, k := range keys {
		if _, own := c.file[k]; own {
			continue
		}
		if v, ok := other.file[k]; ok {
			c.file[k] = v
		}
	}
}

// Get returns a setting: the environment's value when the variable is set (even empty), else the
// value from hive.conf. ok is false when neither has it.
func (c *Config) Get(key string) (string, bool) {
	if v, ok := c.lookup(key); ok {
		return v, true
	}
	v, ok := c.file[key]
	return v, ok
}

// String returns a setting, or def when it is unset or empty (bash ${VAR:-def}).
func (c *Config) String(key, def string) string {
	if v, _ := c.Get(key); v != "" {
		return v
	}
	return def
}

// Secs returns a duration setting in whole seconds. Unset or empty gives def silently; anything
// but digits gives def and the line
//
//	hive: KEY='v' is not a whole number of seconds — using def
//
// on Warn, as the bash version printed it.
func (c *Config) Secs(key string, def int) int { return c.whole(key, def, "seconds") }

// Days returns a setting in whole days, with the same rules and warning as Secs.
func (c *Config) Days(key string, def int) int { return c.whole(key, def, "days") }

// Int returns a non-negative whole-number setting, with the same rules as Secs.
func (c *Config) Int(key string, def int) int {
	v, _ := c.Get(key)
	if v == "" {
		return def
	}
	n, ok := Digits(v)
	if !ok {
		fmt.Fprintf(c.Warn, "hive: %s='%s' is not a whole number — using %d\n", key, v, def)
		return def
	}
	return n
}

func (c *Config) whole(key string, def int, unit string) int {
	v, _ := c.Get(key)
	if v == "" {
		return def
	}
	n, ok := Digits(v)
	if !ok {
		fmt.Fprintf(c.Warn, "hive: %s='%s' is not a whole number of %s — using %d\n", key, v, unit, def)
		return def
	}
	return n
}

// Digits parses a string of ASCII digits as decimal (leading zeros are not octal). Signs, blanks
// and values that overflow are rejected; bash wrapped an overflow silently, here it gets the
// warning and the default.
func Digits(v string) (int, bool) {
	for i := 0; i < len(v); i++ {
		if v[i] < '0' || v[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(v, 10, 0)
	if err != nil {
		return 0, false
	}
	return int(n), true
}
