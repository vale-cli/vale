package lint

import (
	"bytes"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// defaultSkipTags are tags that we don't want to lint.
var defaultSkipTags = []string{"script", "style", "pre", "noscript", "iframe"}

// defaultSkipClasses are classes that we don't want to lint:
//   - `problematic` is added by rst2html to processing errors which, in our
//     case, could be things like file-insertion URLs.
//   - `pre` is added by rst2html to code spans.
var defaultSkipClasses = []string{"problematic", "pre", "code"}

// formatSkipClasses are what a converter writes that is no prose: display
// math, and the labels, numbers and front matter it sets out.
var formatSkipClasses = map[string][]string{
	".adoc": {"stemblock"},
	".rst":  {"formula", "admonition-title", "docinfo", "footnote-reference"},
	".md":   mdNoteMarks, ".mdx": mdNoteMarks, ".myst": mdNoteMarks, ".mdoc": mdNoteMarks, ".qmd": mdNoteMarks,
}

// mdNoteMarks are the number and the arrow a Markdown footnote is given.
var mdNoteMarks = []string{"footnote-ref", "footnote-backref"}
var inlineTags = []string{
	"b", "big", "i", "small", "abbr", "acronym", "cite", "dfn", "em", "kbd",
	"strong", "a", "br", "img", "span", "sub", "sup", "code", "tt", "del", "q",
	"samp", "var"}

// voidTags never carry content, so they are never "open" as containers.
var voidTags = []string{
	"area", "base", "br", "col", "embed", "hr", "img", "input", "link",
	"meta", "source", "track", "wbr"}

// inlineToScope names the inline elements that can be scoped on their own.
//
// These are siblings of `text`, not children of it: a scope of `text` is
// matched by containment, so `text.link` would be matched by every ordinary
// rule and the whole style would run a second time over each link. That
// doubling is why the previous attempt at this was removed. As `link`, only a
// rule that asks for one does any work.
var inlineToScope = map[string]string{
	"a":      "link",
	"strong": "strong",
	"b":      "strong",
	"em":     "emphasis",
	"i":      "emphasis",
	"code":   "code",
	"tt":     "code",
	"q":      "quote",
}

var tagToScope = map[string]string{
	"th":         "text.table.header",
	"td":         "text.table.cell",
	"caption":    "text.table.caption",
	"li":         "text.list",
	"blockquote": "text.blockquote",
	"figcaption": "text.figure.caption",
}

func (l *Linter) lintHTMLTokens(f *core.File, raw []byte, offset int) error { //nolint:unparam
	var class, parentClass, attr string
	var inBlock, inline, skip, skipClass bool
	// held is the skipped inline element the walk is inside, and how many
	// of its tag are open.
	var held struct {
		tag  string
		open int
	}
	// closedInline records that the previous token closed an inline element.
	// Only then does the next text node's leading whitespace faithfully
	// reflect the source, since `walk` trims it away before we see it.
	var closedInline bool
	// trailing is the whitespace that ended the block's last text node, as
	// the source had it before `walk` trimmed it: what separated that text
	// from an inline element opening after it.
	var trailing string
	// padComment is that whitespace when a comment followed the text: the
	// comment is masked out, so the next text is separated as the source
	// separated the comment.
	var padComment string

	buf := bytes.NewBufferString("")

	// The user's tags and classes to ignore, built per file: files are
	// linted concurrently, and the defaults are shared.
	skipTags := defaultSkipTags
	if len(l.Manager.Config.SkippedScopes) > 0 {
		skipTags = l.Manager.Config.SkippedScopes
	}
	skipClasses := append(slices.Clip(defaultSkipClasses), formatSkipClasses[f.NormedExt]...)
	skipClasses = append(skipClasses, l.Manager.Config.IgnoredClasses...)

	skipped := []string{"tt", "code", "kbd", "samp"}
	if len(l.Manager.Config.IgnoredScopes) > 0 {
		skipped = l.Manager.Config.IgnoredScopes
	}

	// Inline elements the style actually asks about; nothing is captured for
	// the rest, so a style that scopes none of them pays nothing at all.
	wanted := map[string]string{}
	for tag, scope := range inlineToScope {
		if l.Manager.HasScope(scope) {
			wanted[tag] = scope
		}
	}
	var open []inlineCapture
	// linkAt is where, in the buffer, each link still open began.
	var linkAt []int

	// authored is false inside an element whose text the converter made up.
	authored := true

	// A rule that names `quote` needs the quotations marked up, which no
	// format but HTML does on its own.
	quotes := l.Manager.HasScope("quote")
	// tree is raw parsed, when marking the selections had it parsed.
	var tree *html.Node
	// A rule may read what a page's blocks hold, `raw & code`, and name no
	// selection of them: the blocks are placed from the tree all the same.
	blocks := l.Manager.HasScope(check.RawBlock)
	if sels := l.Manager.Selections(); len(sels) > 0 || quotes || blocks {
		doc, err := markSelectionsTree(raw, sels, quotes, blocks)
		if err != nil {
			return core.NewDocumentError(f.Path, err)
		}
		tree = doc
	}

	// promoted counts, by name, the open elements read as inline because
	// they opened inside one: an element inside a link or an emphasis is
	// phrasing content whatever it is called. Read as a block, an unknown
	// `<foo>` in a link's text flushed the paragraph mid-link, and the
	// link's capture then reached past the emptied buffer. See #1210.
	promoted := map[string]int{}

	// Read now: the walk masks the lines as it goes.
	var written *placed
	if tree != nil && l.runsScoped(f, check.RawBlock) {
		written = placeBlocks(f, tree)
		if written != nil && l.Manager.HasScope(check.PageBlocks) {
			f.Placed = written.summary(f.NormedExt)
		}
		if written != nil && l.Manager.HasScope(check.PageSkipped) {
			f.Commented, f.FrontMatter = written.comments(f.NormedExt), written.frontMatterRange()
			f.Directives = written.directives(f.NormedExt)
		}
	}
	meta := l.readMeta(f, raw, tree, written)

	var walker *walker
	if tree != nil {
		walker = newTreeWalker(f, tree, offset)
	} else {
		walker = newWalker(f, raw, offset)
	}
	walker.ignore = skipClasses
	// Nothing reads the prose: it is walked for its comments and its
	// counts, and not found in the source. The content is the lines with
	// some of them masked, a label or a fence's language, so a place in
	// one is the same place in the other.
	walker.lean = written != nil && markdownExts[f.NormedExt] && f.RealExt != ".mdx" &&
		len(written.src) == len(f.Content) && l.proseUnread(f)
	lean := walker.lean
	for {
		tokt, tok, txt := walker.walk()

		isInline := core.StringInSlice(txt, inlineTags)
		switch {
		case tokt == html.StartTagToken && !isInline && !core.StringInSlice(txt, voidTags) &&
			walker.inlineOpen > 0:
			promoted[txt]++
			isInline = true
		case tokt == html.EndTagToken && !isInline && promoted[txt] > 0:
			promoted[txt]--
			isInline = true
		}

		walker.addCls(txt, tokt == html.StartTagToken)
		closed := walker.canClose()

		class = getAttribute(tok, "class")
		skipClass = checkClasses(class, skipClasses)

		// A skipped inline element is skipped to its own end tag, and not
		// to the first tag inside it: `<code>a<br />b</code>` (#1258).
		isTag := tokt == html.StartTagToken || tokt == html.EndTagToken
		switch {
		case !isTag || core.StringInSlice(txt, voidTags):
		case !isInline:
			held.tag, held.open = "", 0
		case tokt == html.StartTagToken && held.tag == "":
			if skipClass || core.StringInSlice(txt, skipped) || core.StringInSlice(txt, skipTags) {
				held.tag, held.open = txt, 1
			}
		case txt == held.tag && tokt == html.StartTagToken:
			held.open++
		case txt == held.tag:
			if held.open--; held.open == 0 {
				held.tag = ""
			}
		}

		if tokt == html.StartTagToken && !isInline &&
			!core.StringInSlice(txt, voidTags) {
			walker.enclose(txt, class, getAttribute(tok, markAttr))
		} else if tokt == html.EndTagToken && !isInline {
			walker.unclose(txt)
		}

		// A footnote's number and its way back are the converter's words,
		// not the page's, so they are never looked for in the source.
		if txt == "a" {
			authored = tokt != html.StartTagToken ||
				!strings.Contains(class, "footnote-ref") && !strings.Contains(class, "footnote-backref")
		}

		blockSkip := skipClass && !isInline
		if tokt == html.ErrorToken { //nolint:gocritic
			// Text with no element around it -- a fragment that is a bare
			// paragraph, as a Javadoc description is -- is flushed by the
			// end of the input, since no closing tag will.
			if content := buf.String(); strings.TrimSpace(content) != "" {
				if err := l.lintScope(f, walker, content); err != nil {
					return err
				}
			}
			break
		} else if tokt == html.StartTagToken && !isInline &&
			(core.StringInSlice(txt, skipTags) || blockSkip) {
			walker.setCls(txt, blockSkip)
			inBlock = true
			// Counted by its tag: a `div` or `p` a class skips is the
			// converter's, and display math is no code block.
			if core.StringInSlice(txt, skipTags) && !checkClasses(class, uncounted) {
				f.Metrics[txt]++
				walker.count(txt)
			}
		} else if inBlock && (closed || tokt == html.EndTagToken &&
			!isInline && core.StringInSlice(txt, skipTags)) {
			// Only a block's own end tag closes it: the `<code>` inside a
			// `<pre>` must not, when both are skipped (#1198).
			inBlock = false
			if closed {
				walker.close()
			}
		} else if tokt == html.StartTagToken {
			// Text buffered before a block-level child belongs to the
			// enclosing element: a tight list item's own text, when a nested
			// list opens inside it. Lint it now, under the parent's scope;
			// left in the buffer it fuses with the child's first item, an
			// end-anchored rule sees the child's ending, and the parent item
			// never reaches `list`-scoped rules on its own. See #791.
			if !isInline && !core.StringInSlice(txt, voidTags) &&
				strings.TrimSpace(buf.String()) != "" {
				if err := l.lintScope(f, walker, buf.String()); err != nil {
					return err
				}
				walker.reset()
				buf.Reset()
			}
			if !isInline {
				// After the text before it is placed, which was written
				// before it.
				walker.anchor(getAttribute(tok, lineAttr))
				walker.anchorAt(getAttribute(tok, posAttr))
			}
			if (txt == "em" || txt == "b") && walker.lastTag() == "code" {
				// FIXME: See https://github.com/errata-ai/vale/issues/421
				txt = "code"
			}
			// A void element mid-sentence, `<source>` or `<wbr>`, separates
			// the words around it as an inline one does; without this the
			// text on either side fused, `The <source> is` as `Theis`.
			inline = isInline || core.StringInSlice(txt, voidTags)
			// An inline element named in SkippedScopes is masked like an
			// ignored one, rather than dropped: `where <code>x</code> is`
			// must not read as `where is` (#1173), nor `in <code/> for` as
			// `infor` (#1052).
			skip = core.StringInSlice(txt, skipped) || core.StringInSlice(txt, skipTags)
			closedInline = false
			padComment = ""
			if scope, ok := wanted[txt]; ok {
				// A skipped element's text is masked out of the block, so its
				// capture has to read the text as it arrived instead.
				open = append(open, inlineCapture{tag: txt, scope: scope, masked: skip, begin: buf.Len(), marks: getAttribute(tok, markAttr)})
			}
			// A link is remembered by where it opens, and an image is a gap
			// at once: neither may put a word between its neighbors.
			switch {
			case txt == "img":
				walker.gaps = append(walker.gaps, buf.Len())
			case txt == "a" && getAttribute(tok, "href") != "":
				linkAt = append(linkAt, buf.Len())
			case txt == "a":
				linkAt = append(linkAt, -1)
			}
			walker.addTag(txt, class, getAttribute(tok, markAttr))
			// A void element has no end tag, so it leaves the history at once.
			// Left there, a hard line break, `<br>`, reads as an open inline
			// element. A nested list after it then joins the list item above,
			// and an enclosing `</em>` cannot pop its own tag (#1225).
			if core.StringInSlice(txt, voidTags) {
				walker.popTag(txt)
			}
		} else if tokt == html.EndTagToken && isInline {
			if n := len(linkAt); txt == "a" && n > 0 {
				// A link that wrote nothing: `<<id>>`, whose text is made up.
				if at := linkAt[n-1]; at >= 0 && at <= buf.Len() && strings.TrimSpace(buf.String()[at:]) == "" {
					walker.gaps = append(walker.gaps, buf.Len())
				}
				linkAt = linkAt[:n-1]
			}
			walker.popTag(txt)
			walker.activeTag = ""
			closedInline = true
			padComment = ""
			if n := len(open); n > 0 && open[n-1].tag == txt {
				done := open[n-1]
				open = open[:n-1]
				if body := strings.TrimSpace(done.text); body != "" {
					if done.masked && !strings.Contains(done.text, "\n") {
						// Code is read as written, the space inside its marks
						// included: ` x` is not `x`.
						body = done.text
					}
					// The run in the buffer, less the padding clean added
					// around the element's text.
					written := buf.String()[done.begin:]
					begin := done.begin + (len(written) - len(strings.TrimLeft(written, " \n")))
					walker.inline = append(walker.inline, inlineCapture{
						tag: done.tag, scope: done.scope, masked: done.masked, marks: done.marks,
						text: body, begin: begin, end: done.begin + len(strings.TrimRight(written, " \n"))})
				}
			}
		} else if tokt == html.SelfClosingTagToken && isInline {
			// `<br/>` separates the words around it just as `<br>` does, but
			// arrives as its own token type and matched no branch at all --
			// so `sentence.<br/><br/>This` fused into `sentence.This`.
			inline = true
			closedInline = false
		} else if tokt == html.CommentToken {
			// A comment, like a closed inline element, is a source-faithful
			// boundary: trust the next text's own whitespace (#882). Inside a
			// still-open inline element the opening tag remains the boundary,
			// so leave the state alone and keep its padding (#1052).
			if !inline {
				closedInline = true
				padComment = trailing
			}
			// Found before `update` masks it out of the context.
			if lean {
				f.UpdateCommentsAt(txt, walker.commentWritten(txt, written))
			} else {
				f.UpdateCommentsAt(txt, walker.commentAt(txt))
				walker.update(txt, tokt)
			}
		} else if tokt == html.TextToken {
			skip = skip || shouldBeSkipped(walker.tagHistory, f.NormedExt)
			// NOTE: We used to create a "temporary" context here to support
			// nested scopes, such as 'link', that are linted twice: once as
			// their own scope and once as part of the overall paragraph.
			//
			// (See issue #105 for more info.)
			//
			// We no longer support this because the performance (+memory)
			// overhead is too high. Instead, we recommend that users use
			// `scope: raw` and target the actual markup they want to lint.
			//
			// Styles should still be able to support rules that require this
			// (such as disallowing 'here' links) by using format-specific
			// scopes (e.g., `text.md`).
			if !lean {
				walker.append(txt)
			}
			// Text inside an active `vale off` region is excluded from the
			// block entirely. The whole paragraph is linted at once (on the
			// closing tag), by which point the `off` toggle has flipped back,
			// so gating shouldRun isn't enough to suppress inline `vale off`
			// ... `vale on` spans -- e.g. `*Note*: <!-- vale off -->TODO<!--
			// vale on -->`. See #1001.
			if !inBlock && !f.Comments["off"] && txt != "" {
				skipClass = checkClasses(parentClass, skipClasses) || held.tag != ""
				if walker.isNestedList() && !inline {
					txt = " " + txt
				}
				// Once an inline element closes, the next token's leading
				// whitespace is exactly what the source had, so trust it
				// rather than inferring one: `<code>X</code>s` must not gain a
				// space (#1111) and `<strong>x</strong> :` must not lose one
				// (#1119). A line break stays a line break, as it does in
				// plain text, so `[x](u)\n,` isn't read as `x ,` (#1174).
				sep := leadingSpace(tok.Data)
				if closedInline && sep == "" {
					sep = padComment
				}
				padComment = ""
				// Kept before `clean`, which empties the text of a skipped
				// element: inline code never reaches the block, so a capture of
				// it has nothing else to read.
				raw := txt
				address := attr == raw && strings.ContainsAny(raw, ":/.@#")
				// A run of spaces before the markup pads it as written.
				pad := " "
				if len(trailing) > 1 {
					pad = trailing
				}
				txt, skip = clean(txt, attr, skip || skipClass, inline, sep, pad, closedInline)
				closedInline = false
				// `clean` prefixes inline content with a space so it doesn't
				// fuse with the preceding text. When that content directly
				// follows a tight boundary -- an opening bracket (a link in
				// parentheses, `([HNSW](...))`, #1056) or a dash
				// (`Triggers—**Article**`, #1029) -- the space is spurious and
				// produces false positives like ` —` / `( ACRONYM)`. Unless
				// the source put whitespace there: `Text — **bold**` keeps
				// its space, or a rule asking for one reports `—b` (#1177).
				if strings.HasPrefix(txt, " ") && trailing == "" && endsWithTightBoundary(buf) {
					txt = txt[1:]
				}
				// A non-breaking space before the markup already separates
				// the two, so the padding would double it (#1197).
				if strings.HasPrefix(txt, " ") && endsWithUnicodeSpace(buf) {
					txt = txt[1:]
				}
				// Record where this run came from before it loses its identity
				// in the block. It places inline fragments, and it places a
				// match in a block that inline markup has made unfindable in
				// the source -- `has <b>has</b>` arrives as `has has`, which is
				// nowhere in the file. See #502.
				//
				// Only a run that survived extraction unchanged can be mapped;
				// `clean` may have prefixed a separator, which belongs to the
				// block and not to the source.
				body := strings.TrimLeft(txt, " \n")
				if body == raw && authored && !lean {
					walker.mapRun(buf.Len()+(len(txt)-len(body)), raw)
				}
				if gap := len(txt) - len(body); gap > 0 && authored && !lean && txt[:gap] == strings.Repeat(" ", gap) {
					walker.mapGap(buf.Len(), gap)
				}
				buf.WriteString(txt)
				// Feed the same text to any inline element still open, so a
				// captured fragment matches what the block itself holds --
				// except where the block holds nothing, and the text as it was
				// read is all there is.
				for j := range open {
					// A link whose text is its address is masked in the block,
					// so its capture reads the address as written, like code.
					if address && open[j].text == "" {
						open[j].masked = true
					}
					if open[j].masked {
						// As the page has it: the walker trims what it reads.
						open[j].text += html.UnescapeString(tok.Data)
					} else {
						open[j].text += txt
					}
				}
			}
			if !inBlock && !f.Comments["off"] {
				// A whitespace-only node counts: `<b>x</b> <i>y</i>` puts a
				// space between its elements.
				trailing = trailingSpace(tok.Data)
			}
		}

		if tokt == html.EndTagToken && !isInline {
			content := buf.String()
			if strings.TrimSpace(content) != "" {
				err := l.lintScope(f, walker, content)
				if err != nil {
					return err
				}
			}
			walker.reset()
			buf.Reset()

			// After the flush: the element's own text belongs to it.
			if agg := walker.closeSelection(); agg != nil {
				if err := l.lintSelection(f, agg); err != nil {
					return err
				}
			}
		}

		attr = getAttribute(tok, "href")
		parentClass = getAttribute(tok, "class")

		// An attribute's text belongs to the element that holds it: inside
		// an ignored class, an image's alt text is skipped with the block.
		if !lean && !skipClass && !walker.inIgnored() {
			if err := l.lintTags(f, walker, tok); err != nil {
				return err
			}
		}

		walker.replaceToks(tok)
	}

	// These are linted after the walk, so a comment's region decides what
	// is reported, not the switches the page's last comment left.
	restore := f.SuspendComments()
	late := l.lintMarkup(f, written)
	if late == nil {
		late = l.lintMeta(f, meta)
	}
	restore()
	if late != nil {
		return late
	}

	if sels := l.Manager.Selections(); len(sels) > 0 {
		if err := l.lintAbsent(f, sels, walker.seen); err != nil {
			return err
		}
	}

	return l.lintSizedScopes(f)
}

func (l *Linter) lintScope(f *core.File, state *walker, txt string) error {
	// A `data` element holds a document's machine-readable content -- an
	// anchor name, a file name, an identifier -- which is in the document
	// without being prose.
	//
	// Like `link` and `code`, `meta` is a sibling of `text` rather than a
	// child of it, so an ordinary rule passes over it and only a rule that
	// asks for `meta` does any work. That is the whole point: the name is
	// reachable for a rule about naming, and invisible to a style about
	// writing. It is not segmented either -- an identifier has no sentences.
	if core.StringInSlice("data", state.tagHistory) {
		f.Metrics["meta"]++
		state.count("meta")
		// Known to a rule that asks through `in`, as lintMeta's values are.
		if f.Scoped == nil {
			f.Scoped = map[string][]string{}
		}
		for _, class := range state.classes() {
			f.Scoped["meta.class."+class] = append(f.Scoped["meta.class."+class], strings.TrimSpace(txt))
		}

		b := state.block(txt, withClasses("meta", state)+metaScope(f)+f.RealExt, 0)
		return l.lintBlock(f, b, state.lines, 0, false)
	}

	for _, tag := range state.scopeTags() {
		scope, match := tagToScope[tag]
		if (match && !core.StringInSlice(tag, inlineTags)) || heading.MatchString(tag) {
			// A table's cells are words a reader reads, as an item's are.
			summarized := scope == "text.blockquote" || scope == "text.list" || strings.HasPrefix(scope, "text.table")

			if !match {
				scope = "text.heading." + tag
			}
			metric := strings.TrimPrefix(scope, "text.")
			f.Metrics[metric]++
			if state.lean {
				return nil
			}

			shift := len(txt)
			txt = strings.TrimLeft(txt, " ")
			shift -= len(txt)

			b := state.block(txt, withClasses(scope, state)+f.MetaScope+f.RealExt, shift)
			if summarized {
				summarize(f, strings.Repeat(" ", shift)+txt, b, shift)
			}
			b.Inline = inlineRuns(state.inline, b.Text, shift)
			state.gather(txt, b.Line, b.Offset, metric)

			// Prose, not just a block: a list item or a heading is made of
			// sentences the same way a paragraph is, and only this path segments
			// them. Sending these straight to lintBlock left `sentence.*` blocks
			// existing for paragraphs alone, so any rule scoped to a sentence --
			// which is every `sequence` rule, and so every rule that can reach
			// part-of-speech data -- silently skipped the list items, headings
			// and table cells where much of a document's prose lives.
			//
			// The same text in a `.txt` file already went through here, which is
			// why renaming a file changed what matched. See #1124.
			//
			// This costs nothing when it is not needed: segmenting, splitting and
			// tagging are each switched on only if some rule asks for that scope,
			// and with all three off this reduces to the lintBlock call it
			// replaced.
			//
			// Prose, but not paragraphs: a rule scoped to `paragraph` must not
			// reach a heading or a table cell. See #1132.
			if err := l.lintProse(f, b, state.lines, false); err != nil {
				return err
			}
			return l.lintInline(f, state, b, state.lines, shift)
		}
	}

	// Counted here, and not from the summary: quotes and list items share the
	// summary so that readability metrics see all of a document's prose, but
	// `paragraphs` means what the `paragraph` scope reaches -- this branch.
	// One that holds only what was masked, code or math, is none.
	if strings.Trim(txt, "* \n\t") != "" {
		f.Metrics["paragraphs"]++
	}
	if state.lean {
		return nil
	}

	// The space `clean` puts before inline content that opens the paragraph
	// is not in the source; left on, it places the block wherever the text
	// next follows a space. See #1186.
	shift := len(txt)
	txt = strings.TrimLeft(txt, " ")
	shift -= len(txt)

	b := state.block(txt, withClasses("text", state)+f.MetaScope+f.RealExt, shift)
	summarize(f, strings.Repeat(" ", shift)+txt, b, shift)
	b.Inline = inlineRuns(state.inline, b.Text, shift)
	state.gather(txt, b.Line, b.Offset, "paragraphs")
	if err := l.lintProse(f, b, state.lines, true); err != nil {
		return err
	}
	return l.lintInline(f, state, b, state.lines, shift)
}

// summarize adds a block's text to the file's summary, recording where in
// the source each part of it sits. txt is what the summary receives and blk
// the block made from it, whose text begins shift bytes in.
func summarize(f *core.File, txt string, blk nlp.Block, shift int) {
	at := f.Summary.Len() + shift
	f.Summary.WriteString(txt + "\n\n")

	if blk.Offset >= 0 {
		f.SummaryRuns = append(f.SummaryRuns,
			nlp.Run{At: at, Src: blk.Offset, N: len(blk.Text)})
		return
	}
	for _, r := range blk.Runs {
		f.SummaryRuns = append(f.SummaryRuns,
			nlp.Run{At: at + r.At, Src: r.Src, N: r.N})
	}
}

// lintInline lints the inline elements captured inside blk -- link text, bold
// and so on -- as scopes of their own.
//
// Their position comes from the block rather than from the walker's cursor,
// which the block has already consumed: an inline fragment sits inside the text
// that was just placed, so its offset is the block's plus its index within it.
func (l *Linter) lintInline(f *core.File, state *walker, blk nlp.Block, lines, shift int) error {
	// Captures arrive in document order, so each search starts where the last
	// one ended. Two links with the same text are two alerts; searching from
	// the start each time would place both on the first and lose one.
	//
	// Two cursors, because the two kinds are found in different strings: an
	// ordinary fragment is part of the block and is translated to the source
	// through the runs recorded as it was read, while a masked one -- inline
	// code, written out of the block -- was never in the block to translate.
	within, source := 0, 0

	// Code is looked for from the line the block's own text starts on, not
	// from the top of the file, where a span of `# ` is the page's title.
	first := -1
	for _, run := range state.spans {
		if first < 0 || run.Src < first {
			first = run.Src
		}
	}
	if first > 0 && first <= len(blk.Context) {
		source = strings.LastIndexByte(blk.Context[:first], '\n') + 1
	}

	for _, capture := range state.inline {
		var at int
		if capture.masked {
			at, source = seek(blk.Context, capture.text, source)
		} else {
			// Where the element was written into the block as it was read
			// is where it is; its text may also be in the block before it,
			// as plain words, and a search from the last element would take
			// those.
			begin, end := capture.begin-shift, capture.end-shift
			if begin >= within && end <= len(blk.Text) && blk.Text[begin:end] == capture.text {
				at, within = begin, end
			} else {
				at, within = seek(blk.Text, capture.text, within)
			}
			if at >= 0 {
				at = state.sourceOffset(at + shift)
			}
		}

		// The selections the element itself matched narrow its scope, so
		// `link & doc(a[href$=".html"])` is those links and no others.
		scope := capture.scope
		if ids := strings.Fields(capture.marks); len(ids) > 0 {
			scope += ".in." + strings.Join(ids, ".in.")
		}

		b := nlp.NewLinedBlock(
			blk.Context, capture.text, scope+f.MetaScope+f.RealExt, blk.Line)
		b.Offset = at

		// Without an offset the match has to be located by searching, which is
		// what `lookup` asks for.
		if err := l.lintBlock(f, b, lines, 0, at < 0); err != nil {
			return err
		}
	}

	return nil
}

// inlineRuns places each inline element captured in the block within its
// text, shift being what was trimmed from the buffer's front. A masked
// element's text is not in the block to place.
func inlineRuns(caps []inlineCapture, text string, shift int) []nlp.Inline {
	var runs []nlp.Inline
	for _, capture := range caps {
		if capture.masked || capture.text == "" {
			continue
		}
		begin, end := capture.begin-shift, capture.end-shift
		if begin < 0 || end > len(text) || text[begin:end] != capture.text {
			continue
		}
		runs = append(runs, nlp.Inline{Scope: capture.scope, Begin: begin, End: end})
	}
	return runs
}

// seek finds text in s at or after from, returning where it begins and where
// the next search should start. A miss leaves the cursor where it was, so one
// fragment that cannot be placed does not displace the rest.
func seek(s, text string, from int) (int, int) {
	if from < 0 || from > len(s) {
		return -1, from
	}
	i := strings.Index(s[from:], text)
	if i < 0 {
		return -1, from
	}
	at := from + i
	return at, at + len(text)
}

// withClasses adds the classes enclosing a block to its scope, so that markup
// carrying no distinct tag can still be selected. An AsciiDoc block title is a
// `<div class="title">`, indistinguishable from body text by tag alone, and
// becomes `text.class.title` here. See #642.
// metaScope is the context a fragment carries, with the `text` it opens with
// taken off.
//
// MetaScope is appended to every block's scope, and a comment's is
// `text.comment.line`. A selector matches on the set of sections a scope has,
// so appending that to `meta` puts `text` back and an ordinary rule matches
// the content `meta` exists to hold apart -- the same QDoc comment lints
// differently in a `.qdoc` file, where there is no MetaScope, than in the C++
// source it was written in. See #784.
func metaScope(f *core.File) string {
	return strings.TrimPrefix(f.MetaScope, ".text")
}

func withClasses(scope string, state *walker) string {
	if classes := state.classes(); len(classes) > 0 {
		scope += ".class." + strings.Join(classes, ".class.")
	}
	if ids := state.selections(); len(ids) > 0 {
		scope += ".in." + strings.Join(ids, ".in.")
	}
	return scope
}

func (l *Linter) lintSizedScopes(f *core.File) error {
	f.ResetComments()

	// A fragment is one comment of a file, and its summary is the file's:
	// linted once, when every comment has been read (see lintCode). Doing it
	// here lowercased the whole summary so far for every comment, which is
	// quadratic in the file.
	if f.Format == "fragment" {
		return nil
	}
	return l.lintSummary(f)
}

// lintSummary runs the rules scoped to `summary` over what the file's
// blocks added up to, and nothing at all when no rule asks for it.
func (l *Linter) lintSummary(f *core.File) error {
	if !l.runsScoped(f, "summary") {
		return nil
	}

	summary := nlp.NewLinedBlock(f.Content, f.Summary.String(),
		"summary"+f.RealExt, 0)
	summary.Runs = f.SummaryRuns
	summary.Metrics = f.Metrics

	for _, blk := range []nlp.Block{summary} {
		err := l.lintBlock(f, blk, len(f.Lines), 0, true)
		if err != nil {
			return err
		}
	}

	return nil
}

func (l *Linter) lintTags(f *core.File, state *walker, tok html.Token) error {
	ignored := core.StringInSlice("alt", l.Manager.Config.SkippedScopes)
	if tok.Data == "img" {
		src := getAttribute(tok, "src")
		for _, a := range tok.Attr {
			// Alt text that is the file's name was made up by the converter,
			// not written: Org and reST give an image with none its source.
			if a.Key == "alt" && !ignored && (src == "" || a.Val != src && a.Val != path.Base(src)) {
				err := l.lintBlock(
					f,
					state.block(a.Val, "text.attr."+a.Key, 0), state.lines, 0, false)
				if err != nil {
					return err
				}
			}
		}
	}

	// A page's description is prose the page shows nowhere: what a search
	// result or a link preview says about it.
	skipped := core.StringInSlice("description", l.Manager.Config.SkippedScopes)
	if tok.Data == "meta" && !skipped && isDescription(tok) {
		if content := getAttribute(tok, "content"); content != "" {
			return l.lintBlock(
				f, state.block(content, "text.attr.description", 0), state.lines, 0, false)
		}
	}
	return nil
}

// isDescription reports whether a `meta` element carries the page's
// description, by name or as an Open Graph property.
func isDescription(tok html.Token) bool {
	return getAttribute(tok, "name") == "description" ||
		getAttribute(tok, "property") == "og:description"
}

func checkClasses(attr string, ignore []string) bool {
	for _, class := range strings.Split(attr, " ") {
		if core.StringInSlice(class, ignore) {
			return true
		}
	}
	return false
}

// uncounted are the classes of a skipped block that is no code block.
var uncounted = []string{"math", "uncounted"}

// HACK: We need to look for inserted `spans` within `tt` tags.
//
// See https://github.com/errata-ai/vale/v2/issues/140.
func shouldBeSkipped(tagHistory []string, ext string) bool {
	if ext == ".rst" {
		// Text inside a `tt`, directly or through the `pre` spans Docutils
		// wraps its words in. A closed inline tag is popped from the
		// history, so the nearest enclosing tag is the one to judge by.
		for i := len(tagHistory) - 1; i >= 0; i-- {
			if tagHistory[i] == "span" {
				continue
			}
			return tagHistory[i] == "tt"
		}
	}
	return false
}

// endsWithTightBoundary reports whether the buffer ends with a character that
// binds tightly to what follows -- an opening bracket or a dash -- so inline
// content placed after it shouldn't be padded with a leading space. Handles
// "([HNSW](...))" (#1056) and "Triggers—**Article**" (#1029). We decode the
// last rune because dashes are multi-byte.
func endsWithTightBoundary(buf *bytes.Buffer) bool {
	r, _ := utf8.DecodeLastRune(buf.Bytes())
	switch r {
	case '(', '[', '{', '—', '–':
		return true
	default:
		return false
	}
}

// endsWithUnicodeSpace reports whether the buffer ends with a non-ASCII space,
// such as U+00A0 or U+202F, which `walk` keeps as text.
func endsWithUnicodeSpace(buf *bytes.Buffer) bool {
	r, _ := utf8.DecodeLastRune(buf.Bytes())
	return r >= utf8.RuneSelf && unicode.IsSpace(r)
}

// leadingSpace returns the separator the source put before s: a newline for a
// line break, a run of spaces as written, a space for any other whitespace,
// and "" when there was none.
// It's applied to raw token data -- before `walk` trims it -- to recover how
// the source actually separated a text node from the markup preceding it.
func leadingSpace(s string) string {
	if s == "" {
		return ""
	}
	switch s[0] {
	case '\n', '\r':
		return "\n"
	case ' ', '\t':
		if n := len(s) - len(strings.TrimLeft(s, " ")); n > 1 && !startsLine(s[n:]) {
			return s[:n]
		}
		return " "
	}
	return ""
}

// startsLine reports whether s begins with a line break.
func startsLine(s string) bool {
	return s != "" && (s[0] == '\n' || s[0] == '\r')
}

// trailingSpace returns the separator the source put after s, the way
// leadingSpace reads the one before it.
func trailingSpace(s string) string {
	if s == "" {
		return ""
	}
	switch s[len(s)-1] {
	case '\n', '\r':
		return "\n"
	case ' ', '\t':
		if n := len(strings.TrimRight(s, " ")); len(s)-n > 1 {
			return s[n:]
		}
		return " "
	}
	return ""
}

func clean(txt, attr string, skip, inline bool, sep, pad string, closedInline bool) (string, bool) {
	// Closing brackets are included so that inline content immediately
	// followed by one (e.g., a link inside parentheses) doesn't get a spurious
	// space inserted before it -- "(HNSW)" rather than "(HNSW )" (#1056). Dashes
	// are included so text like "—This" right after a link isn't padded to
	// " —This" (#1029).
	punct := []string{".", "?", "!", ",", ":", ";", ")", "]", "}", "—", "–"}
	first, _ := utf8.DecodeRuneInString(txt)
	starter := core.StringInSlice(string(first), punct) && !skip

	// A link whose text is its target is an address written out, unless
	// the target is a word: Org's `[[Guide]]` is a page's name.
	if skip || attr == txt && strings.ContainsAny(txt, ":/.@#") {
		txt, _ = core.Substitute(txt, txt, '*')
		skip = false
	}

	// Text that follows a closed inline element is separated exactly as the
	// source separated it. Elsewhere -- text *inside* an inline element -- the
	// opening tag is the boundary and carries no whitespace of its own, so we
	// fall back to padding inline content; otherwise `in <code/> for`
	// collapses to `infor` (#1052).
	if closedInline && sep != "" {
		txt = sep + txt
	} else if !closedInline && inline && !starter {
		txt = pad + txt
	}

	return txt, skip
}

func getAttribute(tok html.Token, key string) string {
	for _, attr := range tok.Attr {
		if attr.Key == key {
			return attr.Val
		}
	}
	return ""
}
