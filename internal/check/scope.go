package check

import (
	"fmt"
	"hash/fnv"
	"slices"
	"strings"
	"sync"

	"github.com/andybalholm/cascadia"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// Parsed scopes and selectors are cached rather than rebuilt.
//
// Both are derived from strings that are fixed for the life of a run: a rule's
// scope comes from its definition, and a block's from the parser. But they were
// parsed afresh for every rule against every block, which for a large style is
// millions of times. Together they accounted for roughly 70% of everything Vale
// allocated -- 13 GB of 18 GB on a 650 KB file -- and the resulting garbage
// collection cost more than the regular-expression matching did.
//
// The parsed values are read-only, so one copy can serve every caller.
var (
	scopeCache    sync.Map // string -> Scope
	selectorCache sync.Map // string -> Selector
)

// cachedSelector parses a dotted scope string, reusing an earlier parse.
func cachedSelector(value string) Selector {
	if hit, ok := selectorCache.Load(value); ok {
		return hit.(Selector) //nolint:errcheck // only Selectors are stored
	}
	sel := NewSelector(strings.Split(value, "."))
	selectorCache.Store(value, sel)
	return sel
}

// A Selector represents a named section of text.
type Selector struct {
	Value   []string // e.g., text.comment.line.py
	Negated bool

	// sections is Value split on ".", computed once.
	//
	// Contains calls Sections on both operands, so a single scope comparison
	// re-split both selectors; with a rule run against every block that was
	// 40% of everything Vale allocated after the scope cache landed. Value
	// never changes after construction, so the split is done with it.
	//
	// A Selector built as a literal rather than through NewSelector leaves
	// this nil, and Sections falls back to splitting on demand.
	sections []string
}

type Scope struct {
	Selectors map[string][]Selector

	// Excluded names the inline scopes the rule negates, such as `link`:
	// the text of those elements is left out of the blocks the rule runs on.
	Excluded []string

	// Spans names what a rule beside `raw` reads in place of a block as
	// written: each `code`, `link`, `url`, `comment`, `html` or `math` in it.
	Spans []string
}

// inlineScopes are the scopes an inline element carries on its own.
var inlineScopes = map[string]bool{"link": true, "strong": true, "emphasis": true, "code": true, "quote": true}

// rawInlineScopes are what a block as written holds that a block of prose
// has no trace of, and a scope beside `raw` may leave out: a comment, where
// a link goes, a tag, math between dollar signs, a fence's info string,
// the label a link is defined under or refers to.
var rawInlineScopes = map[string]bool{"comment": true, "url": true, "html": true, "math": true, "info": true, "label": true}

func NewSelector(value []string) Selector {
	negated := false

	parts := []string{}
	for i, m := range value {
		m = strings.TrimSpace(m)
		if i == 0 && strings.HasPrefix(m, "~") {
			m = strings.TrimPrefix(m, "~")
			negated = true
		}
		parts = append(parts, m)
	}

	return Selector{Value: parts, Negated: negated, sections: split(parts)}
}

// split flattens dotted parts into their sections.
func split(value []string) []string {
	parts := make([]string, 0, len(value))
	for _, m := range value {
		parts = append(parts, strings.Split(m, ".")...)
	}
	return parts
}

func NewScope(value []string) Scope {
	key := strings.Join(value, "\x00")
	if hit, ok := scopeCache.Load(key); ok {
		return hit.(Scope) //nolint:errcheck // only Scopes are stored
	}

	scope := map[string][]Selector{}
	for _, v := range value {
		selectors := []Selector{}
		parts := splitOutside(v, '&')
		blocks := narrowsRaw(v)
		span := rawSpan(v)
		for _, part := range parts {
			if blocks && strings.TrimSpace(part) == "raw" {
				// A rule that names what a block holds reads each of
				// those, and not the block.
				if span != "" {
					selectors = append(selectors, NewSelector([]string{RawSpan}))
					continue
				}
				selectors = append(selectors, NewSelector([]string{RawBlock}))
				continue
			}
			selectors = append(selectors, newPart(part, len(parts) == 1))
		}
		scope[v] = selectors
	}

	built := Scope{Selectors: scope}
	for v, selectors := range scope {
		raw := narrowsRaw(v)
		if span := rawSpan(v); span != "" && !slices.Contains(built.Spans, span) {
			built.Spans = append(built.Spans, span)
		}
		for _, part := range selectors {
			if part.Negated && len(part.Value) == 1 && (inlineScopes[part.Value[0]] || raw && rawInlineScopes[part.Value[0]]) {
				built.Excluded = append(built.Excluded, part.Value[0])
			}
		}
	}
	scopeCache.Store(key, built)

	return built
}

// RawBlock is the scope of one block as the page writes it: its source
// lines, markers and all. A rule writes `raw` beside a `doc(...)` term,
// `raw & doc(ul)` or `raw & ~doc(pre)`; this is the name that narrowed
// form goes by, so a rule on the whole file doesn't run on each block too.
const RawBlock = "rawblock"

// PageBlocks is what a rule on the whole page asks for when it reads the
// page's blocks: a script scoped `raw` that reads `blocks`. It makes the
// page's blocks be placed, as a rule on one of them does.
const PageBlocks = "pageblocks"

// PageSpans is what a script asks for when it reads `spans`: on the whole
// page, those are the page's footnotes as written.
const PageSpans = "pagespans"

// PageSkipped is what a script asks for when it reads `comments` or
// `front_matter`: where the page writes each.
const PageSkipped = "pageskipped"

// PageLinks is what a script asks for when it reads `links`, `anchors` or
// `definitions`: the page's, each where it is written.
const PageLinks = "pagelinks"

// RawSpan is the scope of one thing a block as written holds: a code span,
// a link, where a link goes, a comment, a tag, a pair of emphasis markers
// that made no emphasis. A rule writes it as `raw`
// beside the thing's name, `raw & code` or `raw & doc(p) & link.inline`,
// and reads each one from its first character to its last, as written.
const RawSpan = "rawspan"

// IsRaw reports whether a block's scope is one of a page as written: a
// block of it, or something a block holds.
func IsRaw(scope string) bool {
	return strings.HasPrefix(scope, RawBlock) || strings.HasPrefix(scope, RawSpan)
}

// narrowsRaw reports whether a scope chains `raw` with a `doc(...)` term,
// or with the name of something a block holds.
func narrowsRaw(scope string) bool {
	raw, doc := false, false
	for _, part := range splitOutside(scope, '&') {
		term := strings.TrimPrefix(strings.TrimSpace(part), "~")
		if _, ok := docSelection(term); ok {
			doc = true
		} else if base, _, _ := strings.Cut(term, "."); term != strings.TrimSpace(part) && (inlineScopes[base] || rawInlineScopes[base]) {
			// Leaving out what a block holds reads the blocks too:
			// `raw & ~url` matched nothing as a scope over the file.
			doc = true
		} else if strings.TrimSpace(part) == "raw" {
			raw = true
		}
	}
	return raw && (doc || rawSpanIn(scope) != "")
}

// rawSpan is what a scope beside `raw` reads in place of a block: the
// first term that names something a block holds and doesn't negate it.
func rawSpan(scope string) string {
	raw := false
	for _, part := range splitOutside(scope, '&') {
		if strings.TrimSpace(part) == "raw" {
			raw = true
		}
	}
	if !raw {
		return ""
	}
	return rawSpanIn(scope)
}

// rawSpanKind reports whether base names something a block as written
// holds, which a rule beside `raw` reads on its own.
func rawSpanKind(base string) bool {
	return base == "code" || base == "link" || base == "emphasis" || base == "strong" || base == "delimiter" || base == "frontmatter" || base == "footnote" || rawInlineScopes[base]
}

func rawSpanIn(scope string) string {
	for _, part := range splitOutside(scope, '&') {
		term := strings.TrimSpace(part)
		if base, _, _ := strings.Cut(term, "."); rawSpanKind(base) {
			return base
		}
	}
	return ""
}

// Macthes the scope `s` matches `s2`.
func (s Scope) Matches(blk nlp.Block) bool {
	candidate := cachedSelector(blk.Scope)
	parent := cachedSelector(blk.Parent)

	// A sentence fragment's scope is its parent's plus `sentence`, so any
	// selector it satisfies without naming `sentence` is satisfied by the
	// parent block too -- and that is the copy such a rule must see: a
	// `scope: heading` rule reading a heading one fragment at a time reported
	// `a.` as a whole heading (#1150).
	fragment := strings.HasPrefix(blk.Scope, "sentence.")

	// A block of one kind, built because some rule asked for it, is read
	// only by a rule that names that kind: what a page writes, beside `raw`,
	// or an inline element such as `code` or `link`. `~heading` is every
	// block of prose but a heading, not the code and links inside them.
	kind, _, _ := strings.Cut(blk.Scope, ".")
	switch {
	case strings.HasPrefix(blk.Scope, RawSpan):
		kind = RawSpan
	case strings.HasPrefix(blk.Scope, RawBlock):
		kind = RawBlock
	case !inlineScopes[kind]:
		kind = ""
	}

	for _, sel := range s.Selectors {
		if fragment && !asksForSentence(sel) {
			continue
		}
		if kind != "" && !slices.ContainsFunc(sel, func(part Selector) bool { return !part.Negated && part.Has(kind) }) {
			continue
		}
		if s.partMatches(candidate, parent, sel) {
			return true
		}
	}

	return false
}

// asksForSentence reports whether any of the AND-ed parts names `sentence`
// without negating it.
func asksForSentence(options []Selector) bool {
	for _, part := range options {
		if !part.Negated && part.Has("sentence") {
			return true
		}
	}
	return false
}

func (s Scope) partMatches(target, parent Selector, options []Selector) bool {
	for _, part := range options {
		tm := target.Contains(part)
		pm := parent.Contains(part)
		if !part.Negated {
			if !tm {
				return false
			}
			continue
		}
		// A negated part excludes the element and whatever is inside it.
		if tm || pm {
			return false
		}
		if !isFormat(part) && (target.Has("raw") || target.Has("summary") || target.Has("doc")) {
			// This can't apply to sized scopes, nor to a selection, whose
			// text is linted where it lies. A format can: `raw & ~adoc`.
			return false
		}
	}
	return true
}

// isFormat reports whether a part names a file's format and nothing else,
// as `adoc` does.
func isFormat(part Selector) bool {
	sections := part.Sections()
	if len(sections) != 1 {
		return false
	}
	_, kind := core.FormatFromExt("x."+sections[0], nil)
	return kind != "unknown"
}

// Sections splits a Selector into its parts -- e.g., text.comment.line.py ->
// []string{"text", "comment", "line", "py"}.
func (s *Selector) Sections() []string {
	if s.sections != nil {
		return s.sections
	}
	// Not built by NewSelector. Computed rather than stored, so a Selector
	// shared between goroutines is not written to behind their backs.
	return split(s.Value)
}

// Contains determines if all if sel's sections are in s.
func (s *Selector) Contains(sel Selector) bool {
	return core.AllStringsInSlice(sel.Sections(), s.Sections())
}

// ContainsString determines if all if sel's sections are in s.
func (s *Selector) ContainsString(scope []string) bool {
	for _, option := range scope {
		sel := Selector{Value: []string{option}, sections: split([]string{option})}
		if !s.Contains(sel) {
			return false
		}
	}
	return true
}

// Equal determines if sel == s.
func (s *Selector) Equal(sel Selector) bool {
	if len(s.Value) == len(sel.Value) {
		for i, v := range s.Value {
			if sel.Value[i] != v {
				return false
			}
		}
		return true
	}
	return false
}

// Has determines if s has a part equal to scope.
func (s *Selector) Has(scope string) bool {
	return core.StringInSlice(scope, s.Sections())
}

// newPart parses one `&`-separated term of a scope.
//
// A `doc(...)` term names elements of the document view by CSS selector. On
// its own it selects the matched element as a block, `doc.<id>`; beside
// another term, or negated, it narrows to blocks inside the element, which
// carry `in.<id>`.
func newPart(part string, standalone bool) Selector {
	term := strings.TrimSpace(part)
	negated := strings.HasPrefix(term, "~")
	term = strings.TrimPrefix(term, "~")

	sel, ok := docSelection(term)
	if !ok {
		return NewSelector(strings.Split(part, "."))
	}

	kind := "in"
	if standalone && !negated {
		kind = "doc"
	}
	return Selector{Value: []string{term}, Negated: negated, sections: []string{kind, docID(sel)}}
}

// docSelection returns the selector inside a `doc(...)` term.
func docSelection(term string) (string, bool) {
	if strings.HasPrefix(term, "doc(") && strings.HasSuffix(term, ")") {
		return term[len("doc(") : len(term)-1], true
	}
	return "", false
}

// docID names a selector. It is derived from the selector's text so that a
// rule and the walker agree on it without sharing state.
func docID(sel string) string {
	h := fnv.New32a()
	h.Write([]byte(sel)) //nolint:errcheck // hash writes cannot fail
	return fmt.Sprintf("%08x", h.Sum32())
}

// compileSelector parses a `doc(...)` selector.
//
// A group, `h2, h3`, is accepted at the top level as it is inside `:has()`:
// the single-selector parser stopped at the comma and reported the rest as
// left over.
func compileSelector(sel string) (cascadia.Matcher, error) {
	sel, _ = FirstLine(sel)
	return cascadia.ParseGroup(standardSelector(sel))
}

// SubjectTags are the elements a selector can match, by name, or nil when
// it can match an element of any name: `section > h2, li p` is `h2` and
// `p`.
func SubjectTags(sel string) []string {
	sel, _ = FirstLine(sel)
	var tags []string
	for _, part := range splitOutside(sel, ',') {
		part = strings.TrimSpace(part)
		// The last compound: what follows the last combinator outside
		// brackets, parentheses and quotes.
		start, depth := 0, 0
		var quote rune
		for i, r := range part {
			switch {
			case quote != 0:
				if r == quote {
					quote = 0
				}
			case r == '"' || r == '\'':
				quote = r
			case r == '(' || r == '[':
				depth++
			case r == ')' || r == ']':
				depth--
			case depth == 0 && (r == ' ' || r == '>' || r == '+' || r == '~' || r == '\t' || r == '\n'):
				start = i + 1
			}
		}
		end := start
		for end < len(part) {
			c := part[end]
			if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || end > start && (c >= '0' && c <= '9' || c == '-') {
				end++
				continue
			}
			break
		}
		if end == start {
			// No name: a group it must be one of says as much.
			within := groupSubjects(part[start:])
			if within == nil {
				return nil
			}
			tags = append(tags, within...)
			continue
		}
		if end < len(part) && part[end] == '|' {
			return nil
		}
		tags = append(tags, strings.ToLower(part[start:end]))
	}
	return tags
}

// headingTags is what `:heading` matches, as a group.
const headingTags = "h1, h2, h3, h4, h5, h6"

// pseudoAt reports whether the pseudo-class name, `:heading`, is written at
// i in sel, and not a longer name that starts with it.
func pseudoAt(sel string, i int, name string) bool {
	if len(sel)-i < len(name) || !strings.EqualFold(sel[i:i+len(name)], name) {
		return false
	}
	if end := i + len(name); end < len(sel) {
		c := sel[end]
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '(')
	}
	return true
}

