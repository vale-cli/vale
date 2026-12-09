package check

import (
	"regexp"
	"strconv"
	"strings"
)

// tableRow is one row of a table as its format writes it: where in the
// block it starts, in bytes, and how many cells it has.
type tableRow struct {
	at, cells int
}

// tableExts is the format each extension a block's scope ends with is read
// as, for the formats whose rows are not lines of pipes.
var tableExts = map[string]string{
	"adoc": "adoc", "asciidoc": "adoc", "asc": "adoc",
	"rst": "rst", "rest": "rst",
	"org":  "org",
	"html": "html", "htm": "html", "shtml": "html", "xhtml": "html",
	"tex": "tex", "ltx": "tex", "latex": "tex",
	"typ":  "typ",
	"qdoc": "qdoc", "qdocinc": "qdoc",
}

// tableRows is the rows of a table written in the format scope ends with,
// or nil where a row is a line, as in Markdown.
func tableRows(scope, text string) []tableRow {
	ext := scope[strings.LastIndexByte(scope, '.')+1:]
	switch tableExts[ext] {
	case "adoc":
		return adocRows(text)
	case "rst":
		return rstRows(text)
	case "org":
		return orgRows(text)
	case "html":
		return htmlRows(text)
	case "tex":
		return texRows(text)
	case "typ":
		return typRows(text)
	case "qdoc":
		return qdocRows(text)
	}
	return nil
}

// lineStarts is where each line of text starts.
func lineStarts(text string) []int {
	starts := []int{0}
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' && i+1 < len(text) {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// lineAt is the line of text that starts at start.
func lineAt(text string, start int) string {
	line, _, _ := strings.Cut(text[start:], "\n")
	return strings.TrimRight(line, "\r")
}

var (
	// reADocCell opens an AsciiDoc cell: `|`, after any span or style,
	// `2+|`, `3*|`, `a|`, at the start of a line or after space.
	reADocCell = regexp.MustCompile(`(?:^|[ \t])((?:\d+\*)?(?:\d*\.?\d*\+)?[<^>]?(?:\.[<^>])?[aehlmdsv]?)\|`)
	// reADocCols is the columns a table's `cols` attribute names.
	reADocCols = regexp.MustCompile(`cols\s*=\s*"?([^"\]]*)"?`)
)

// adocRows reads an AsciiDoc table: its cells fill rows as wide as its
// columns, which its `cols` names or its first line's cells say.
func adocRows(text string) []tableRow {
	starts := lineStarts(text)
	open := -1
	cols := 0
	type cell struct{ at, width int }
	var cells []cell
	firstLine := -1
	for i, start := range starts {
		line := lineAt(text, start)
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "|===") {
			if open >= 0 {
				break
			}
			open = i
			continue
		}
		if open < 0 {
			if m := reADocCols.FindStringSubmatch(line); m != nil {
				cols = adocColCount(m[1])
			}
			continue
		}
		if trimmed == "" {
			continue
		}
		found := 0
		for _, m := range reADocCell.FindAllStringSubmatchIndex(line, -1) {
			at := m[3] // the `|` itself
			if at > 0 && line[at-1] == '\\' {
				continue
			}
			spec := line[m[2]:m[3]]
			width := 1
			if n, _, ok := strings.Cut(spec, "*"); ok {
				// Duplicated: `3*|` is three cells.
				if k, err := strconv.Atoi(n); err == nil && k > 0 {
					for j := 1; j < k; j++ {
						cells = append(cells, cell{start + m[2], 1})
					}
				}
			} else if span, _, spans := strings.Cut(spec, "+"); spans && !strings.HasPrefix(spec, ".") {
				// Spanning columns: `2+|`.
				if k, err := strconv.Atoi(strings.Split(span, ".")[0]); err == nil && k > 1 {
					width = k
				}
			}
			cells = append(cells, cell{start + m[2], width})
			found++
		}
		if found > 0 && firstLine < 0 {
			firstLine = len(cells)
		}
	}
	if len(cells) == 0 {
		return []tableRow{}
	}
	if cols == 0 {
		cols = 0
		for _, c := range cells[:firstLine] {
			cols += c.width
		}
	}
	var rows []tableRow
	used := cols
	for _, c := range cells {
		if used >= cols {
			rows = append(rows, tableRow{at: c.at})
			used = 0
		}
		rows[len(rows)-1].cells += c.width
		used += c.width
	}
	return rows
}

