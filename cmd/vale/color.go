package main

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	gosync "sync"

	"github.com/olekukonko/tablewriter/tw"
	"github.com/pterm/pterm"

	"github.com/vale-cli/vale/v3/internal/core"
)

// PrintVerboseAlerts prints Alerts in verbose format.
func PrintVerboseAlerts(linted []*core.File, wrap bool) (bool, error) {
	var errors, warnings, suggestions int
	var e, w, s int
	var symbol string

	// Each file's table is drawn on its own, several at a time, and they
	// are written in order: drawing them was most of printing a large run.
	type drawn struct {
		text    bytes.Buffer
		e, w, s int
	}
	tables := make([]drawn, len(linted))
	var wg gosync.WaitGroup
	next := make(chan int)
	for range min(runtime.GOMAXPROCS(0), len(linted)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				t := &tables[i]
				t.e, t.w, t.s = printVerboseAlert(&t.text, linted[i], wrap)
			}
		}()
	}
	for i := range linted {
		next <- i
	}
	close(next)
	wg.Wait()

	out := bufio.NewWriterSize(os.Stdout, 1<<16)
	for i := range tables {
		out.Write(tables[i].text.Bytes()) //nolint:errcheck // as fmt.Printf was
		e, w, s = tables[i].e, tables[i].w, tables[i].s
		errors += e
		warnings += w
		suggestions += s
	}
	if err := out.Flush(); err != nil {
		return false, outError(0, err)
	}

	etotal := fmt.Sprintf("%d %s", errors, pluralize("error", errors))
	wtotal := fmt.Sprintf("%d %s", warnings, pluralize("warning", warnings))
	stotal := fmt.Sprintf("%d %s", suggestions, pluralize("suggestion", suggestions))

	if errors > 0 || warnings > 0 {
		symbol = "\u2716"
	} else {
		symbol = "\u2714"
	}

	n := len(linted)
	if n == 1 && strings.HasPrefix(linted[0].Path, "stdin") {
		return errors != 0, outError(fmt.Printf("%s %s, %s and %s in %s.\n", symbol,
			pterm.Red(etotal), pterm.Yellow(wtotal),
			pterm.Blue(stotal), "stdin"))
	}
	return errors != 0, outError(fmt.Printf("%s %s, %s and %s in %d %s.\n", symbol,
		pterm.Red(etotal), pterm.Yellow(wtotal),
		pterm.Blue(stotal), n, pluralize("file", n)))
}

// printVerboseAlert includes an alert's line, column, level, and message.
func printVerboseAlert(out io.Writer, f *core.File, wrap bool) (int, int, int) {
	var loc, level string
	var errors, warnings, notifications int

	alerts := f.SortedAlerts()
	if len(alerts) == 0 {
		return 0, 0, 0
	}

	fmt.Fprintf(out, "\n %s", pterm.Underscore.Sprint(core.Printable(f.Path)))
	rows := make([][4]string, 0, len(alerts))
	for _, a := range alerts {
		switch a.Severity {
		case "suggestion":
			level = pterm.Blue(a.Severity)
			notifications++
		case "warning":
			level = pterm.Yellow(a.Severity)
			warnings++
		case "error":
			level = pterm.Red(a.Severity)
			errors++
		}
		loc = strconv.Itoa(a.Line) + ":" + strconv.Itoa(a.Span[0])
		rows = append(rows, [4]string{loc, level, core.Printable(a.Message), a.Check})
	}
	fmt.Fprintln(out)
	drawRows(out, rows, wrap)
	fmt.Fprintln(out)
	return errors, warnings, notifications
}

// drawRows writes a file's alerts as a table with no lines: each cell a
// space, its text, the spaces that bring it to its column's width, and a
// space.
//
// A table of plain text is written here. The table writer measures every
// cell through a cache all tables share, behind a lock, and drawing a
// large run's tables took longer than reading its results; what it writes
// for plain text is this. Anything else (a letter that is not ASCII, a
// tab, a line break, a cell that opens or closes with a space, a column
// with nothing in it) is the table writer's to draw.
func drawRows(out io.Writer, rows [][4]string, wrap bool) {
	var width [4]int
	plain := true
	for _, row := range rows {
		for i, cell := range row {
			n := len(cell)
			if i == 1 {
				// The level, which may be coloured.
				if n = levelWidth(cell); n < 0 {
					plain = false
				}
			} else if !plainCell(cell) {
				plain = false
			}
			width[i] = max(width[i], n)
		}
		if !plain {
			break
		}
	}
	for _, w := range width {
		plain = plain && w > 0
	}
	if !plain {
		wrapMode := tw.WrapNone
		if !wrap {
			wrapMode = tw.WrapNormal
		}
		table := newBorderlessTable(out, wrapMode)
		for _, row := range rows {
			table.Append(row[:]) //nolint:errcheck // as it was
		}
		table.Render() //nolint:errcheck // as it was
		return
	}

	pad := strings.Repeat(" ", max(width[0], width[1], width[2], width[3]))
	line := make([]byte, 0, 256)
	for _, row := range rows {
		line = line[:0]
		for i, cell := range row {
			n := len(cell)
			if i == 1 {
				n = levelWidth(cell)
			}
			line = append(line, ' ')
			line = append(line, cell...)
			line = append(line, pad[:width[i]-n]...)
			line = append(line, ' ')
		}
		line = append(line, '\n')
		out.Write(line) //nolint:errcheck // as the table writer's was
	}
}

// plainCell reports whether a cell is printable ASCII that neither opens
// nor closes with a space.
func plainCell(cell string) bool {
	for i := 0; i < len(cell); i++ {
		if cell[i] < ' ' || cell[i] > '~' {
			return false
		}
	}
	return cell == "" || (cell[0] != ' ' && cell[len(cell)-1] != ' ')
}

// levelWidth is how wide a level is shown, with or without its colour,
// or -1 when it is not one of the three.
func levelWidth(cell string) int {
	for _, name := range [...]string{"suggestion", "warning", "error"} {
		if cell == name || (strings.HasPrefix(cell, "\x1b[") && strings.HasSuffix(cell, "m") &&
			strings.Count(cell, "\x1b") == 2 && strings.Contains(cell, "m"+name+"\x1b[")) {
			return len(name)
		}
	}
	return -1
}