// groupSubjects is the elements a compound with no name can match, by
// name, when it opens with a group it must be one of: `:heading`, or
// `:is(h2, section > h3)`. nil is any element.
func groupSubjects(compound string) []string {
	if pseudoAt(compound, 0, ":heading") {
		return strings.Split(headingTags, ", ")
	}
	for _, name := range []string{":is(", ":where("} {
		if len(compound) < len(name) || !strings.EqualFold(compound[:len(name)], name) {
			continue
		}
		depth := 0
		var quote rune
		for i, r := range compound {
			switch {
			case quote != 0:
				if r == quote {
					quote = 0
				}
			case r == '"' || r == '\'':
				quote = r
			case r == '(' || r == '[':
				depth++
			case r == ')' || r == ']':
				if depth--; depth == 0 {
					return SubjectTags(compound[len(name):i])
				}
			}
		}
	}
	return nil
}

// FirstBlockAttr marks the block a page opens with, for `:first-block`.
const FirstBlockAttr = "data-vale-first-block"

// standardSelector spells the parts of Selectors Level 4 that cascadia does
// not parse in the parts it does.
//
// `:heading` is `:is(h1, h2, h3, h4, h5, h6)`, as Selectors Level 5 has it.
// `:first-block` is Vale's own: the block a page opens with, after any
// front matter. A heading is wrapped with what follows it into a section,
// and front matter is an element before the first block, so that the
// selectors it stands for are four.
// `:is(a, b)` and `:where(a, b)` match an element that matches any of the
// group, which is `:not(:not(a, b))` exactly; they differ only in
// specificity, which nothing here reads. The rewrite walks the selector
// rather than matching it, so a `:is(` inside a quoted string, as in
// `:contains(":is(")`, is left alone and the closing parenthesis it adds
// lands on the one that closes the pseudo-class.
func standardSelector(sel string) string {
	var out strings.Builder
	var quote rune
	var extra []int // the depth at which each added `:not(` closes
	depth := 0

	for i := 0; i < len(sel); {
		r := rune(sel[i])
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == ':':
			if pseudoAt(sel, i, ":heading") {
				// Selectors Level 5: a heading of any level.
				out.WriteString(":not(:not(" + headingTags + "))")
				i += len(":heading")
				goto next
			}
			if pseudoAt(sel, i, ":first-block") {
				// What the page opens with: marked in the tree, which is
				// where front matter and sections are known.
				out.WriteString("[" + FirstBlockAttr + "]")
				i += len(":first-block")
				goto next
			}
			for _, name := range []string{":is(", ":where("} {
				if len(sel)-i >= len(name) && strings.EqualFold(sel[i:i+len(name)], name) {
					out.WriteString(":not(:not(")
					depth++
					extra = append(extra, depth)
					i += len(name)
					goto next
				}
			}
		case r == '(':
			depth++
		case r == ')':
			if n := len(extra); n > 0 && extra[n-1] == depth {
				out.WriteByte(')')
				extra = extra[:n-1]
			}
			depth--
		}
		out.WriteByte(sel[i])
		i++
	next:
	}

	return nestRelative(out.String())
}

