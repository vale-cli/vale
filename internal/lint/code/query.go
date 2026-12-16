package code

import (
	"bytes"
	"regexp"
	"strings"
	"unicode"

	"github.com/vale-cli/vale/v3/internal/lint/code/tsw"
)

type QueryEngine struct {
	tree   *tsw.Tree
	lang   *Language
	cutset string

	// delims is the language's Delims pattern in leftmost-longest mode, so
	// that `#=` is read as one opener rather than `#` and a stray `=`.
	delims *regexp.Regexp

	// jsx is whether the grammar reads JSX, whose comments sit in braces.
	jsx bool
}

// defaultCutset is the indentation a comment is dedented by when its language
// doesn't name its own. Tabs belong here alongside spaces: a block comment
// indented with tabs that keeps them reads as an indented code block in
// Markdown, so its body is never linted -- see #1130.
const defaultCutset = " \t"

func NewQueryEngine(tree *tsw.Tree, lang *Language) *QueryEngine {
	cutset := lang.Cutset
	if cutset == "" {
		cutset = defaultCutset
	}

	delims := regexp.MustCompile(lang.Delims.String())
	delims.Longest()

	return &QueryEngine{
		tree:   tree,
		lang:   lang,
		cutset: cutset,
		delims: delims,
		jsx:    lang.Grammar == "javascript" || lang.Grammar == "tsx",
	}
}

func (qe *QueryEngine) run(meta, format string, q *tsw.Query, source []byte) []Comment {
	var comments []Comment

	if meta != "" {
		meta = "." + meta
	}

	for _, m := range qe.tree.Matches(q, source) {
		for _, c := range m.Captures {
			name := q.CaptureNameForID(c.Index)

			// A capture named with a leading underscore exists for a
			// predicate to test, not to be linted -- the convention
			// tree-sitter itself uses for internal captures. Without this,
			// the only way to test one node and extract another is to test
			// the node you extract, which forces a query to capture more
			// than the prose it wants.
			if strings.HasPrefix(name, "_") {
				continue
			}

			// A capture named `prose` is bare content -- Elixir's
			// `quoted_content`, the body of a string -- and holds no
			// decoration at all, so nothing may be taken off it. Everything
			// else -- `comment`, `docstring` -- carries its delimiters.
			prose := name == "prose"

			doc := ""
			if qe.lang.DocName != nil {
				doc = qe.lang.DocName(c.Node, source)
			}
			point := c.Node.StartPoint()
			cm := qe.comment(source, c.Node.Content(source),
				int(c.Node.StartByte()), int(point.Row), int(point.Column), int(c.Node.EndByte()),
				meta, format, doc, isComment(c.Node.Type()), prose)
			// A docstring is documentation wherever its query finds it.
			cm.IsDoc = cm.IsDoc || name == "docstring" && !cm.Trailing
			comments = append(comments, cm)
		}
	}

	return comments
}

