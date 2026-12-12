//go:build !js

package core

import "github.com/pterm/pterm"

// The colors of an error's banner go through pterm so `--no-color` reaches
// them.

func styleCode(code string) string { return pterm.BgRed.Sprint(code) }

func styleWarning(code string) string { return pterm.BgYellow.Sprint(code) }

func styleStopped(msg string) string { return pterm.Fuzzy.Sprint(pterm.Italic.Sprint(msg)) }

func styleGutter(n int) string {
	return pterm.NewStyle(pterm.FgGreen, pterm.Bold).Sprintf("%4d", n)
}