// nestRelative writes a relative selector of more than one step, inside
// `:has()`, as one step that has the rest: `:has(+ section > h2)` is
// `:has(+ section:has(> h2))`. The two say the same, and the parser's
// `:has()` asks its whole argument of the first element it reaches.
func nestRelative(sel string) string {
	const name = ":has("
	var out strings.Builder
	var quote rune
	for i := 0; i < len(sel); i++ {
		r := rune(sel[i])
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == ':' && len(sel)-i >= len(name) && strings.EqualFold(sel[i:i+len(name)], name):
			end := closingParen(sel, i+len(name))
			if end < 0 {
				break
			}
			var rels []string
			for _, rel := range splitOutside(sel[i+len(name):end], ',') {
				rels = append(rels, nestSteps(relativeSteps(nestRelative(strings.TrimSpace(rel)))))
			}
			out.WriteString(name + strings.Join(rels, ", ") + ")")
			i = end
			continue
		}
		out.WriteByte(sel[i])
	}
	return out.String()
}

// closingParen is where the parenthesis open before from closes, or -1.
func closingParen(sel string, from int) int {
	depth := 1
	var quote rune
	for i := from; i < len(sel); i++ {
		r := rune(sel[i])
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == '(':
			depth++
		case r == ')':
			if depth--; depth == 0 {
				return i
			}
		}
	}
	return -1
}

