// Package docscheck reads what a document links to and can be linked to
// at, and places each in the document's source.
package docscheck

import (
	"bytes"
	"html"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"

	"github.com/vale-cli/vale/v3/internal/core"
)

// markdownFamily are the formats whose converter gives headings no ids, so
// the anchors a site generator would make for them are derived here, the way
// GitHub derives them.
var markdownFamily = map[string]bool{
	".md": true, ".mdx": true, ".myst": true, ".mdoc": true, ".qmd": true,
}

// tagLevel is h1 to h6's level, and 0 for any other tag.
func tagLevel(tag string) int {
	if len(tag) == 2 && tag[0] == 'h' && tag[1] >= '1' && tag[1] <= '6' {
		return int(tag[1] - '0')
	}
	return 0
}

// sectionTags hold an id that belongs to the heading they open with:
// Docutils puts a section's id on its `div` (or `section`), not on its title.
var sectionTags = map[string]bool{"div": true, "section": true}

// srcLines is the attribute a converter leaves on a block to say which lines
// of the source it was written on, as `first-last`.
const srcLines = "data-vale-src"

// openLink is an `a` element whose text is still being read.
type openLink struct {
	href string
	text strings.Builder
}

// openHeading is a heading whose text is still being read.
type openHeading struct {
	id    string
	level int
	text  strings.Builder
	// line is the line the heading is written on, where its converter
	// said, or 0.
	line int
}

// Collect lists the links, images and anchors in raw, the HTML a converter
// made of a document in format ext (a normalized extension, `.md`), whose
// source lines are lines. The HTML is read because it is the one form every
// format shares: a reference has been resolved, and a link is an `a` with
// an `href` whatever the format's own syntax was.
func Collect(raw []byte, lines []string, ext string) *core.LinkSet {
	z := xhtml.NewTokenizer(bytes.NewReader(raw))
	return collect(func() (xhtml.TokenType, xhtml.Token) {
		tt := z.Next()
		if tt == xhtml.ErrorToken {
			return tt, xhtml.Token{}
		}
		return tt, z.Token()
	}, lines, ext)
}

// CollectTree is Collect for HTML already parsed: the elements and text of
// doc in the order they'd be written, with no second reading of them.
func CollectTree(doc *xhtml.Node, lines []string, ext string) *core.LinkSet {
	return collect(treeTokens(doc), lines, ext)
}

// voidElements have no content and no end tag.
var voidElements = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true,
	"hr": true, "img": true, "input": true, "keygen": true, "link": true,
	"meta": true, "param": true, "source": true, "track": true, "wbr": true,
}

// treeTokens reads a tree as the tokens it would be written as: a start
// tag, what the element holds, and its end tag.
func treeTokens(doc *xhtml.Node) func() (xhtml.TokenType, xhtml.Token) {
	n, closing := doc, false
	return func() (xhtml.TokenType, xhtml.Token) {
		for n != nil {
			cur := n
			if closing {
				// Up, or on to the next sibling.
				if cur.NextSibling != nil {
					n, closing = cur.NextSibling, false
				} else {
					n = cur.Parent
				}
				if cur.Type == xhtml.ElementNode && !voidElements[cur.Data] {
					return xhtml.EndTagToken, xhtml.Token{Type: xhtml.EndTagToken, Data: cur.Data}
				}
				continue
			}
			if cur.FirstChild != nil && !(cur.Type == xhtml.ElementNode && voidElements[cur.Data]) {
				n = cur.FirstChild
			} else {
				closing = true
			}
			switch cur.Type {
			case xhtml.ElementNode:
				tt := xhtml.StartTagToken
				if voidElements[cur.Data] {
					tt = xhtml.SelfClosingTagToken
				}
				return tt, xhtml.Token{Type: tt, Data: cur.Data, Attr: cur.Attr}
			case xhtml.TextNode:
				return xhtml.TextToken, xhtml.Token{Type: xhtml.TextToken, Data: cur.Data}
			case xhtml.ErrorNode, xhtml.DocumentNode, xhtml.CommentNode, xhtml.DoctypeNode, xhtml.RawNode:
				// Nothing a link or an anchor is read from.
			}
		}
		return xhtml.ErrorToken, xhtml.Token{}
	}
}