// adocColCount is how many columns a `cols` value names: `3*` or a list.
func adocColCount(spec string) int {
	spec = strings.TrimSpace(spec)
	if n, _, ok := strings.Cut(spec, "*"); ok && !strings.Contains(spec, ",") {
		if k, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
			return k
		}
	}
	if k, err := strconv.Atoi(spec); err == nil {
		return k
	}
	total := 0
	for _, part := range strings.FieldsFunc(spec, func(r rune) bool { return r == ',' || r == ';' }) {
		if n, _, ok := strings.Cut(part, "*"); ok {
			if k, err := strconv.Atoi(strings.TrimSpace(n)); err == nil {
				total += k
				continue
			}
		}
		total++
	}
	return total
}

var (
	reRSTBorder     = regexp.MustCompile(`^\s*=+(?:\s+=+)+\s*$`)
	reRSTGridBorder = regexp.MustCompile(`^\s*\+[-=+]+\+\s*$`)
)

// rstRows reads a reStructuredText table: a grid table's rows are between
// its rules, and a simple table's are its lines, its cells the columns
// its rules mark that hold text.
func rstRows(text string) []tableRow {
	starts := lineStarts(text)
	rows := []tableRow{}
	if len(starts) > 0 && reRSTGridBorder.MatchString(lineAt(text, starts[0])) {
		open := true
		for _, start := range starts {
			line := lineAt(text, start)
			if reRSTGridBorder.MatchString(line) {
				open = true
				continue
			}
			if open && strings.HasPrefix(strings.TrimSpace(line), "|") {
				rows = append(rows, tableRow{at: start, cells: strings.Count(strings.TrimSpace(line), "|") - 1})
				open = false
			}
		}
		return rows
	}
	var cols [][2]int
	for _, start := range starts {
		line := lineAt(text, start)
		if reRSTBorder.MatchString(line) {
			if cols == nil {
				for _, m := range regexp.MustCompile(`=+`).FindAllStringIndex(line, -1) {
					cols = append(cols, [2]int{m[0], m[1]})
				}
			}
			continue
		}
		if cols == nil || strings.TrimSpace(line) == "" {
			continue
		}
		n := 0
		for k, c := range cols {
			end := c[1]
			if k == len(cols)-1 || end > len(line) {
				end = len(line)
			}
			if c[0] < len(line) && strings.TrimSpace(line[c[0]:end]) != "" {
				n++
			}
		}
		if len(rows) > 0 && cols[0][0] < len(line) && strings.TrimSpace(line[:min(cols[0][1], len(line))]) == "" {
			// A line with nothing in its first column goes on with the row.
			continue
		}
		rows = append(rows, tableRow{at: start, cells: n})
	}
	return rows
}

// orgRows reads an Org table: a row a line of pipes, a rule no row.
func orgRows(text string) []tableRow {
	rows := []tableRow{}
	for _, start := range lineStarts(text) {
		line := strings.TrimSpace(lineAt(text, start))
		if !strings.HasPrefix(line, "|") || strings.HasPrefix(line, "|-") {
			continue
		}
		rows = append(rows, tableRow{at: start + strings.Index(lineAt(text, start), "|"), cells: tableCells(line)})
	}
	return rows
}

var (
	reHTMLRow  = regexp.MustCompile(`(?i)<tr\b`)
	reHTMLCell = regexp.MustCompile(`(?i)<t[dh]\b`)
	reHTMLSpan = regexp.MustCompile(`(?i)\bcolspan\s*=\s*"?(\d+)`)
)

// htmlRows reads an HTML table: a row is a `<tr>`, its cells the `<td>`s
// and `<th>`s in it, as wide as they span.
func htmlRows(text string) []tableRow {
	rows := []tableRow{}
	at := reHTMLRow.FindAllStringIndex(text, -1)
	for i, m := range at {
		end := len(text)
		if i+1 < len(at) {
			end = at[i+1][0]
		}
		n := 0
		body := text[m[0]:end]
		for _, c := range reHTMLCell.FindAllStringIndex(body, -1) {
			tag := body[c[0]:]
			tag = tag[:max(strings.IndexByte(tag, '>'), 0)]
			if s := reHTMLSpan.FindStringSubmatch(tag); s != nil {
				if k, err := strconv.Atoi(s[1]); err == nil && k > 1 {
					n += k
					continue
				}
			}
			n++
		}
		rows = append(rows, tableRow{at: m[0], cells: n})
	}
	return rows
}

