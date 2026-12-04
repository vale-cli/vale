package main

import (
	"bytes"
	"testing"

	"github.com/olekukonko/tablewriter/tw"
	"github.com/pterm/pterm"
)

// drawRows writes what the table writer does, whichever of them draws.
func TestDrawRowsIsTheTableWriters(t *testing.T) {
	long := "Found 'foo', which is a long message that goes on and on for quite a while, well past eighty columns wide."
	tables := map[string][][4]string{
		"plain":       {{"1:1", "error", long, "T.A"}, {"13:17", "suggestion", "short 'b|z'", "Style.Rule"}, {"2:1", "warning", "", "T.C"}},
		"one":         {{"1:1", "warning", "x", "T.A"}},
		"two spaces":  {{"1:1", "warning", "a  b", "T.A"}, {"100:20", "error", "c", "T.B"}},
		"not ASCII":   {{"1:1", "error", "ünïcödé 日本語", "T.A"}, {"2:2", "error", "b", "T.B"}},
		"a tab":       {{"1:1", "error", "a\tb", "T.A"}},
		"a break":     {{"1:1", "error", "a\nb", "T.A"}, {"2:2", "error", "c", "T.B"}},
		"edge spaces": {{"1:1", "error", " a ", "T.A"}, {"2:2", "error", "c", "T.B"}},
		"no message":  {{"1:1", "error", "", "T.A"}, {"2:2", "warning", "", "T.B"}},
		"no level":    {{"1:1", "", "a", "T.A"}},
		"other level": {{"1:1", "note", "a", "T.A"}},
	}
	was := pterm.PrintColor
	defer func() { pterm.PrintColor = was }()
	for _, colour := range []bool{false, true} {
		if colour {
			pterm.EnableColor()
			if red := pterm.Red("error"); red == "error" || levelWidth(red) != 5 {
				t.Fatalf("a coloured level is not read as one: %q", red)
			}
		} else {
			pterm.DisableColor()
		}
		for name, rows := range tables {
			rows = append([][4]string{}, rows...)
			for i := range rows {
				switch rows[i][1] {
				case "error":
					rows[i][1] = pterm.Red("error")
				case "warning":
					rows[i][1] = pterm.Yellow("warning")
				case "suggestion":
					rows[i][1] = pterm.Blue("suggestion")
				}
			}
			for _, wrap := range []bool{false, true} {
				var got, want bytes.Buffer
				drawRows(&got, rows, wrap)

				mode := tw.WrapNone
				if !wrap {
					mode = tw.WrapNormal
				}
				table := newBorderlessTable(&want, mode)
				for _, row := range rows {
					table.Append(row[:]) //nolint:errcheck // a test
				}
				table.Render() //nolint:errcheck // a test
				if got.String() != want.String() {
					t.Errorf("%s (colour %v, wrap %v):\n got %q\nwant %q", name, colour, wrap, got.String(), want.String())
				}
			}
		}
	}
}