// comment builds a Comment from a capture as written: rText begins at byte
// start of source, on row and column offset, both 0-based, and ends at end.
// isComment says the capture is a whole comment, the only kind that trails
// code.
func (qe *QueryEngine) comment(source []byte, rText string, start, row, offset, end int, meta, format, doc string, isComment, prose bool) Comment {
	// The Lua grammar's comment tokens swallow the whitespace --
	// newlines included -- that precedes them; shift the node past
	// it so Line and Offset point at the delimiter.
	trimmed := strings.TrimLeft(rText, " \t\n")
	if cut := len(rText) - len(trimmed); cut > 0 {
		pre := rText[:cut]
		if n := strings.Count(pre, "\n"); n > 0 {
			row += n
			offset = cut - (strings.LastIndexByte(pre, '\n') + 1)
		} else {
			offset += cut
		}
		rText = trimmed
		start += cut
	}

	// opener is what stripDelims takes off the front: the first
	// line's Text begins that far into its Source.
	cText, opener := rText, 0
	if !prose {
		cText = qe.stripDelims(rText)
		opener = qe.openerLen(rText)
	}

	// One entry per line of Text: how far into the matching Source
	// line that line begins. An alert's column is meaningful in Text;
	// putting it back in Source means adding this, and nothing else.
	strip := []int{opener}

	scope := "text.comment" + meta + ".line"
	// A trailing newline is part of some grammars' tokens; only a
	// newline between content makes a comment a block.
	if strings.Count(strings.TrimRight(cText, "\n"), "\n") > 0 {
		scope = "text.comment" + meta + ".block"

		// Blank the per-line decoration before measuring indentation,
		// so ` * text` is dedented as three spaces rather than read as
		// a Markdown list item. Blanking keeps the width, so nothing
		// has moved yet; the dedent below takes it off and records how
		// much.
		if !prose {
			cText = qe.blankPrefixes(cText)
		}

		// Dedent like Python's inspect.cleandoc: the first line sits on
		// (or just after) the opening delimiter, so its leading
		// whitespace is incidental and is trimmed fully; the remaining
		// lines are dedented only by the indentation common to them.
		// This removes a comment's base indentation while preserving
		// relative indentation, which is significant for markup such as
		// RST literal blocks and Markdown indented code. See #1028.
		lines := strings.Split(cText, "\n")
		common := commonIndent(lines[1:], qe.cutset)

		buf := bytes.Buffer{}
		strip = make([]int, len(lines))
		for i, line := range lines {
			var out string
			if i == 0 {
				out = strings.TrimLeft(line, qe.cutset)
			} else {
				out = stripIndent(line, common, qe.cutset)
			}

			// What came off this line, so an alert reported against it
			// can be put back exactly. Re-deriving this downstream from
			// the source line is what makes a non-whitespace cutset
			// report the wrong column.
			strip[i] = len(line) - len(out)
			if i == 0 {
				strip[i] += opener
			}

			buf.WriteString(out)
			buf.WriteString("\n")
		}

		cText = buf.String()
	}

	// Only a comment trails code. A string, JSX text or the prose inside a
	// comment can open with what reads as a delimiter, as a docstring's `"""`
	// does, but none is a comment. start and offset are the delimiter's, so
	// a Lua comment is measured on its own line rather than the one its node
	// begins on.
	trailing := isComment && followsCode(source[start-offset:start], source[end:], qe.jsx)
	if trailing {
		// A comment after code annotates its own line; it documents no
		// declaration, even one that follows it.
		doc = ""
	}

	marked := !trailing && qe.lang.DocMark != nil && qe.lang.DocMark.MatchString(rText)

	return Comment{
		IsDoc:    marked,
		Trailing: trailing,
		Line:     row + 1,
		Offset:   offset,
		Scope:    scope,
		Text:     cText,
		Source:   rText,
		Strip:    strip,
		Format:   format,
		Doc:      doc,
	}
}

// isComment reports whether a grammar's node type is a whole comment, as the
// built-in queries capture one. Rust's `doc_comment` is the prose inside a
// comment, not a comment.
func isComment(kind string) bool {
	switch kind {
	case "comment", "line_comment", "block_comment", "multiline_comment", "emmy_documentation":
		return true
	}
	return false
}

// followsCode reports whether code comes before a comment on its line, given
// the line up to the comment and what follows the comment.
//
// JSX wraps a comment in braces, `{/* */}`, so in a grammar that reads JSX a
// `{` that a `}` closes right after the comment is not code, and a run of
// such lines is one block, as a run of `//` lines is. An object literal that
// holds only a comment reads the same way.
func followsCode(before, after []byte, jsx bool) bool {
	before = bytes.TrimFunc(before, isBlank)
	if jsx && bytes.HasSuffix(before, []byte("{")) && bytes.HasPrefix(bytes.TrimLeft(after, " \t"), []byte("}")) {
		before = bytes.TrimFunc(before[:len(before)-1], isBlank)
	}
	return len(before) > 0
}

