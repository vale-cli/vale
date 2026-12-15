package check

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/spell"
)

// affixTokens expands each `word/FLAGS` word in the tokens of a rule that
// sets `affix` into an alternation of the forms its flags name. A slash
// escaped as `\/` is text.
func affixTokens(cfg *core.Config, affix string, tokens []string, path string) ([]string, error) {
	if affix == "" {
		return tokens, nil
	}
	path = core.RelToWD(path)

	expand, err := core.AffixForms(cfg, affix)
	if err != nil {
		return nil, core.NewE201FromTarget(err.Error(), affix, path)
	}

	out := make([]string, len(tokens))
	for i, token := range tokens {
		out[i], err = affixToken(expand, token)
		if err != nil {
			return nil, core.NewE201FromTarget(err.Error(), token, path)
		}
	}
	return out, nil
}

// affixSwap expands the swap of a substitution rule that sets `affix`. A
// value with a flagged word gives each form of the key's flagged word the
// value's form built by the same flags.
func affixSwap(cfg *core.Config, affix string, swap map[string]string, path string) (map[string]string, error) {
	path = core.RelToWD(path)

	expand, err := core.AffixForms(cfg, affix)
	if err != nil {
		return nil, core.NewE201FromTarget(err.Error(), affix, path)
	}

	out := make(map[string]string, len(swap))
	for key, value := range swap {
		if err = swapForms(expand, key, value, out); err != nil {
			return nil, core.NewE201FromTarget(err.Error(), key, path)
		}
	}
	return out, nil
}

// swapForms adds the entries of key's swap for value to out.
func swapForms(expand core.FormsFunc, key, value string, into map[string]string) error {
	alts := strings.Split(value, "|")
	paired := false
	for _, alt := range alts {
		n, err := flaggedParts(alt)
		if err != nil {
			return err
		}
		paired = paired || n > 0
	}

	if !paired {
		re, err := affixToken(expand, key)
		if err != nil {
			return err
		}
		into[re] = strings.ReplaceAll(value, `\/`, "/")
		return nil
	}

	parts := strings.Split(key, " ")
	at := -1
	for i, part := range parts {
		if unescapedSlash(part) < 0 {
			continue
		} else if at >= 0 {
			return fmt.Errorf("'%s' has more than one word with affix flags, so its forms can't pair with '%s'", key, value)
		}
		at = i
	}
	if at < 0 {
		return fmt.Errorf("'%s' has affix flags, so '%s' needs a word with them too", value, key)
	}

	f, err := readFlagged(parts[at])
	if err != nil {
		return err
	}
	forms, err := expand(f.word, f.flags)
	if err != nil {
		return fmt.Errorf("'%s': %w; write a literal slash as '\\/'", parts[at], err)
	}

	// Each form of the key goes to the first set of flags that builds it.
	var vias []string
	byVia := map[string][]string{}
	seen := map[string]bool{}
	for _, form := range forms {
		if seen[form.Word] {
			continue
		}
		seen[form.Word] = true
		if _, ok := byVia[form.Via]; !ok {
			vias = append(vias, form.Via)
		}
		byVia[form.Via] = append(byVia[form.Via], form.Word)
	}

	for _, via := range vias {
		var repl []string
		for _, alt := range alts {
			got, aerr := altForms(expand, alt, via)
			if aerr != nil {
				return aerr
			}
			repl = appendNew(repl, got...)
		}
		parts[at] = f.before + alternation(byVia[via]) + f.after
		into[strings.Join(parts, " ")] = strings.Join(repl, "|")
	}
	return nil
}

