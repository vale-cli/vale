package core

import (
	"path/filepath"
	"strings"
)

// SyncFile, under a StylesPath, records the last `vale sync` there: a
// digest of what it installed from, then each style it installed, one per
// line. It's in PipeDir, which projects already ignore, but in a directory
// of its own, since an `.ini` file directly in PipeDir is read as configuration.
const SyncFile = ".vale-config/sync/stamp"

// NoSkip reports whether a rule that can't run, or a setting that names
// nothing, is an error: `--no-skip`.
func (c *Config) NoSkip() bool {
	return c != nil && c.Flags != nil && c.Flags.NoSkip
}

// SyncedStyles is the set of styles `vale sync` installed on the
// configuration's search paths.
func (c *Config) SyncedStyles() map[string]bool {
	styles := map[string]bool{}
	for _, p := range c.SearchPaths() {
		b, err := c.FS.ReadFile(filepath.Join(p, SyncFile))
		if err != nil {
			continue
		}
		lines := strings.Split(strings.TrimSpace(string(b)), "\n")
		for _, name := range lines[1:] {
			if name = strings.TrimSpace(name); name != "" {
				styles[name] = true
			}
		}
	}
	return styles
}
