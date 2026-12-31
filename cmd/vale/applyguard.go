package main

import (
	"bytes"
	"errors"
	"io"
	"reflect"
	"regexp"
	"strings"
	"unicode"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v2"

	"github.com/vale-cli/vale/v3/internal/core"
)

// guard returns why an edit shouldn't be made where it lands, or "". What a
// rule matched is prose, but it may sit in an attribute, a quotation, or a
// heading that other pages link to. Data has a check of its own: guardData.
func guard(raw []byte, e fixEdit, ext string, meta int) string {
	if e.begin < meta || dataExts[ext] {
		return ""
	}
	if quote := attributeQuote(raw, e.begin); quote != 0 {
		if strings.IndexByte(e.text, quote) >= 0 {
			return "its fix would end the attribute's quotes"
		}
		return ""
	}
	marks := markFor[ext]
	switch {
	case marks == 0 || e.exact:
		return ""
	case inQuotation(raw, e, marks):
		return "in a quotation"
	case movesAnchor(raw, e, marks):
		return "its fix changes the heading's anchor, which links may use"
	}
	return ""
}

// guardData returns the edits that leave a data file, or a page's front
// matter, reading as it did, and those that don't. Parsing is what costs, so
// the edits are tried together first.
func guardData(raw []byte, edits []fixEdit, ext string, meta int) ([]fixEdit, []fixEdit) {
	if dataExts[ext] {
		meta = 0
	}
	var in, kept, broke []fixEdit
	for _, e := range edits {
		if dataExts[ext] || e.begin < meta {
			in = append(in, e)
		}
	}
	if len(in) == 0 {
		return edits, nil
	}
	was, ok := readData(raw, ext)
	keeps := func(some []fixEdit) bool {
		is, read := readData(rewrite(raw, some), ext)
		return ok && read && sameShape(was, is)
	}
	if keeps(in) {
		return edits, nil
	}
	for _, e := range edits {
		if (dataExts[ext] || e.begin < meta) && !keeps([]fixEdit{e}) {
			broke = append(broke, e)
			continue
		}
		kept = append(kept, e)
	}
	return kept, broke
}

// markFor is the character a markup format's headings start with.
var markFor = map[string]byte{
	".md": '#', ".markdown": '#', ".mdx": '#', ".qmd": '#', ".rmd": '#', ".myst": '#',
	".adoc": '=', ".asciidoc": '=',
}

var dataExts = map[string]bool{".yml": true, ".yaml": true, ".json": true, ".toml": true}

// frontMatterEnd is the offset a page's front matter ends at, or 0.
func frontMatterEnd(raw []byte) int {
	var meta map[string]any
	body, found, err := core.ParseFrontMatter(string(raw), &meta)
	if err != nil || !found {
		return 0
	}
	return len(raw) - len(body)
}

// readData parses a data file, or a page's front matter.
func readData(raw []byte, ext string) (any, bool) {
	var v map[string]any
	switch {
	case ext == ".toml":
		return v, toml.Unmarshal(raw, &v) == nil
	case dataExts[ext]:
		return documents(raw)
	}
	_, found, err := core.ParseFrontMatter(string(raw), &v)
	return v, err == nil && found
}

// documents reads every document of a YAML stream, JSON being YAML too.
func documents(src []byte) (any, bool) {
	var docs []any
	for dec := yaml.NewDecoder(bytes.NewReader(src)); ; {
		var doc any
		if err := dec.Decode(&doc); err != nil {
			return docs, errors.Is(err, io.EOF)
		}
		docs = append(docs, doc)
	}
}

// sameShape reports whether two values have the same keys, lengths, and
// kinds throughout.
func sameShape(a, b any) bool {
	x, y := reflect.ValueOf(a), reflect.ValueOf(b)
	if !x.IsValid() || !y.IsValid() {
		return x.IsValid() == y.IsValid()
	}
	if x.Type() != y.Type() {
		return false
	}
	switch x.Kind() { //nolint:exhaustive // the rest hold nothing
	case reflect.Map:
		if x.Len() != y.Len() {
			return false
		}
		for _, key := range x.MapKeys() {
			other := y.MapIndex(key)
			if !other.IsValid() || !sameShape(x.MapIndex(key).Interface(), other.Interface()) {
				return false
			}
		}
	case reflect.Slice:
		if x.Len() != y.Len() {
			return false
		}
		for i := range x.Len() {
			if !sameShape(x.Index(i).Interface(), y.Index(i).Interface()) {
				return false
			}
		}
	}
	return true
}

// attributeQuote returns the quote mark of the tag attribute that offset at
// is in the value of, or 0.
func attributeQuote(raw []byte, at int) byte {
	const reach = 4096
	from := max(0, at-reach)
	for open := at; open > from; {
		open = from + bytes.LastIndexByte(raw[from:open], '<')
		if open < from {
			return 0
		}
		if open+1 >= at || !unicode.IsLetter(rune(raw[open+1])) {
			continue
		}
		var quote, last byte
		closed := false
		for _, c := range raw[open+1 : at] {
			switch {
			case quote != 0:
				if c == quote {
					quote = 0
				}
			case (c == '"' || c == '\'') && last == '=':
				quote = c
			case c == '>':
				closed = true
			}
			if c != ' ' && c != '\n' && c != '\t' {
				last = c
			}
		}
		if closed {
			return 0
		}
		if quote != 0 {
			return quote
		}
	}
	return 0
}