// altForms returns alt with its flagged word as the forms via builds.
func altForms(expand core.FormsFunc, alt, via string) ([]string, error) {
	parts := strings.Split(alt, " ")
	at := -1
	for i, part := range parts {
		if unescapedSlash(part) >= 0 {
			at = i
		}
	}
	if at < 0 {
		return []string{strings.ReplaceAll(alt, `\/`, "/")}, nil
	}

	f, err := readFlagged(parts[at])
	if err != nil {
		return nil, err
	}
	forms, err := expand(f.word, f.flags)
	if err != nil {
		return nil, fmt.Errorf("'%s': %w; write a literal slash as '\\/'", parts[at], err)
	}

	// The same rule of the same flags, else any rule of them, else the word.
	words := []string{}
	for _, form := range forms {
		if form.Via == via {
			words = appendNew(words, form.Word)
		}
	}
	if len(words) == 0 {
		flags := spell.Form{Via: via}.Flags()
		for _, form := range forms {
			if form.Flags() == flags {
				words = appendNew(words, form.Word)
			}
		}
	}
	if len(words) == 0 {
		words = []string{f.word}
	}

	for i, part := range parts {
		parts[i] = strings.ReplaceAll(part, `\/`, "/")
	}
	out := make([]string, len(words))
	for i, word := range words {
		parts[at] = word
		out[i] = strings.Join(parts, " ")
	}
	return out, nil
}

// flaggedParts returns how many words of a swap value have affix flags; a
// value may have one.
func flaggedParts(value string) (int, error) {
	n := 0
	for _, part := range strings.Split(value, " ") {
		if unescapedSlash(part) >= 0 {
			n++
		}
	}
	if n > 1 {
		return n, fmt.Errorf("'%s' has more than one word with affix flags", value)
	}
	return n, nil
}

// appendNew appends each of words not already in list.
func appendNew(list []string, words ...string) []string {
	for _, w := range words {
		found := false
		for _, have := range list {
			if have == w {
				found = true
				break
			}
		}
		if !found {
			list = append(list, w)
		}
	}
	return list
}

// flagged is a `word/FLAGS` part of a token, with any word boundary around it.
type flagged struct {
	before, word, flags, after string
}

// readFlagged splits a part with an unescaped slash.
func readFlagged(part string) (flagged, error) {
	var f flagged
	cut := unescapedSlash(part)

	// A word boundary on either side stays outside the alternation.
	if strings.HasPrefix(part, `\b`) {
		f.before, part, cut = `\b`, part[2:], cut-2
	}
	if strings.HasSuffix(part, `\b`) {
		f.after, part = `\b`, part[:len(part)-2]
	}

	f.word = strings.ReplaceAll(part[:cut], `\/`, "/")
	f.flags = part[cut+1:]
	if regexp.QuoteMeta(f.word) != f.word {
		return f, fmt.Errorf("'%s' has affix flags, so its word must be plain text; write a literal slash as '\\/'", part)
	}
	return f, nil
}

// alternation returns a group matching any of words.
func alternation(words []string) string {
	quoted := make([]string, len(words))
	for i, w := range words {
		quoted[i] = regexp.QuoteMeta(w)
	}
	return "(?:" + strings.Join(quoted, "|") + ")"
}

// affixToken returns token with each space-separated `word/FLAGS` part
// replaced by an alternation of its forms. Other parts, and a token with no
// unescaped slash, are left as written.
func affixToken(expand core.FormsFunc, token string) (string, error) {
	parts := strings.Split(token, " ")
	for i, part := range parts {
		if unescapedSlash(part) < 0 {
			continue
		}
		f, err := readFlagged(part)
		if err != nil {
			return "", err
		}
		forms, err := expand(f.word, f.flags)
		if err != nil {
			return "", fmt.Errorf("'%s': %w; write a literal slash as '\\/'", part, err)
		}
		parts[i] = f.before + alternation(formWords(forms)) + f.after
	}
	return strings.Join(parts, " "), nil
}

// formWords returns the words of forms, each once.
func formWords(forms []spell.Form) []string {
	var words []string
	for _, f := range forms {
		words = appendNew(words, f.Word)
	}
	return words
}

// unescapedSlash returns the index of the last `/` in s not preceded by a
// backslash, or -1.
func unescapedSlash(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '/' && (i == 0 || s[i-1] != '\\') {
			return i
		}
	}
	return -1
}
