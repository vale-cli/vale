package lint

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"

	"github.com/yuin/goldmark"
	gast "github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	grh "github.com/yuin/goldmark/renderer/html"
	"github.com/yuin/goldmark/text"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

// Markdown configuration.
var goldMd = goldmark.New(
	goldmark.WithExtensions(
		extension.GFM,
		extension.Footnote,
		footnotesInPlace{},
		sourceLines{},
		// Treat `$$…$$` display math as a skipped block so it isn't
		// spell-checked as prose. See #878 and math.go.
		mathExtension{},
	),
	goldmark.WithRendererOptions(
		grh.WithUnsafe(),
	),
)

// Convert extended info strings -- e.g., ```callout{'title': 'NOTE'} -- that
// might confuse Blackfriday into normal "```".
var reExInfo = regexp.MustCompile("`{3,}" + `.+`)

var reLinkRef = regexp.MustCompile(`\]\[(?:[^]\n]+)\]`)

// A definition opens its line; `[text]:` further in is a link and a colon.
var reLinkDef = regexp.MustCompile(`(?m)^[ \t>]*\[(?:[^]\n]+)\]:`)

func (l *Linter) lintMarkdown(f *core.File) error {
	return l.lintMarkdownWith(f, goldMd)
}

// lintMarkdownWith lints f as Markdown read by the given converter -- the
// plain configuration, or a dialect's such as MyST's.
func (l *Linter) lintMarkdownWith(f *core.File, md goldmark.Markdown) error {
	var buf bytes.Buffer

	err := l.lintMetadata(f)
	if err != nil {
		return err
	}

	s, err := l.Transform(f)
	if err != nil {
		return err
	}

	src := []byte(s)
	ctx := l.mystContext()
	doc := md.Parser().Parse(text.NewReader(src), parser.WithContext(ctx))
	meta := l.Manager.HasScope("meta") || l.Manager.HasScope(check.PageLinks)
	if meta {
		// The labels the page defines, and the ones its links use.
		for _, ref := range ctx.References() {
			f.Refs.Defined = append(f.Refs.Defined, string(ref.Label()))
		}
		_ = gast.Walk(doc, func(n gast.Node, entering bool) (gast.WalkStatus, error) {
			if !entering {
				return gast.WalkContinue, nil
			}
			var ref *gast.ReferenceLink
			switch t := n.(type) {
			case *gast.Link:
				ref = t.Reference
			case *gast.Image:
				ref = t.Reference
			}
			if ref != nil {
				f.Refs.Used = append(f.Refs.Used, string(ref.Value))
			}
			return gast.WalkContinue, nil
		})
	}
	if meta || l.Manager.HasScope(check.RawBlock) {
		markSourceLines(doc, src, f.Content)
	}
	if err = md.Renderer().Render(&buf, src, doc); err != nil {
		return core.NewDocumentError(f.Path, err)
	}

	if md == goldMdx {
		// The transform rewrites the front matter, so the spans of the
		// parsed text are not the file's; the file is parsed again for them.
		fileCtx, fileSrc := ctx, src
		if s != f.Content {
			fileCtx, fileSrc = l.mystContext(), []byte(f.Content)
			doc = md.Parser().Parse(text.NewReader(fileSrc), parser.WithContext(fileCtx))
		}

		// The rest of a file after a block that never closed was read as
		// code, so none of it would be checked; MDX itself rejects the file.
		if open, ok := ctx.Get(mdxUnclosedKey).(mdxUnclosed); ok {
			if placed, found := fileCtx.Get(mdxUnclosedKey).(mdxUnclosed); found {
				open, src = placed, fileSrc
			}
			line := bytes.Count(src[:open.offset], []byte("\n")) + 1
			return core.NewE201FromPosition(fmt.Sprintf(
				"Invalid MDX: %s, so the rest of the file can't be read.", open.what), f.Path, line)
		}
		f.Content = maskSpans(f.Content, mdxTagMasks(doc))
	}
	f.Content = prepMarkdown(f.Content)
	if reFrontMatter.MatchString(f.Content) {
		// The front matter was fenced so it isn't read as prose; it is no
		// code block.
		f.Metrics["pre"]--
	}
	return l.lintHTMLTokens(f, buf.Bytes(), 0)
}

func prepMarkdown(content string) string {
	// NOTE: This is required to avoid finding matches inside info strings. For
	// example, if we're looking for 'json' we many incorrectly report the
	// location as being in an infostring like '```json'.
	//
	// See https://github.com/errata-ai/vale/v2/issues/248.
	//
	// Each pass is made only on a page that has what it looks for.
	body := content
	if strings.Contains(content, "```") {
		body = maskInfoStrings(content)
	}

	// NOTE: This is required to avoid finding matches inside link references.
	if strings.Contains(body, "][") {
		body = reLinkRef.ReplaceAllStringFunc(body, func(m string) string {
			return "][" + strings.Repeat("*", nlp.StrLen(m)-3) + "]"
		})
	}
	if strings.Contains(body, "]:") {
		body = reLinkDef.ReplaceAllStringFunc(body, func(m string) string {
			open := strings.IndexByte(m, '[')
			return m[:open+1] + strings.Repeat("*", nlp.StrLen(m[open:])-3) + "]:"
		})
	}

	// NOTE: This is required to avoid finding matches inside ordered lists.
	return maskListNumbers(body)
}

// maskListNumbers masks the number that opens a line as a list's item,
// `12.`: what follows is space or the line's end. A line a paragraph wraps
// onto may open with `0.5`, which is text.
func maskListNumbers(body string) string {
	var out []byte
	for at := 0; at < len(body); {
		end := at
		for end < len(body) && body[end] >= '0' && body[end] <= '9' {
			end++
		}
		marker := end > at && end < len(body) && body[end] == '.' &&
			(end+1 == len(body) || strings.IndexByte(" \t\r\n", body[end+1]) >= 0)
		if marker {
			if out == nil {
				out = []byte(body)
			}
			for i := at; i <= end; i++ {
				out[i] = '*'
			}
		}
		next := strings.IndexByte(body[end:], '\n')
		if next < 0 {
			break
		}
		at = end + next + 1
	}
	if out == nil {
		return body
	}
	return string(out)
}

// maskInfoStrings masks what follows a run of three or more backticks. The
// run is kept, however long (#271), and the rest is masked character for
// character, so the line keeps its length.
func maskInfoStrings(content string) string {
	return reExInfo.ReplaceAllStringFunc(content, func(m string) string {
		rest := strings.TrimLeft(m, "`")
		return m[:len(m)-len(rest)] + strings.Repeat("*", nlp.StrLen(rest))
	})
}