func collect(next func() (xhtml.TokenType, xhtml.Token), lines []string, ext string) *core.LinkSet {
	set := &core.LinkSet{Links: []core.Link{}, Anchors: []core.Anchor{}}
	loc := newLocator(strings.Join(lines, ""))
	loc.labeled = markdownFamily[ext]

	var links []*openLink
	var head *openHeading
	// pendingID is a section's id, waiting for the heading it opens with.
	var pendingID string
	skip := 0 // depth inside elements whose text is not text: script, style
	slugs := map[string]int{}
	derive := markdownFamily[ext]

	anchor := func(id, text string, level int) {
		if ext == ".org" && generatedOrgID(id) {
			return
		}
		line := loc.heading(text)
		set.Anchors = append(set.Anchors, core.Anchor{ID: id, Text: text, Level: level, Line: line})
	}
	// srcLine is the first of the lines a block says it was written on.
	srcLine := func(tok xhtml.Token) int {
		first, _, _ := strings.Cut(attr(tok, srcLines), "-")
		if n, err := strconv.Atoi(first); err == nil && n >= 1 && n <= len(loc.starts) {
			return n
		}
		return 0
	}

	for {
		tt, tok := next()
		if tt == xhtml.ErrorToken {
			break
		}

		switch tt {
		case xhtml.StartTagToken, xhtml.SelfClosingTagToken:
			name := tok.Data
			id := attr(tok, "id")
			// Where the converter says which lines a block was written on,
			// what it holds is looked for from there: an image shown first
			// as code, and then as itself, was placed in the code.
			onLine := srcLine(tok)
			if onLine > 0 && loc.starts[onLine-1] > loc.cursor {
				loc.cursor = loc.starts[onLine-1]
			}
			if name == "script" || name == "style" {
				if tt == xhtml.StartTagToken {
					skip++
				}
				continue
			}

			if level := tagLevel(name); level > 0 && tt == xhtml.StartTagToken {
				if id == "" {
					id, pendingID = pendingID, ""
				} else if pendingID != "" {
					// The heading has its own; the section's is another name
					// for the same place.
					anchor(pendingID, "", 0)
					pendingID = ""
				}
				head = &openHeading{id: id, level: level, line: onLine}
				continue
			}

			if pendingID != "" {
				// The section did not open with a heading after all.
				anchor(pendingID, "", 0)
				pendingID = ""
			}

			switch {
			case sectionTags[name] && id != "" && tt == xhtml.StartTagToken:
				pendingID = id
				id = ""
			case name == "img":
				if src := attr(tok, "src"); src != "" {
					set.Links = append(set.Links, loc.link("image", src, attr(tok, "alt"), written(ext, src)...))
				}
			case name == "a" && tt == xhtml.StartTagToken:
				if href, ok := attribute(tok, "href"); ok {
					links = append(links, &openLink{href: href})
				} else {
					links = append(links, nil)
				}
			}

			if id != "" {
				anchor(id, "", 0)
			}
			// `<a name="x">` is an anchor HTML still honours.
			if name == "a" && id == "" {
				if n := attr(tok, "name"); n != "" {
					anchor(n, "", 0)
				}
			}

		case xhtml.EndTagToken:
			name := tok.Data
			switch {
			case name == "script" || name == "style":
				if skip > 0 {
					skip--
				}
			case tagLevel(name) > 0 && head != nil:
				text := collapse(head.text.String())
				id := head.id
				if id == "" && derive {
					id = uniqueSlug(slugs, text)
				}
				if id != "" && head.line > 0 {
					// Its line is known: the page isn't searched for its
					// text, which markup inside a heading keeps from being
					// found at all.
					set.Anchors = append(set.Anchors, core.Anchor{ID: id, Text: text, Level: head.level, Line: head.line})
				} else if id != "" {
					anchor(id, text, head.level)
				}
				head = nil
			case name == "a" && len(links) > 0:
				open := links[len(links)-1]
				links = links[:len(links)-1]
				if open != nil {
					set.Links = append(set.Links,
						loc.link("link", open.href, collapse(open.text.String()), written(ext, open.href)...))
				}
			}

		case xhtml.TextToken:
			if skip > 0 {
				continue
			}
			for _, open := range links {
				if open != nil {
					open.text.WriteString(tok.Data)
				}
			}
			if head != nil {
				head.text.WriteString(tok.Data)
			}

		case xhtml.ErrorToken, xhtml.CommentToken, xhtml.DoctypeToken:
			// Nothing a link or an anchor is read from.
		}
	}

	if pendingID != "" {
		anchor(pendingID, "", 0)
	}
	explicitIDs(set, lines, ext)
	return set
}

