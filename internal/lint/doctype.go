//go:build !js

package lint

import (
	"encoding/xml"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

const xmlSpace = " \t\r\n"

var (
	xmlDecl = regexp.MustCompile(`^<\?xml(?:\s+version\s*=\s*(?:"[^"<>]*"|'[^'<>]*'))?` +
		`(?:\s+encoding\s*=\s*(?:"([^"<>]*)"|'([^'<>]*)'))?` +
		`(?:\s+standalone\s*=\s*(?:"[^"<>]*"|'[^'<>]*'))?\s*\?>`)

	// xmlCharset is an encoding whose markup is written in ASCII's bytes.
	xmlCharset = regexp.MustCompile(`(?i)^(?:utf-?8|(?:us-)?ascii|iso-?8859-\d+|latin-?\d|windows-\d+|cp125\d|` +
		`koi8-[ru]|euc-(?:jp|kr|cn|tw)|shift[_-]jis|gbk|gb2312|gb18030|big5)$`)

	xmlDocName = regexp.MustCompile(`^<!DOCTYPE\s+([^\s\[<>"'&%]+)`)
	xmlExtID   = regexp.MustCompile(`^\s+(?:SYSTEM|PUBLIC\s*(?:"[^"]*"|'[^']*'))\s*(?:"[^"]*"|'[^']*')`)
	xmlPERef   = regexp.MustCompile(`^%[^\s;<>"'&%]+;`)
	xmlMarkup  = regexp.MustCompile(`^<!(?:[^<>"']|"[^"]*"|'[^']*')*>`)

	xmlEntityDecl  = regexp.MustCompile(`^<!ENTITY\s+([\pL_:][\pL\pN_:.\-]*)\s`)
	xmlEntityText  = regexp.MustCompile(`^<!ENTITY\s+[^\s"'%]+\s+(?:"[^"]*"|'[^']*')\s*>$`)
	xmlAttrDecl    = regexp.MustCompile(`^<!ATTLIST\s(?:[^<>"'%]|"[^"<]*"|'[^'<]*')*>$`)
	xmlEntityRef   = regexp.MustCompile(`&([\pL_:][\pL\pN_:.\-]*);`)
	xmlPredeclared = []string{"amp", "lt", "gt", "quot", "apos"}
)

// ownDoctype returns src with its <!DOCTYPE> written anew, from only the
// declarations whose text is in src. xsltproc reads each file the original
// names, and has no option not to.
//
// An entity from another file is its character when it has a standard name,
// such as &mdash;, and is empty otherwise. Lines keep their numbers.
func ownDoctype(src string) (string, error) {
	body := strings.TrimPrefix(src, "\uFEFF")
	if strings.ContainsRune(body, 0) || strings.HasPrefix(body, "\xFE\xFF") || strings.HasPrefix(body, "\xFF\xFE") {
		return "", errors.New("the document isn't in UTF-8; save it as UTF-8")
	}
	if !strings.HasPrefix(strings.TrimLeft(body, xmlSpace), "<") {
		return "", errors.New("the document doesn't start with a tag")
	}

	if len(body) > 5 && body[:5] == "<?xml" && strings.ContainsRune(xmlSpace, rune(body[5])) {
		decl := xmlDecl.FindStringSubmatch(body)
		if decl == nil {
			return "", errors.New("the XML declaration on line 1 isn't valid")
		}
		if charset := decl[1] + decl[2]; charset != "" && !xmlCharset.MatchString(charset) {
			return "", fmt.Errorf("the document's encoding, '%s', isn't supported; save it as UTF-8", charset)
		}
	}

	start := skipMisc(body, 0)
	if !strings.HasPrefix(body[start:], "<!DOCTYPE") {
		return src, nil
	}
	doctype, end, err := rewriteDoctype(body, start)
	if err != nil {
		return "", fmt.Errorf("line %d: %w", 1+strings.Count(body[:start], "\n"), err)
	}
	return body[:start] + doctype + body[end:], nil
}

// skipMisc returns the offset in s, from i, past any space, comments, and
// processing instructions.
func skipMisc(s string, i int) int {
	for {
		i += len(s[i:]) - len(strings.TrimLeft(s[i:], xmlSpace))
		var opener, closer string
		switch {
		case strings.HasPrefix(s[i:], "<!--"):
			opener, closer = "<!--", "-->"
		case strings.HasPrefix(s[i:], "<?"):
			opener, closer = "<?", "?>"
		default:
			return i
		}
		inner := i + len(opener)
		n := strings.Index(s[inner:], closer)
		if n < 0 {
			return i
		}
		i = inner + n + len(closer)
	}
}

// rewriteDoctype returns the declaration to use for the one at s[start:],
// and the offset where the original ends.
func rewriteDoctype(s string, start int) (string, int, error) {
	bad := errors.New("the <!DOCTYPE> isn't valid")

	name := xmlDocName.FindStringSubmatch(s[start:])
	if name == nil {
		return "", 0, bad
	}
	i := start + len(name[0])

	// outside is whether any declaration is, or may be, in another file.
	outside := false
	if id := xmlExtID.FindString(s[i:]); id != "" {
		outside = true
		i += len(id)
	}
	i += len(s[i:]) - len(strings.TrimLeft(s[i:], xmlSpace))

	var kept strings.Builder
	declared := map[string]bool{}
	for _, n := range xmlPredeclared {
		declared[n] = true
	}

	if strings.HasPrefix(s[i:], "[") {
		i++
		for {
			i = skipMisc(s, i)
			if strings.HasPrefix(s[i:], "]") {
				i++
				break
			}
			if ref := xmlPERef.FindString(s[i:]); ref != "" {
				outside = true
				i += len(ref)
				continue
			}
			decl := xmlMarkup.FindString(s[i:])
			if decl == "" {
				return "", 0, bad
			}
			i += len(decl)

			entity := xmlEntityDecl.FindStringSubmatch(decl)
			switch {
			case entity != nil && xmlEntityText.MatchString(decl):
				declared[entity[1]] = true
				kept.WriteString(decl)
			case entity != nil:
				outside = true
				if !declared[entity[1]] {
					declared[entity[1]] = true
					kept.WriteString(`<!ENTITY ` + entity[1] + ` "">`)
				}
			case xmlAttrDecl.MatchString(decl):
				kept.WriteString(decl)
			}
		}
		i += len(s[i:]) - len(strings.TrimLeft(s[i:], xmlSpace))
	}
	if !strings.HasPrefix(s[i:], ">") {
		return "", 0, bad
	}
	i++

	if outside {
		for _, ref := range xmlEntityRef.FindAllStringSubmatch(kept.String()+s[i:], -1) {
			if declared[ref[1]] {
				continue
			}
			declared[ref[1]] = true
			kept.WriteString(`<!ENTITY ` + ref[1] + ` "`)
			for _, r := range xml.HTMLEntity[ref[1]] {
				fmt.Fprintf(&kept, "&#%d;", r)
			}
			kept.WriteString(`">`)
		}
	}

	lines := strings.Count(s[start:i], "\n") - strings.Count(name[0]+kept.String(), "\n")
	return name[0] + " [" + kept.String() + "]" + strings.Repeat("\n", max(lines, 0)) + ">", i, nil
}