// inQuotation reports whether an edit is in a block quote, other than a
// callout's, or between quotation marks. An edit that takes in a mark is
// about the mark.
func inQuotation(raw []byte, e fixEdit, marks byte) bool {
	if bytes.ContainsAny(raw[e.begin:e.end], "\"“”") {
		return false
	}

	begin, end := paragraph(raw, e.begin, e.end)
	if first := bytes.TrimLeft(raw[begin:end], " \t"); marks == '#' && bytes.HasPrefix(first, []byte(">")) {
		return !bytes.HasPrefix(bytes.TrimLeft(first, "> \t"), []byte("[!"))
	}

	open := false
	for _, r := range maskCode(raw[begin:end])[:e.begin-begin] {
		switch r {
		case '"':
			open = !open
		case 0x01: // “
			open = true
		case 0x02: // ”
			open = false
		}
	}
	return open && bytes.ContainsAny(maskCode(raw[begin:end])[e.end-begin:], "\"\x02")
}

// paragraph is the run of lines with no blank one around raw[begin:end].
func paragraph(raw []byte, begin, end int) (int, int) {
	blank := func(line []byte) bool { return len(bytes.TrimSpace(line)) == 0 }
	begin = bytes.LastIndexByte(raw[:begin], '\n') + 1
	for begin > 0 {
		prev := bytes.LastIndexByte(raw[:begin-1], '\n') + 1
		if blank(raw[prev : begin-1]) {
			break
		}
		begin = prev
	}
	for end < len(raw) {
		line, _, more := bytes.Cut(raw[end:], []byte("\n"))
		end += len(line)
		if !more {
			break
		}
		next, _, _ := bytes.Cut(raw[end+1:], []byte("\n"))
		if blank(next) {
			break
		}
		end++
	}
	return begin, end
}

var (
	codeSpan = regexp.MustCompile("`[^`]*`|<[^<>]*>")
	curly    = regexp.MustCompile("[“”]")
)

// maskCode is text with its code spans and tags blanked and its curly quotes
// as single bytes, at the offsets they had.
func maskCode(text []byte) []byte {
	out := codeSpan.ReplaceAllFunc(text, func(m []byte) []byte { return bytes.Repeat([]byte(" "), len(m)) })
	return curly.ReplaceAllFunc(out, func(m []byte) []byte {
		if string(m) == "“" {
			return []byte{0x01, ' ', ' '}
		}
		return []byte{0x02, ' ', ' '}
	})
}

var (
	setext     = regexp.MustCompile(`^ {0,3}(?:=+|-+)\s*$`)
	explicitID = regexp.MustCompile(`\{[^}]*#[^}]+\}\s*#*\s*$`)
	linkTarget = regexp.MustCompile(`\]\([^)]*\)`)
)

// movesAnchor reports whether an edit is in a heading whose generated anchor
// it would change.
func movesAnchor(raw []byte, e fixEdit, marks byte) bool {
	begin := bytes.LastIndexByte(raw[:e.begin], '\n') + 1
	end := len(raw)
	if i := bytes.IndexByte(raw[e.end:], '\n'); i >= 0 {
		end = e.end + i
	}
	line := raw[begin:end]

	hashes := len(line) - len(bytes.TrimLeft(line, string(marks)))
	heading := hashes > 0 && hashes <= 6 && hashes < len(line) && line[hashes] == ' '
	if !heading && marks == '#' && end < len(raw) && len(bytes.TrimSpace(line)) > 0 {
		next, _, _ := bytes.Cut(raw[end+1:], []byte("\n"))
		heading = setext.Match(bytes.TrimRight(next, "\r"))
	}
	if !heading || explicitID.Match(line) {
		return false
	}
	after := string(raw[begin:e.begin]) + e.text + string(raw[e.end:end])
	return slug(string(line)) != slug(after)
}

// slug is a heading's anchor as most tools build it.
func slug(heading string) string {
	heading = strings.TrimSpace(strings.Trim(strings.TrimSpace(heading), "#="))
	var b strings.Builder
	for _, r := range strings.ToLower(linkTarget.ReplaceAllString(heading, "]")) {
		switch {
		case unicode.IsLetter(r), unicode.IsDigit(r), r == '-', r == '_':
			b.WriteRune(r)
		case unicode.IsSpace(r):
			b.WriteByte('-')
		}
	}
	return b.String()
}

// guardExt is the extension whose format a file is read as.
func guardExt(f *core.File) string {
	ext := strings.ToLower(f.RealExt)
	if dataExts[ext] || markFor[ext] != 0 || f.NormedExt == "" {
		return ext
	}
	return f.NormedExt
}