var (
	reTeXTabular = regexp.MustCompile(`\\begin\{(?:tabular\*?|tabularx|longtable|tabulary|array)\}(?:\{[^{}]*\})?(?:\[[^\]]*\])?\{(?:[^{}]|\{[^{}]*\})*\}`)
	reTeXRule    = regexp.MustCompile(`\\(?:hline|toprule|midrule|bottomrule|cline\{[^}]*\}|cmidrule(?:\([^)]*\))?\{[^}]*\})`)
	reTeXSpan    = regexp.MustCompile(`\\multicolumn\{(\d+)\}`)
	reTeXComment = regexp.MustCompile(`(?m)(^|[^\\])%.*$`)
)

// texRows reads a LaTeX table: rows end at `\\`, and cells are set apart
// by `&`.
func texRows(text string) []tableRow {
	rows := []tableRow{}
	body := 0
	if m := reTeXTabular.FindStringIndex(text); m != nil {
		body = m[1]
	}
	end := len(text)
	if i := strings.LastIndex(text, `\end{`); i > body {
		end = i
	}
	at := body
	for at < end {
		stop := strings.Index(text[at:end], `\\`)
		next := end
		if stop >= 0 {
			next = at + stop + 2
		} else {
			stop = end - at
		}
		row := text[at : at+stop]
		clean := reTeXComment.ReplaceAllString(reTeXRule.ReplaceAllString(row, ""), "$1")
		if strings.TrimSpace(clean) != "" {
			n := strings.Count(clean, "&") - strings.Count(clean, `\&`) + 1
			for _, s := range reTeXSpan.FindAllStringSubmatch(clean, -1) {
				if k, err := strconv.Atoi(s[1]); err == nil && k > 1 {
					n += k - 1
				}
			}
			lead := len(row) - len(strings.TrimLeft(row, " \t\r\n"))
			for _, r := range reTeXRule.FindAllStringIndex(row, -1) {
				if r[0] <= lead {
					lead = r[1] + len(row[r[1]:]) - len(strings.TrimLeft(row[r[1]:], " \t\r\n"))
				}
			}
			rows = append(rows, tableRow{at: at + lead, cells: n})
		}
		at = next
	}
	return rows
}

// reTypColumns is how many columns a Typst table has: a number, or a list.
var reTypColumns = regexp.MustCompile(`columns\s*:\s*(\d+|\([^()]*\))`)

// typRows reads a Typst table: its cells, the `[...]` among its arguments,
// fill rows as wide as its columns.
func typRows(text string) []tableRow {
	open := strings.Index(text, "table(")
	if open < 0 {
		return []tableRow{}
	}
	cols := 1
	if m := reTypColumns.FindStringSubmatch(text[open:]); m != nil {
		if k, err := strconv.Atoi(m[1]); err == nil {
			cols = k
		} else {
			cols = len(strings.Split(strings.Trim(m[1], "()"), ","))
		}
	}
	var cells []int
	depth, brackets := 0, 0
	for i := open + len("table"); i < len(text); i++ {
		switch text[i] {
		case '(':
			if brackets == 0 {
				depth++
			}
		case ')':
			if brackets == 0 {
				depth--
			}
		case '[':
			if brackets == 0 {
				cells = append(cells, i)
			}
			brackets++
		case ']':
			brackets--
		}
		if depth == 0 {
			break
		}
	}
	rows := []tableRow{}
	for k, at := range cells {
		if k%cols == 0 {
			rows = append(rows, tableRow{at: at})
		}
		rows[len(rows)-1].cells++
	}
	return rows
}

// qdocRows reads a QDoc table: a row opens at `\header` or `\row`, and its
// cells are the `\li`s under it.
func qdocRows(text string) []tableRow {
	rows := []tableRow{}
	for _, start := range lineStarts(text) {
		line := strings.TrimSpace(lineAt(text, start))
		switch {
		case line == `\header` || line == `\row` || strings.HasPrefix(line, `\header `) || strings.HasPrefix(line, `\row `):
			rows = append(rows, tableRow{at: start + strings.Index(lineAt(text, start), `\`)})
		case (line == `\li` || strings.HasPrefix(line, `\li `)) && len(rows) > 0:
			rows[len(rows)-1].cells++
		}
	}
	return rows
}
