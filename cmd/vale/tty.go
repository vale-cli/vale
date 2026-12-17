package main

import (
	"os"

	"github.com/mattn/go-isatty"
	"github.com/pterm/pterm"
)

// isTTY reports whether f is an interactive terminal.
func isTTY(f *os.File) bool {
	fd := f.Fd()
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}

// init turns styling off when nobody is there to read it.
//
// Color is for a person looking at a terminal. Redirected to a file or piped
// into another program it is noise the reader has to strip -- which Vale's own
// end-to-end suite was doing before it could compare anything. This runs
// before the flags are parsed so that a usage message printed during parsing
// is already plain.
//
// `NO_COLOR` is honored a layer down, by pterm. `FORCE_COLOR` and
// `CLICOLOR_FORCE` keep the styling where there is no terminal, for a log
// that shows it.
func init() {
	if !isTTY(os.Stdout) && !colorForced() {
		pterm.DisableColor()
	}
}

func colorForced() bool {
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	for _, name := range []string{"FORCE_COLOR", "CLICOLOR_FORCE"} {
		if v := os.Getenv(name); v != "" && v != "0" {
			return true
		}
	}
	return false
}

// configureColor applies the flags, once they are known.
func configureColor() {
	if Flags.NoColor {
		pterm.DisableColor()
	}
}
