package mcp

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/regex"
	"github.com/vale-cli/vale/v3/internal/spell"
)

// The text a rule shows its reader: the message, and the replacements a
// substitution offers. A typo in a message is an embarrassment; one in a
// replacement tells the writer to make the mistake.
//
// Tokens are left alone. A rule lists misspellings on purpose.

var (
	// A quoted or code span in a message is a term under discussion, and
	// often the very spelling the rule is there to flag.
	quotedSpan = regexp.MustCompile("`[^`]*`|\"[^\"]*\"|(?:^|[\\s(])'[^']*'|‘[^’]*’|“[^”]*”|https?://\\S+|%\\[?\\d*\\]?[sdv]")
	plainWord  = regexp.MustCompile(`[\pL\pN_'’./@-]+`)
	lowerWord  = regexp.MustCompile(`^[a-z]{6,}$`)

	dictOnce sync.Once
	dict     *spell.Checker
)

// dictionary is Vale's default one, or nil in a build without it.
func dictionary() *spell.Checker {
	dictOnce.Do(func() {
		if c, err := spell.NewChecker(spell.WithDefault(true)); err == nil {
			dict = c
		}
	})
	return dict
}

// A lexicon is the words a package accepts in its own vocabularies.
type lexicon []*regex.Regexp

// iniLang reads a configuration's `Lang`.
var iniLang = regexp.MustCompile(`(?m)^\s*Lang\s*=\s*(\S+)`)

// anyWord is the lexicon of a package in another language.
var anyWord = regex.MustCompile(`^.*$`)

// vocabFile reports whether path is a file of accepted terms.
func vocabFile(path string) bool {
	if !strings.Contains(path, "vocabularies/") {
		return false
	}
	name := path[strings.LastIndex(path, "/")+1:]
	return name == "accept.txt" || name == "vocab.yml" || name == "vocab.yaml"
}

// affixIn returns a function that finds an affix file among files.
func affixIn(files map[string]string) func(string) (core.ExpandFunc, error) {
	return func(name string) (core.ExpandFunc, error) {
		for path, src := range files {
			if strings.HasSuffix(path, "/dictionaries/"+name+".aff") {
				return func(word, flags string) ([]string, error) {
					return spell.ExpandEntry(src, files[strings.TrimSuffix(path, "aff")+"dic"], word+"/"+flags)
				}, nil
			}
		}
		if name == core.BuiltinAffix {
			return spell.Expand, nil
		}
		return nil, fmt.Errorf("'%s.aff' not found", name)
	}
}

// acceptedTerms reads the terms every vocabulary among files accepts, from
// its accept.txt and its vocab.yml. An entry is a pattern, as it is to Vale.
func acceptedTerms(files map[string]string) lexicon {
	var paths []string
	for path := range files {
		if vocabFile(path) {
			paths = append(paths, path)
		}
		// Vale's dictionary is English, so it has no say over another language.
		if strings.HasSuffix(path, ".ini") {
			if m := iniLang.FindStringSubmatch(files[path]); m != nil &&
				!strings.HasPrefix(strings.ToLower(m[1]), "en") {
				return lexicon{anyWord}
			}
		}
	}
	sort.Strings(paths)

	var out lexicon
	for _, path := range paths {
		lines := strings.Split(files[path], "\n")
		if !strings.HasSuffix(path, ".txt") {
			// One Vale can't read accepts nothing; a run reports why.
			lines, _ = core.VocabTerms([]byte(files[path]), affixIn(files))
		}
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			if re, err := regex.Compile(`^(?:` + line + `)$`); err == nil {
				out = append(out, re)
			}
		}
	}
	return out
}

func (l lexicon) has(word string) bool {
	for _, re := range l {
		if ok, err := re.MatchString(word); err == nil && ok {
			return true
		}
	}
	return false
}

// A slip is a word the dictionary rejects beside the word it accepts.
type slip struct {
	Word, Meant string
}

func (s slip) String() string {
	return s.Word + " (" + s.Meant + "?)"
}

// misspelledWords returns the words of text that are a dropped letter or a
// swapped pair away from a dictionary word.
//
// An unknown word alone proves nothing: styles are full of product names and
// coinages. Only a plain lower-case word is judged, and only these two slips,
// which are how a typo is made and rarely how a new word is. A word the
// package's vocabulary accepts is spelled as meant.
func misspelledWords(text string, accept lexicon) []string {
	d := dictionary()
	if d == nil {
		return nil
	}

	var out []string
	for _, w := range plainWord.FindAllString(text, -1) {
		// `-able` is a suffix under discussion, not a word.
		if strings.HasPrefix(w, "-") || strings.HasSuffix(w, "-") {
			continue
		}
		for _, part := range strings.Split(strings.Trim(w, "'’.-"), "-") {
			part = strings.TrimSuffix(strings.TrimSuffix(part, "'s"), "’s")
			if !lowerWord.MatchString(part) || d.Spell(part) || coined(d, part) || accept.has(part) {
				continue
			}
			if meant := nearWord(d, part); meant != "" {
				out = appendNew(out, slip{part, meant}.String())
			}
		}
	}
	return out
}

var (
	prefixes = []string{"anti", "co", "meta", "multi", "non", "pre", "re", "sub", "un"}
	suffixes = []string{"able", "ed", "er", "ers", "es", "ing", "ness", "s"}
)

// coined reports whether word is a dictionary word with an affix on it, such
// as `colocate` or `funders`: new, and spelled as meant.
func coined(d *spell.Checker, word string) bool {
	for _, p := range prefixes {
		if rest := strings.TrimPrefix(word, p); rest != word && len(rest) > 2 && d.Spell(rest) {
			return true
		}
	}
	for _, x := range suffixes {
		if rest := strings.TrimSuffix(word, x); rest != word && len(rest) > 2 && d.Spell(rest) {
			return true
		}
	}
	return false
}

// nearWord returns the dictionary word that word is one slip short of.
func nearWord(d *spell.Checker, word string) string {
	b := []byte(word)
	for i := 0; i+1 < len(b); i++ {
		if b[i] == b[i+1] {
			continue
		}
		b[i], b[i+1] = b[i+1], b[i]
		if d.Spell(string(b)) {
			return string(b)
		}
		b[i], b[i+1] = b[i+1], b[i]
	}
	for i := 0; i < len(word); i++ {
		for c := byte('a'); c <= 'z'; c++ {
			if cand := word[:i] + string(c) + word[i:]; d.Spell(cand) {
				return cand
			}
		}
	}
	return ""
}

// misspelledMessage checks a message with its quoted terms taken out.
func misspelledMessage(message string, accept lexicon) []string {
	return misspelledWords(quotedSpan.ReplaceAllString(message, " "), accept)
}
