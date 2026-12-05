package docscheck

import (
	"regexp"
	"slices"
	"strings"

	"github.com/vale-cli/vale/v3/internal/core"
)

// Explicit ids: the id an author gives a heading, which a link's fragment
// then names instead of the one derived from the heading's text. The
// converters drop them or leave them in the text, so they are read from the
// source, on the line each heading was placed at:
//
//   - Markdown and its family: `## Setup {#custom}`, as Pandoc, Quarto,
//     kramdown, Hugo, Docusaurus and MkDocs' attr_list write it, and
//     Markdoc's `## Setup {% #custom %}`.
//   - MyST: a target, `(custom)=`, on a line of its own before anything.
//   - Org: a headline's `:CUSTOM_ID:` property.
var (
	reAttrID    = regexp.MustCompile(`\s*\{:?\s*#([^\s}]+)[^}]*\}\s*$`)
	reMarkdocID = regexp.MustCompile(`\s*\{%\s*#([^\s%]+)\s*%\}\s*$`)
	reMySTLabel = regexp.MustCompile(`^\(([^)\s]+)\)=\s*$`)
	reCustomID  = regexp.MustCompile(`(?i)^\s*:CUSTOM_ID:\s*(\S+)\s*$`)
	reTeXLabel  = regexp.MustCompile(`\\label\{([^{}]+)\}`)
	reRSTTarget = regexp.MustCompile("^\\s*\\.\\. _`?([^`:]+)`?:\\s*$")
	reRSTID     = regexp.MustCompile(`[^a-z0-9]+`)
)

// explicitIDs gives set's headings the ids their source lines give them,
// and adds the targets that stand alone.
func explicitIDs(set *core.LinkSet, lines []string, ext string) {
	line := func(n int) string {
		if n < 1 || n > len(lines) {
			return ""
		}
		return strings.TrimRight(lines[n-1], "\r\n")
	}

	switch {
	case markdownFamily[ext]:
		for i := range set.Anchors {
			a := &set.Anchors[i]
			if a.Level == 0 {
				continue
			}
			src := line(a.Line)
			if !strings.Contains(src, "{") {
				continue
			}
			for _, re := range []*regexp.Regexp{reMarkdocID, reAttrID} {
				if m := re.FindStringSubmatch(src); m != nil {
					a.ID = m[1]
					a.Text = strings.TrimSpace(re.ReplaceAllString(a.Text, ""))
					break
				}
			}
		}
		if ext == ".myst" || ext == ".md" {
			fence := ""
			for i, raw := range lines {
				l := strings.TrimRight(raw, "\r\n")
				if m := reFence.FindStringSubmatch(l); m != nil {
					if fence == "" {
						fence = m[1]
					} else if closes(l, fence) {
						fence = ""
					}
					continue
				}
				if fence != "" {
					continue
				}
				if m := reMySTLabel.FindStringSubmatch(l); m != nil && !hasID(set, m[1]) {
					set.Anchors = append(set.Anchors, core.Anchor{ID: m[1], Line: i + 1})
				}
			}
		}
	case ext == ".tex":
		// A label names the place it's written, whatever it follows: a
		// section, a figure, an equation.
		for i, raw := range lines {
			for _, m := range reTeXLabel.FindAllStringSubmatch(uncommented(raw), -1) {
				if id := strings.TrimSpace(m[1]); id != "" && !hasID(set, id) {
					set.Anchors = append(set.Anchors, core.Anchor{ID: id, Line: i + 1})
				}
			}
		}
	case ext == ".rst":
		// A target written on its own names what follows it. One with an
		// address after it is a link's, not a place on the page.
		for i, raw := range lines {
			m := reRSTTarget.FindStringSubmatch(strings.TrimRight(raw, "\r\n"))
			if m == nil {
				continue
			}
			id := strings.Trim(reRSTID.ReplaceAllString(strings.ToLower(m[1]), "-"), "-")
			if id == "" {
				continue
			}
			// The converter has the id, and not the line it is written on.
			at := slices.IndexFunc(set.Anchors, func(a core.Anchor) bool { return a.ID == id })
			switch {
			case at < 0:
				set.Anchors = append(set.Anchors, core.Anchor{ID: id, Line: i + 1})
			case set.Anchors[at].Level == 0:
				set.Anchors[at].Line = i + 1
			}
		}
	case ext == ".org":
		for i := range set.Anchors {
			a := &set.Anchors[i]
			if a.Level == 0 {
				continue
			}
			// The drawer follows the headline; Vale's own preparation may
			// have put lines between them.
			at := 0
			for n := a.Line + 1; n <= a.Line+3; n++ {
				if strings.EqualFold(strings.TrimSpace(line(n)), ":PROPERTIES:") {
					at = n
					break
				}
			}
			if at == 0 {
				continue
			}
			for n := at + 1; n <= len(lines); n++ {
				src := line(n)
				if strings.EqualFold(strings.TrimSpace(src), ":END:") {
					break
				}
				if m := reCustomID.FindStringSubmatch(src); m != nil {
					a.ID = m[1]
					break
				}
			}
		}
	}
}

func hasID(set *core.LinkSet, id string) bool {
	for _, a := range set.Anchors {
		if a.ID == id {
			return true
		}
	}
	return false
}

// uncommented is a LaTeX line without its comment: what follows a `%` no
// backslash escapes.
func uncommented(line string) string {
	for i := 0; i < len(line); i++ {
		switch line[i] {
		case '\\':
			i++
		case '%':
			return line[:i]
		}
	}
	return line
}

// reFence is a line that opens or closes a fenced block.
var reFence = regexp.MustCompile("^\\s*(`{3,}|~{3,})")

// closes reports whether line closes a fence opened with marker: at least
// as long a run of the same character, and nothing after it.
func closes(line, marker string) bool {
	t := strings.TrimSpace(line)
	run := strings.TrimLeft(t, marker[:1])
	return len(t)-len(run) >= len(marker) && run == ""
}
