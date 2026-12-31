package main

import (
	"regexp"
	"strings"
	"unicode"

	"github.com/vale-cli/vale/v3/internal/core"
)

// safeFix reports whether a fix can be made without asking: one that leaves
// the words as they are and changes their case, punctuation, or spacing, or
// that contracts or expands a "not". A word taken out or swapped for another
// may change what the sentence says, and "it is" can't always be "it's".
func safeFix(match, text string) bool {
	return sameWords(match, text) || expand(match) == expand(text)
}

// isGuess reports whether an alert's fixes are only words like its match.
func isGuess(a core.Alert) bool {
	return a.Action.Name == "suggest" && (len(a.Action.Params) == 0 || a.Action.Params[0] == "spellings")
}

var (
	signedNumber = regexp.MustCompile(`(^|[^\pL\pN])[-–−]([0-9])`)
	unitGap      = regexp.MustCompile(`([0-9])\s+(\pL)`)
	inNumber     = regexp.MustCompile(`([0-9])([.,:])([0-9])`)
)

// sameWords reports whether two texts are the same words in the same order,
// apart from case, punctuation, and how a hyphenated one is joined.
func sameWords(a, b string) bool {
	return words(a, " ") == words(b, " ") || words(a, "") == words(b, "")
}

// words is a text's words alone, with hyphen in place of each one inside a
// word. An apostrophe, a sign, and a number's own marks are part of a word.
func words(s, hyphen string) string {
	s = strings.ToLower(straighten(s))
	s = signedNumber.ReplaceAllStringFunc(s, func(m string) string {
		return strings.NewReplacer("-", "\x01", "–", "\x05", "−", "\x06").Replace(m)
	})
	for prev := ""; prev != s; {
		prev, s = s, inNumber.ReplaceAllStringFunc(s, func(m string) string {
			return m[:1] + map[byte]string{'.': "\x02", ',': "\x03", ':': "\x04"}[m[1]] + m[2:]
		})
	}
	s = unitGap.ReplaceAllString(s, "$1$2")

	runes := []rune(s)
	var b strings.Builder
	for i, r := range runes {
		switch {
		case r == '-':
			inside := i > 0 && i+1 < len(runes) && !unicode.IsSpace(runes[i-1]) && !unicode.IsSpace(runes[i+1])
			if inside {
				b.WriteString(hyphen)
			} else {
				b.WriteByte(' ')
			}
		case strings.ContainsRune("–—…", r):
			b.WriteByte(' ')
		case strings.ContainsRune(".,;:!?\"“”()*`", r):
		default:
			b.WriteRune(r)
		}
	}
	fields := strings.Fields(b.String())
	for i, f := range fields {
		// An underscore or a quote around a word is a mark; one inside is not.
		fields[i] = strings.Trim(f, "_'")
	}
	return strings.Join(fields, " ")
}

func straighten(s string) string {
	return strings.NewReplacer("’", "'", "‘", "'").Replace(s)
}

var contractions = strings.NewReplacer(
	"can't", "can not", "cannot", "can not", "won't", "will not", "shan't", "shall not",
	"n't", " not",
)

// expand is a text's words with each contracted "not" written out.
func expand(s string) string {
	return words(contractions.Replace(strings.ToLower(straighten(s))), " ")
}
