package main

import (
	"fmt"
	"os"
	"sort"

	"github.com/vale-cli/vale/v3/internal/core"
)

// PrintAlerts prints the given alerts in the user-specified format.
func PrintAlerts(linted []*core.File, config *core.Config) (bool, error) {
	if config.Flags.Sorted {
		sort.Sort(core.ByName(linted))
	}
	switch config.Flags.Output {
	case "JSON":
		return PrintJSONAlerts(linted)
	case "line":
		return PrintLineAlerts(linted, config.Flags.Relative)
	case "CLI":
		return PrintVerboseAlerts(linted, config.Flags.Wrap)
	default:
		return PrintCustomAlerts(linted, config)
	}
}

// writeOut writes b to stdout. A write that fails -- a full disk behind a
// redirect, say -- is the run's error: the report isn't whole.
func writeOut(b []byte) error {
	return outError(os.Stdout.Write(b))
}

func outError(_ int, err error) error {
	if err != nil {
		return core.NewE100("stdout", fmt.Errorf("can't write the results: %w", err))
	}
	return nil
}