// generatedOrgID reports whether id is one go-org gives the containers
// around a headline's content: the headline's own id names the same place.
func generatedOrgID(id string) bool {
	return strings.HasPrefix(id, "outline-container-") || strings.HasPrefix(id, "outline-text-")
}

// sourceForm is a way a target may be written in the source: the text to
// find, how much of it to leave out of the span (a macro's prefix), and the
// target to report when it's the one found.
type sourceForm struct {
	text   string
	skip   int
	trim   int // how much of its end to leave out too (a closing brace)
	target string
}

// written are the other ways a target the converter rewrote can be written in
// the source, which is what a link check wants reported. Org exports a link
// to `x.org` as one to `x.html`; Asciidoctor does the same to an xref to
// `x.adoc` (and to Antora's `module:x.adoc`), and writes `<<id>>` and
// `xref:id[]` as `#id`; Typst's `#link(<id>)` is read as `#id` too.
func written(ext, target string) []sourceForm {
	if strings.Contains(target, "://") {
		return nil
	}
	switch ext {
	case ".org":
		if strings.HasSuffix(target, ".html") {
			t := strings.TrimSuffix(target, ".html") + ".org"
			return []sourceForm{{text: t, target: t}}
		}
	case ".tex":
		// A reference to a label: `\ref{id}`, or one of `\cref{a, id}`.
		if id, ok := strings.CutPrefix(target, "#"); ok && id != "" {
			var out []sourceForm
			for _, before := range []string{"{", ",", ", ", "["} {
				for _, after := range []string{"}", ",", "]"} {
					out = append(out, sourceForm{text: before + id + after, skip: len(before), trim: 1, target: target})
				}
			}
			return out
		}
	case ".typ":
		// A link to a label: `#link(<id>)`.
		if id, ok := strings.CutPrefix(target, "#"); ok && id != "" {
			return []sourceForm{{text: "<" + id + ">", skip: 1, target: target}}
		}
	case ".adoc":
		if id, ok := strings.CutPrefix(target, "#"); ok && id != "" {
			return []sourceForm{
				{text: "<<" + id, skip: 2, target: target},
				{text: "xref:" + id, skip: 5, target: target},
				{text: "xref:#" + id, skip: 6, target: target},
			}
		}
		path, frag, hasFrag := strings.Cut(target, "#")
		if stem, ok := strings.CutSuffix(path, ".html"); ok {
			t := stem + ".adoc"
			if hasFrag {
				t += "#" + frag
			}
			return []sourceForm{{text: t, target: t}}
		}
	}
	return nil
}

// attr is a token's attribute, or "".
func attr(tok xhtml.Token, key string) string {
	v, _ := attribute(tok, key)
	return v
}

// attribute is attr that also says whether the attribute was there:
// an empty `href` is a link to the page itself, and a missing one is no link.
func attribute(tok xhtml.Token, key string) (string, bool) {
	for _, a := range tok.Attr {
		if a.Key == key {
			return a.Val, true
		}
	}
	return "", false
}