// isBlank reports whether r is whitespace or U+FEFF, the byte order mark a
// file may open with. The parser skips the mark, so a comment after it on the
// first line follows no code.
func isBlank(r rune) bool {
	return unicode.IsSpace(r) || r == '\uFEFF'
}

// stripDelims takes a comment's delimiters off its edges: the marker or
// opener at the very start -- repeated, so a `##` banner comes off whole --
// and one closer against the end, trailing whitespace aside.
//
// Only the edges: a delimiter character inside the prose -- the `#` of a
// Markdown heading, the `//` of a URL -- is content, and stripping it shifted
// every alert to its right by its width. Per-line decoration inside a block
// is blankPrefixes's job.
// openerLen is how many bytes stripDelims takes off the front of s.
func (qe *QueryEngine) openerLen(s string) int {
	n := 0
	for {
		loc := qe.delims.FindStringIndex(s[n:])
		if loc == nil || loc[0] != 0 || loc[1] == 0 {
			return n
		}
		n += loc[1]
	}
}

func (qe *QueryEngine) stripDelims(s string) string {
	// The opener, repeated so a doubled marker comes off whole.
	for {
		loc := qe.delims.FindStringIndex(s)
		if loc == nil || loc[0] != 0 || loc[1] == 0 {
			break
		}
		s = s[loc[1]:]
	}

	// The closer: one match running to the end, trailing whitespace aside.
	body := strings.TrimRight(s, " \t\n")
	tail := s[len(body):]
	if locs := qe.delims.FindAllStringIndex(body, -1); len(locs) > 0 {
		if last := locs[len(locs)-1]; last[1] == len(body) {
			s = body[:last[0]] + tail
		}
	}
	return s
}

// blankPrefixes replaces each line's comment decoration with spaces.
//
// The width is deliberately unchanged: blanking moves nothing, so the dedent
// that follows is the only step that has to account for a column, and a
// language without decoration behaves exactly as it did before.
func (qe *QueryEngine) blankPrefixes(s string) string {
	if qe.lang.Prefix == nil {
		return s
	}

	lines := strings.Split(s, "\n")
	for i, line := range lines {
		loc := qe.lang.Prefix.FindStringSubmatchIndex(line)
		if loc == nil {
			continue
		}

		// Group 1 is the decoration itself. The pattern looks past it to
		// decide whether it is decoration at all -- `*` followed by a space
		// starts a line, `*` followed by a letter starts emphasis -- but only
		// the group is blanked, so the character that settled the question is
		// left where it was.
		lo, hi := loc[0], loc[1]
		if len(loc) > 3 && loc[2] >= 0 {
			lo, hi = loc[2], loc[3]
		}

		lines[i] = line[:lo] + strings.Repeat(" ", hi-lo) + line[hi:]
	}

	return strings.Join(lines, "\n")
}

// commonIndent returns the length, in bytes, of the longest run of leading
// `cutset` characters shared by every non-blank line. Blank lines (those that
// are empty after trimming) are ignored so they don't force the indent to zero.
func commonIndent(lines []string, cutset string) int {
	common := -1
	for _, line := range lines {
		if strings.TrimLeft(line, cutset) == "" {
			continue
		}
		n := len(line) - len(strings.TrimLeft(line, cutset))
		if common == -1 || n < common {
			common = n
		}
	}
	if common < 0 {
		return 0
	}
	return common
}

// stripIndent removes up to `n` leading `cutset` characters from `line` (a line
// with fewer than `n` leading cutset characters -- e.g. a blank line -- loses
// only what it has).
func stripIndent(line string, n int, cutset string) string {
	if n <= 0 {
		return line
	}
	cut := len(line) - len(strings.TrimLeft(line, cutset))
	if cut > n {
		cut = n
	}
	return line[cut:]
}
