package nlp

import (
	"strings"
	"unicode"
	"unicode/utf8"
)

// Habits are the marks and words that tell one writer's prose from
// another's: how often a writer reaches for a semicolon, a dash, or "I".
// Each is a count in `ls-metrics` and a variable in `metric` formulas.
//
// They are counted in one pass, since every metric rule on every block
// asks for them.

// The habits, in the order they are counted.
const (
	semicolons = iota
	emDashes
	parentheses
	exclamations
	questions
	firstPerson
	firstPersonPlural
	secondPerson
	contractions
	habitCount
)

var habitNames = [habitCount]string{
	"semicolons", "em_dashes", "parentheses", "exclamations", "questions",
	"first_person", "first_person_plural", "second_person", "contractions",
}

// pronouns maps each pronoun the habits count, in lower case, to its count.
var pronouns = map[string]int{
	"me": firstPerson, "my": firstPerson, "mine": firstPerson, "myself": firstPerson,
	"we": firstPersonPlural, "us": firstPersonPlural, "our": firstPersonPlural,
	"ours": firstPersonPlural, "ourselves": firstPersonPlural,
	"you": secondPerson, "your": secondPerson, "yours": secondPerson,
	"yourself": secondPerson, "yourselves": secondPerson,
}

// Words whose "'s" is "is" or "has", not a possessive.
var contractedS = map[string]bool{"it": true, "that": true, "there": true, "what": true,
	"here": true, "let": true, "he": true, "she": true, "who": true}

// The endings a contraction takes: "doesn't", "they're", "we'll".
var contractedEnds = []string{"t", "re", "ll", "ve", "d", "m"}

// HabitCounts counts each habit in s.
func HabitCounts(s string) map[string]int {
	var c [habitCount]int
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == ';':
			c[semicolons]++
		case r == '—':
			c[emDashes]++
		case r == '(':
			if parenthetical(s[i+size:]) {
				c[parentheses]++
			}
		case r == '!':
			// A mark that ends a sentence, not "!=" or a URL's query.
			if endsSentence(s[i+size:]) {
				c[exclamations]++
			}
		case r == '?':
			if endsSentence(s[i+size:]) {
				c[questions]++
			}
		case unicode.IsLetter(r):
			end := wordEnd(s, i)
			countWord(&c, s[i:end])
			i = end
			continue
		}
		i += size
	}
	out := make(map[string]int, habitCount)
	for k, name := range habitNames {
		out[name] = c[k]
	}
	return out
}

// parenthetical reports whether the text after "(" closes it on the same
// line, around at least two characters and no other parenthesis: "(JSON or
// YAML)", not the "1)" of a list or "(a)".
func parenthetical(rest string) bool {
	n := 0
	for _, r := range rest {
		switch r {
		case ')':
			return n >= 2
		case '(', '\n':
			return false
		}
		n++
	}
	return false
}

func endsSentence(rest string) bool {
	if rest == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return unicode.IsSpace(r) || strings.ContainsRune(`"”’)`, r)
}

// wordEnd finds where the word starting at i ends: letters, with an
// apostrophe allowed between them.
func wordEnd(s string, i int) int {
	for i < len(s) {
		r, size := utf8.DecodeRuneInString(s[i:])
		if unicode.IsLetter(r) {
			i += size
			continue
		}
		if r == '\'' || r == '’' {
			next, _ := utf8.DecodeRuneInString(s[i+size:])
			if unicode.IsLetter(next) {
				i += size
				continue
			}
		}
		break
	}
	return i
}

func countWord(c *[habitCount]int, word string) {
	// "I'm" and "you're" are pronouns as well as contractions.
	stem := word
	if at := strings.IndexAny(word, "'’"); at > 0 {
		stem = word[:at]
		if contraction(strings.ToLower(word)) {
			c[contractions]++
		}
	}
	if stem == "I" {
		c[firstPerson]++
		return
	}
	// The longest pronoun counted is "yourselves".
	if len(stem) <= 10 {
		var buf [10]byte
		lower := buf[:0]
		for j := 0; j < len(stem); j++ {
			b := stem[j]
			if b >= 'A' && b <= 'Z' {
				b += 'a' - 'A'
			}
			lower = append(lower, b)
		}
		if k, ok := pronouns[string(lower)]; ok {
			c[k]++
		}
	}
}

// contraction reports whether a word is "doesn't" or "it's", and not "the
// page's".
func contraction(word string) bool {
	at := strings.LastIndexAny(word, "'’")
	if at <= 0 {
		return false
	}
	_, size := utf8.DecodeRuneInString(word[at:])
	stem, end := word[:at], word[at+size:]
	if end == "s" {
		return contractedS[stem]
	}
	for _, e := range contractedEnds {
		if end == e {
			return true
		}
	}
	return false
}
