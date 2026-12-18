package cli

import (
	"fmt"
	"runtime/debug"

	"github.com/spf13/cobra"
)

func versionCmd(app *App) *cobra.Command {
	c := &cobra.Command{
		Use:   "version",
		Short: "print the version and commit of this binary",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			_, err := fmt.Fprintln(cmd.OutOrStdout(), versionLine(app.Build))
			return err
		},
	}
	markSkipSetup(c)
	return c
}

// versionLine is "hive <version> <commit>". Without -ldflags the version is "dev" and the commit
// comes from the VCS stamp of the Go build, when there is one.
func versionLine(b Build) string {
	v, c := b.Version, b.Commit
	if v == "" {
		v = "dev"
	}
	if c == "" {
		c = "unknown"
		if info, ok := debug.ReadBuildInfo(); ok {
			var rev, dirty string
			for _, s := range info.Settings {
				switch s.Key {
				case "vcs.revision":
					rev = s.Value
				case "vcs.modified":
					if s.Value == "true" {
						dirty = "-dirty"
					}
				}
			}
			if rev != "" {
				c = rev + dirty
			}
		}
	}
	return fmt.Sprintf("hive %s %s", v, c)
}