// A relativeStep is one compound of a relative selector and the combinator
// before it: 0 for none, a space for a descendant.
type relativeStep struct {
	combinator byte
	compound   string
}

// relativeSteps divides a relative selector at its combinators.
func relativeSteps(rel string) []relativeStep {
	var steps []relativeStep
	var quote rune
	var pending byte
	depth, start := 0, 0
	flush := func(end int) {
		if compound := strings.TrimSpace(rel[start:end]); compound != "" {
			steps = append(steps, relativeStep{pending, compound})
			pending = 0
		}
	}
	for i := 0; i < len(rel); i++ {
		r := rune(rel[i])
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == '(' || r == '[':
			depth++
		case r == ')' || r == ']':
			depth--
		case depth == 0 && (r == '>' || r == '+' || r == '~'):
			flush(i)
			pending, start = rel[i], i+1
		case depth == 0 && (r == ' ' || r == '\t' || r == '\n'):
			flush(i)
			if pending == 0 && len(steps) > 0 {
				pending = ' '
			}
			start = i + 1
		}
	}
	flush(len(rel))
	return steps
}

// nestSteps writes steps as the first one, which has the rest. A selector
// that opens with no combinator is left as it is: a descendant is asked
// for as a whole.
func nestSteps(steps []relativeStep) string {
	if len(steps) == 0 {
		return ""
	}
	var out strings.Builder
	write := func(step relativeStep) {
		if step.combinator != 0 && step.combinator != ' ' {
			out.WriteString(string(step.combinator) + " ")
		}
		out.WriteString(step.compound)
	}
	if first := steps[0].combinator; first == 0 || first == ' ' {
		for i, step := range steps {
			if i > 0 {
				out.WriteByte(' ')
			}
			write(step)
		}
		return out.String()
	}
	for i, step := range steps {
		if i > 0 {
			out.WriteString(":has(")
		}
		write(step)
	}
	out.WriteString(strings.Repeat(")", len(steps)-1))
	return out.String()
}

