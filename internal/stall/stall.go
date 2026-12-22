// Package stall holds what both hives share in telling the coordinator about a drone that is alive
// but gets nowhere: the thresholds and the count of its working time.
package stall

import "github.com/jmcjm/Hivemind/internal/config"

// WorkGap is the longest silence, in seconds, between two looks at a drone that still counts as
// working time. The looks come every few minutes at most; a longer silence means the machine, or
// whoever looks, was off (a night of suspend), and those hours are no drone's work.
const WorkGap = 15 * 60

// Renotify is HIVE_SWEEP_RENOTIFY: the seconds before the same drone in the same state is told again.
func Renotify(c *config.Config) int64 { return int64(c.Secs("HIVE_SWEEP_RENOTIFY", 3600)) }

// WorkingWarn is HIVE_WORKING_WARN: the seconds a drone works before the coordinator hears of it.
func WorkingWarn(c *config.Config) int64 { return int64(c.Secs("HIVE_WORKING_WARN", 3600)) }

// BackgroundWait is HIVE_SWEEP_BGWAIT: the seconds a drone may wait on its own background shells.
func BackgroundWait(c *config.Config) int64 { return int64(c.Secs("HIVE_SWEEP_BGWAIT", 7200)) }

// Worked adds the time from the look at last to the one at now to acc, counted up to WorkGap.
func Worked(acc, last, now int64) int64 { return acc + min(max(now-last, 0), WorkGap) }
