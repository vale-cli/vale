package lint

import (
	"strings"

	"golang.org/x/net/html"
)

// voidElements have no content and no end tag: written `<br/>`, which a
// tokenizer reads as one self-closing tag.
var voidElements = map[string]bool{
	"area": true, "base": true, "br": true, "col": true, "embed": true,
	"hr": true, "img": true, "input": true, "keygen": true, "link": true,
	"meta": true, "param": true, "source": true, "track": true, "wbr": true,
}

// treeSource reads a parsed document as the tokens it would be read as
// once written out and tokenized again, token for token.
func treeSource(doc *html.Node) func() (html.TokenType, html.Token) {
	n, closing := doc, false
	// inner reads the text of an element written out as it is, which a
	// tokenizer told to (see proseRawText) reads as markup.
	var inner *html.Tokenizer
	return func() (html.TokenType, html.Token) {
		for n != nil {
			if inner != nil {
				if tt := inner.Next(); tt != html.ErrorToken {
					tok := inner.Token()
					if tt == html.StartTagToken && proseRawText[tok.Data] {
						inner.NextIsNotRawText()
					}
					return tt, tok
				}
				inner = nil
			}

			cur := n
			if closing {
				if cur.NextSibling != nil {
					n, closing = cur.NextSibling, false
				} else {
					n = cur.Parent
				}
				if cur.Type == html.ElementNode && !voidElements[cur.Data] {
					return html.EndTagToken, html.Token{Type: html.EndTagToken, Data: strings.ToLower(cur.Data)}
				}
				continue
			}

			switch cur.Type {
			case html.ElementNode:
				tt := html.StartTagToken
				switch {
				case voidElements[cur.Data]:
					tt, closing = html.SelfClosingTagToken, true
				case cur.FirstChild != nil:
					n = cur.FirstChild
				default:
					closing = true
				}
				return tt, html.Token{Type: tt, Data: strings.ToLower(cur.Data), Attr: tokenAttrs(cur.Attr)}

			case html.TextNode:
				// The run this node opens is one token. A `pre` whose
				// text opens with a line break is written with one more.
				text, last := cur.Data, cur
				for s := cur.NextSibling; s != nil && s.Type == html.TextNode; s = s.NextSibling {
					text, last = text+s.Data, s
				}
				if p := cur.Parent; p != nil && cur.PrevSibling == nil && strings.HasPrefix(text, "\n") {
					switch p.Data {
					case "pre", "listing", "textarea":
						text = "\n" + text
					}
				}
				n, closing = last, true
				if text == "" {
					continue
				}
				if p := cur.Parent; p != nil && literalProse[p.Data] {
					inner = html.NewTokenizer(strings.NewReader(text))
					continue
				}
				return html.TextToken, html.Token{Type: html.TextToken, Data: text}

			case html.CommentNode:
				closing = true
				return html.CommentToken, html.Token{Type: html.CommentToken, Data: cur.Data}

			case html.DoctypeNode:
				closing = true
				return html.DoctypeToken, html.Token{Type: html.DoctypeToken, Data: cur.Data}

			case html.ErrorNode, html.DocumentNode, html.RawNode:
				fallthrough
			default:
				// The document itself: only what it holds is written.
				if cur.FirstChild != nil {
					n = cur.FirstChild
				} else {
					closing = true
				}
			}
		}
		return html.ErrorToken, html.Token{}
	}
}

// literalProse are the proseRawText elements whose text is written out
// unescaped.
var literalProse = map[string]bool{"xmp": true, "noembed": true, "noframes": true}

// tokenAttrs is a node's attributes as a tokenizer names them: in lower
// case, and one in a namespace by its prefix, `xlink:href`.
func tokenAttrs(attrs []html.Attribute) []html.Attribute {
	for i, a := range attrs {
		if a.Namespace == "" && a.Key == strings.ToLower(a.Key) {
			continue
		}
		out := make([]html.Attribute, len(attrs))
		copy(out, attrs)
		for j := i; j < len(out); j++ {
			if out[j].Namespace != "" {
				out[j].Key, out[j].Namespace = out[j].Namespace+":"+out[j].Key, ""
			}
			out[j].Key = strings.ToLower(out[j].Key)
		}
		return out
	}
	return attrs
}