// DocSelectors returns the selectors named by `doc(...)` terms in a scope,
// each under its id.
func DocSelectors(scope string) map[string]string {
	found := map[string]string{}
	for _, part := range splitOutside(scope, '&') {
		term := strings.TrimPrefix(strings.TrimSpace(part), "~")
		if sel, ok := docSelection(term); ok {
			found[docID(sel)] = sel
		}
	}
	return found
}

// splitOutside splits s on sep, leaving alone any sep inside parentheses or
// quotes -- the `&`, `.` and `~` a selector may contain are its own.
func splitOutside(s string, sep rune) []string {
	var parts []string
	var quote rune
	depth, start := 0, 0

	for i, r := range s {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			}
		case r == '"' || r == '\'':
			quote = r
		case r == '(':
			depth++
		case r == ')':
			if depth > 0 {
				depth--
			}
		case r == sep && depth == 0:
			parts = append(parts, s[start:i])
			start = i + 1
		}
	}
	return append(parts, s[start:])
}

// expandScopes replaces each named scope in a rule's `scope` with the
// expression it names. A `scope` is a string or a list, and comes back as a
// list either way; nil stays nil, since an unset scope has a default of its
// own that depends on the check.
func expandScopes(value interface{}, names map[string]string) ([]string, error) {
	var declared []string
	switch v := value.(type) {
	case nil:
		return nil, nil
	case string:
		declared = []string{v}
	case []string:
		declared = v
	case []interface{}:
		for _, item := range v {
			declared = append(declared, fmt.Sprint(item))
		}
	default:
		return nil, fmt.Errorf("'%v' is not a scope", value)
	}

	expanded := make([]string, 0, len(declared))
	for _, scope := range declared {
		parts := splitOutside(scope, '&')
		for i, part := range parts {
			term := strings.TrimSpace(part)
			negated := strings.HasPrefix(term, "~")
			name := strings.TrimPrefix(term, "~")

			parts[i] = term
			expr, ok := names[name]
			if !ok {
				continue
			}
			if len(splitOutside(expr, '&')) > 1 {
				if negated {
					return nil, fmt.Errorf(
						"'~%s' negates a chain, '%s', which has no opposite", name, expr)
				}
				// A chain joins the rule's own terms: its `doc(...)` no longer
				// stands alone, which is what a chain asks for anyway.
				parts[i] = expr
				continue
			}
			if negated {
				expr = "~" + expr
			}
			parts[i] = expr
		}
		expanded = append(expanded, strings.Join(parts, " & "))
	}

	return expanded, nil
}

// firstLine is CSS's pseudo-element for the first line an element is
// written on.
const firstLine = "::first-line"

// FirstLine splits a selector whose every part ends in `::first-line` into
// the selector and true. The selection is then where each element matched
// opens, not everything inside it: `raw & doc(table + *::first-line)` is
// the one block written straight after a table, where `table + *` is that
// block and whatever it holds.
func FirstLine(sel string) (string, bool) {
	parts := splitOutside(sel, ',')
	for i, part := range parts {
		part = strings.TrimSpace(part)
		if !strings.HasSuffix(part, firstLine) {
			return sel, false
		}
		parts[i] = strings.TrimSuffix(part, firstLine)
	}
	return strings.Join(parts, ", "), true
}