// collapse trims s and joins its runs of whitespace into single spaces, as a
// browser shows them.
func collapse(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// slug is the anchor GitHub gives a heading: lowercased, with punctuation
// dropped and spaces made hyphens. Letters and digits in any script are kept.
func slug(text string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(strings.TrimSpace(text)) {
		switch {
		case r == ' ':
			b.WriteRune('-')
		case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsNumber(r) || unicode.IsMark(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}

// uniqueSlug is slug, numbered the way GitHub numbers a repeated heading:
// `intro`, `intro-1`, `intro-2`.
func uniqueSlug(seen map[string]int, text string) string {
	base := slug(text)
	n, ok := seen[base]
	seen[base] = n + 1
	if !ok {
		return base
	}
	id := base + "-" + strconv.Itoa(n)
	seen[id]++
	return id
}

// locator places what the HTML holds in the source it was made from.
//
// The HTML is in document order, so each search starts where the last one
// left off: two links to the same page are two places. A link's text moves
// the cursor and its target does not, unless the target is beside the text:
// a reference-style link's target is in its definition, usually at the end
// of the document, and the links between the two must still be found.
type locator struct {
	src    string
	starts []int // byte offset of each line's start
	cursor int
	// miss is, for a form not found, the earliest place it was looked for from.
	miss map[string]int
	// wasted is how much of the source was read for forms not in it, and
	// grams, made once that is several times the source, every run of four
	// bytes the source has: a form with a run it lacks is not in it.
	wasted int
	grams  []uint64
	// lastPct and lastAmp are where the source last has a `%` and a `&`:
	// past them, nothing percent-encoded or escaped is left to find.
	lastPct, lastAmp int
	// labeled is whether the source writes a link by label, its target in
	// a definition: Markdown. defs is each target's definitions, once read.
	labeled bool
	defs    map[string][]definition
}

// A definition is where a link's label is given its target: `[label]: to`.
type definition struct {
	label string
	at, n int // where the target is written, and how long it is
}

// definitions are the lines of the source that define a label as target.
func (l *locator) definitions(target string) []definition {
	if defs, ok := l.defs[target]; ok {
		return defs
	}
	var ways []string
	for _, form := range forms(target) {
		ways = append(ways, regexp.QuoteMeta(form))
	}
	re := regexp.MustCompile(`(?m)^ {0,3}\[([^\]\n]+)\]:[ \t]*<?(` + strings.Join(ways, "|") + `)>?(?:[ \t]|$)`)
	defs := []definition{}
	for _, m := range re.FindAllStringSubmatchIndex(l.src, -1) {
		defs = append(defs, definition{label: labelText(l.src[m[2]:m[3]]), at: m[4], n: m[5] - m[4]})
	}
	if l.defs == nil {
		l.defs = map[string][]definition{}
	}
	l.defs[target] = defs
	return defs
}

// labelText is a label as the text of a link written with it alone reads:
// without the marks of code and emphasis, whatever its case and spacing.
func labelText(s string) string {
	s = strings.NewReplacer("`", "", "*", "", "_", "").Replace(s)
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// defined is where a link by label has its target: in the definition of
// the label its text is, else where found already is when that is a
// definition, else in the first definition of the target from `from` on.
// after is where the link's text ends, or -1 when it wasn't found: then
// only a definition of its label will do. ok is false when the page has
// no such definition, or found is the target written after the text, as
// an inline link's is.
func (l *locator) defined(target, text string, found, from, after int) (at, n int, ok bool) { //nolint:nonamedreturns // three results read better named
	placed := after >= 0 && found >= after
	if placed {
		if gap := strings.TrimSuffix(l.src[after:found], "<"); strings.HasSuffix(gap, "](") && !strings.Contains(gap, "[") {
			return 0, 0, false
		}
	}
	defs := l.definitions(target)
	want := labelText(text)
	for _, d := range defs {
		if d.label == want {
			return d.at, d.n, true
		}
	}
	if !placed {
		// Only its label says which definition is the link's.
		return 0, 0, false
	}
	for _, d := range defs {
		if d.at == found {
			return 0, 0, false
		}
	}
	for _, d := range defs {
		if d.at >= from {
			return d.at, d.n, true
		}
	}
	if len(defs) > 0 {
		return defs[0].at, defs[0].n, true
	}
	return 0, 0, false
}

func newLocator(src string) *locator {
	starts := []int{0}
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return &locator{
		src: src, starts: starts,
		lastPct: strings.LastIndexByte(src, '%'), lastAmp: strings.LastIndexByte(src, '&'),
	}
}

// lineOf is the 0-based line holding byte offset at.
func (l *locator) lineOf(at int) int {
	lo, hi := 0, len(l.starts)-1
	for lo < hi {
		mid := (lo + hi + 1) / 2
		if l.starts[mid] <= at {
			lo = mid
		} else {
			hi = mid - 1
		}
	}
	return lo
}

// find is the first of forms in the source at or after from, and its length.
func (l *locator) find(forms []string, from int) (int, int) {
	return l.findWithin(forms, from, len(l.src))
}

// findWithin is find that looks no further than limit. What it doesn't
// find short of the page's end says nothing about the rest of the page.
func (l *locator) findWithin(forms []string, from, limit int) (int, int) {
	best, size := -1, 0
	whole := limit >= len(l.src)
	for k, form := range forms {
		if form == "" || from > limit {
			continue
		}
		// A form the first was encoded or escaped into has a `%` or a `&`
		// the first didn't, and the page has to have one left for it: a
		// target with a fragment was otherwise looked for, `%23` and all,
		// to the end of every page.
		if k > 0 {
			if from > l.lastPct && strings.Count(form, "%") > strings.Count(forms[0], "%") {
				continue
			}
			if from > l.lastAmp && strings.Count(form, "&") > strings.Count(forms[0], "&") {
				continue
			}
		}
		if !whole {
			if i := strings.Index(l.src[from:limit], form); i >= 0 && (best < 0 || from+i < best) {
				best, size = from+i, len(form)
			}
			continue
		}
		// What isn't in the rest of the page from one place isn't in it from
		// any place after: a page of links whose targets the converter wrote
		// was otherwise searched to its end for each one.
		if gone, ok := l.miss[form]; ok && from >= gone {
			continue
		}
		if l.lacks(form) {
			continue
		}
		i := strings.Index(l.src[from:], form)
		if i < 0 {
			l.wasted += len(l.src) - from
			if l.miss == nil {
				l.miss = map[string]int{}
			}
			if gone, ok := l.miss[form]; !ok || from < gone {
				l.miss[form] = from
			}
			continue
		}
		if best < 0 || from+i < best {
			best, size = from+i, len(form)
		}
	}
	return best, size
}

// gramBits is how many bits a run of four bytes is told apart by.
const gramBits = 22

// gram is where a run of four bytes is kept in grams.
func gram(a, b, c, d byte) uint32 {
	return ((uint32(a) | uint32(b)<<8 | uint32(c)<<16 | uint32(d)<<24) * 2654435761) >> (32 - gramBits)
}

// lacks reports whether the source is known not to hold form anywhere: it
// has a run of four bytes the source has none of. A page of thousands of
// links the converter wrote the targets of was read to its end for each,
// a third of the time GitLab's largest page took.
func (l *locator) lacks(form string) bool {
	if l.grams == nil {
		if l.wasted < 4*len(l.src) || len(l.src) < 4 {
			return false
		}
		l.grams = make([]uint64, 1<<(gramBits-6))
		for i := 0; i+4 <= len(l.src); i++ {
			g := gram(l.src[i], l.src[i+1], l.src[i+2], l.src[i+3])
			l.grams[g>>6] |= 1 << (g & 63)
		}
	}
	for i := 0; i+4 <= len(form); i++ {
		g := gram(form[i], form[i+1], form[i+2], form[i+3])
		if l.grams[g>>6]&(1<<(g&63)) == 0 {
			return true
		}
	}
	return false
}

// forms are the ways a value from the HTML can be written in the source: as
// it is, escaped for HTML, and percent-encoded or not.
func forms(s string) []string {
	if plainForm(s) {
		return []string{s}
	}
	out := []string{s}
	add := func(v string) {
		for _, o := range out {
			if o == v {
				return
			}
		}
		out = append(out, v)
	}
	add(html.EscapeString(s))
	add(strings.ReplaceAll(s, "&", "&amp;"))
	if decoded, err := url.PathUnescape(s); err == nil {
		add(decoded)
	}
	if encoded := (&url.URL{Path: s}).EscapedPath(); encoded != "" {
		add(encoded)
	}
	return out
}

// plainForm reports whether s is written one way only: letters, digits and
// the marks that are never escaped or encoded.
func plainForm(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '.' || c == '/' || c == '-' || c == '_' || c == '~' {
			continue
		}
		return false
	}
	return true
}

// link places one link: its text first, then its target from there. alts
// are what the target may have been in the source before the converter
// rewrote it; the one found is reported as the target.
func (l *locator) link(kind, target, text string, alts ...sourceForm) core.Link {
	from := l.cursor
	after := -1 // where the text ends, when it is found
	if text != "" && text != target {
		// Only as far as it would be taken: within three lines.
		limit := len(l.src)
		if line := l.lineOf(l.cursor) + 4; line < len(l.starts) {
			limit = l.starts[line]
		}
		if at, n := l.findWithin(forms(text), l.cursor, limit); at >= 0 && l.lineOf(at)-l.lineOf(l.cursor) <= 3 {
			from = at
			l.cursor = at + n
			after = at + n
		} else if target == "" {
			// Only its text says where a link with no target is: in its
			// brackets first, after the last link placed or, when the
			// cursor has run ahead, above it.
			held := []string{"[" + text + "]"}
			if at, n = l.find(held, l.cursor); at >= 0 {
				from = at + 1
				l.cursor = at + n
			} else if at, _ = l.find(held, 0); at >= 0 {
				from = at + 1
			} else if at, n = l.find(forms(text), l.cursor); at >= 0 {
				from = at
				l.cursor = at + n
			}
		}
	}

	out := core.Link{Kind: kind, Target: target, Text: text}
	// The candidate written first after the text, else first in the file (a
	// reference defined above its use). A rewritten form is always where the
	// link is, so finding one always moves the cursor.
	candidates := append([]sourceForm{{text: target, target: target}}, alts...)
	at, n := -1, 0
	inline := false
	for _, start := range []int{from, 0} {
		for i, c := range candidates {
			if j, m := l.find(forms(c.text), start); j >= 0 && (at < 0 || j+c.skip < at) {
				at, n, out.Target, inline = j+c.skip, m-c.skip-c.trim, c.target, i > 0
			}
		}
		if at >= 0 {
			break
		}
	}
	if at < 0 {
		// Generated: the converter wrote it, and the source has no such text.
		out.Line = l.lineOf(from) + 1
		return out
	}

	if l.labeled && !inline {
		// A target as short as `#` is written in many places that are no
		// target. A link by label has its in the label's definition.
		if d, m, ok := l.defined(out.Target, text, at, from, after); ok {
			at, n = d, m
		}
	}

	line := l.lineOf(at)
	if (inline || line-l.lineOf(from) <= 2) && at >= l.cursor {
		l.cursor = at + n
	}
	col := utf8.RuneCountInString(l.src[l.starts[line]:at])
	out.Line = line + 1
	out.Span = []int{col + 1, col + utf8.RuneCountInString(l.src[at:at+n])}
	return out
}

// heading is the line a heading's text is on, or of the cursor when its text
// is not in the source as it was shown: inline markup in a heading, or an
// anchor with no text at all.
func (l *locator) heading(text string) int {
	if text == "" {
		return l.lineOf(l.cursor) + 1
	}
	if at, n := l.find(forms(text), l.cursor); at >= 0 {
		l.cursor = at + n
		return l.lineOf(at) + 1
	}
	// Inline markup splits the text in the source: look for its first word.
	if fields := strings.Fields(text); len(fields) > 0 {
		if at, n := l.find([]string{fields[0]}, l.cursor); at >= 0 {
			l.cursor = at + n
			return l.lineOf(at) + 1
		}
	}
	return l.lineOf(l.cursor) + 1
}
