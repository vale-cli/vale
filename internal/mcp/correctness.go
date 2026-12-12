package mcp

import (
	"fmt"
	"sort"
	"strings"

	"github.com/vale-cli/vale/v3/internal/regex"
	"github.com/vale-cli/vale/v3/internal/system"
)

// Correctness smells: rule defects that are statically detectable without a
// corpus, and that the performance audit's cost model has no reason to notice.
//
// Every check here is written to claim only what it can prove. A straddling
// range and a no-op group are facts about the pattern, not guesses about
// intent — so each finding states the fact first and offers the likely intent
// as the fix. A breadth heuristic can't reach that bar, so it says "suspicious"
// and explains what would make it fine.

// correctness check slugs, reported as `check` so a caller can filter or
// suppress one without string-matching prose.
const (
	checkStraddlingRange  = "straddling-range"
	checkNoOpGroup        = "no-op-group"
	checkUnboundedRaw     = "unbounded-raw"
	checkShadowedToken    = "shadowed-token"
	checkDuplicateToken   = "duplicate-token"
	checkOverlappingRules = "overlapping-rules"
	checkUnboundedNonword = "unbounded-nonword"
	checkCrossBlockGap    = "cross-block-gap"
	checkMisspelledText   = "misspelled-text"
)

// paragraphScoping is the release that reads plain text a paragraph at a time.
const paragraphScoping = "3.32.0"

// correctnessFindings runs every correctness check over one rule.
//
// One finding per check per rule, listing what it found — the same convention
// the cost model uses ("one flag per rule is enough"). A rule with five broken
// month names is one problem to fix, not five, and five findings about one
// tokens line reads as noise.
func correctnessFindings(fs *system.MemFS, ref, extends string, r ruleShape, accept lexicon) []auditFinding {
	var out []auditFinding
	add := func(check, reason, fix string) {
		out = append(out, auditFinding{
			Rule: ref, Extends: extends, Kind: kindCorrectness,
			Check: check, Reason: reason, Fix: fix,
		})
	}

	pats := rulePatterns(r)

	// A quantified group anywhere in the rule is evidence that the author knows
	// the `?` idiom, which makes an unquantified sibling more likely a slip
	// than a style. Reported as corroboration, never as the basis of the claim.
	sibling := false
	for _, pat := range pats {
		if hasQuantifiedGroup(pat) {
			sibling = true
			break
		}
	}

	var ranges, groups []string
	for _, pat := range pats {
		ranges = appendNew(ranges, straddlingRanges(pat)...)
		groups = appendNew(groups, noOpGroups(pat)...)
	}

	if n := len(ranges); n > 0 {
		lo, hi := ranges[0][0:1], ranges[0][2:3]
		add(checkStraddlingRange,
			fmt.Sprintf("%s %s %s the ASCII gap between the alphabets, so besides %s-Z and a-%s %s also matches [ \\ ] ^ _ `",
				agree(n, "the range", "the ranges"), listPhrase(ranges), agree(n, "spans", "span"),
				lo, hi, agree(n, "it", "each")),
			fmt.Sprintf("write `%s-Za-%s` if you meant both alphabets, or use one and add `(?i)`", lo, hi))
	}

	if n := len(groups); n > 0 {
		reason := fmt.Sprintf("%s %s %s no alternation and no quantifier, so %s matches exactly what its contents do and could be deleted without changing the pattern",
			agree(n, "the group", "the groups"), listPhrase(groups),
			agree(n, "has", "have"), agree(n, "it", "each"))
		if sibling {
			reason += " — another group in this rule is quantified, so " +
				agree(n, "this is more likely a dropped `?`", "these are more likely dropped `?`s") +
				" than deliberate"
		}
		add(checkNoOpGroup, reason,
			"if the enclosed text was meant to be optional, add `?` after the group; otherwise drop the parentheses")
	}

	// `raw` entries are joined into one pattern, so they are judged as one:
	// a fragment alone is half a lookaround or the tail of an alternation.
	// Tokens bring text of their own, an anchor ties the match to a place,
	// and a rule scoped to a kind of block means any text there.
	if raw := strings.Join(r.Raw, ""); len(r.Raw) > 0 && len(stringTokens(r)) == 0 &&
		!filtersBlocks(r.Scope) && !isAnchored(raw) && matchesAnyWord(raw, r.Ignorecase) {
		add(checkUnboundedRaw,
			fmt.Sprintf("the `raw` pattern `%s` names no text of its own, so it matches any word rather than a specific one", truncate(raw, 40)),
			"add the literal term the rule is about, or anchor the entry; if it is meant as context for a neighboring term, `tokens` with a scope is usually the clearer form")
	}

	// Tokens that can never fire, confirmed against the engine rather than
	// inferred from the regex. See shadow.go.
	var shadowed, duplicated []string
	for _, s := range findShadowedTokens(fs, extends, stringTokens(r)) {
		if s.Duplicate {
			duplicated = appendNew(duplicated, s.Token)
		} else {
			shadowed = appendNew(shadowed, fmt.Sprintf("%s (starved by %s)", s.Token, s.Shadow))
		}
	}
	if n := len(duplicated); n > 0 {
		add(checkDuplicateToken,
			fmt.Sprintf("%s %s %s listed more than once, so the repeat can never match anything the first did not",
				agree(n, "the token", "the tokens"), listPhrase(duplicated), agree(n, "is", "are")),
			"delete the repeated entries")
	}
	if n := len(shadowed); n > 0 {
		add(checkShadowedToken,
			fmt.Sprintf("%s %s never %s: an earlier token in the list already matches everywhere %s would, and Vale joins tokens into one alternation that is tried left to right. Confirmed by linting the text %s matches with and without %s — the alerts are identical",
				agree(n, "the token", "the tokens"), listPhrase(shadowed), agree(n, "fires", "fire"),
				agree(n, "it", "they"), agree(n, "it", "they"), agree(n, "it", "them")),
			"reorder so the more specific token comes first, or drop the shadowed entry if the earlier one already says what you meant")
	}

	// `nonword: true` turns off the word boundaries Vale wraps a token in, and
	// it turns them off for the whole rule -- one token needing it is enough.
	// A token that did not need it then matches inside longer words.
	// Only a token or a swap key had boundaries to lose: `raw` never gets them.
	if r.Nonword && (strings.EqualFold(extends, "existence") || strings.EqualFold(extends, "substitution")) {
		bounded := stringTokens(r)
		for k := range r.Swap {
			bounded = append(bounded, k)
		}
		sort.Strings(bounded)

		var bare []string
		for _, pat := range bounded {
			if endsOpen(pat) {
				bare = appendNew(bare, pat)
			}
		}
		if n := len(bare); n > 0 {
			add(checkUnboundedNonword,
				fmt.Sprintf("`nonword: true` drops the word boundaries Vale adds, and %s %s %s on a word character with nothing asserting what follows, so %s also match inside a longer word -- a pattern ending in `threat` matches within `threaten`, and one ending in `of` within `off`",
					agree(n, "the pattern", "the patterns"), listPhrase(bare),
					agree(n, "ends", "end"), agree(n, "it can", "they can")),
				"append `\\b` to the entries that end on a word, or a lookahead saying what may follow; `nonword` is all-or-nothing, so the tokens that did not ask for it have to supply their own boundary")
		}
	}

	// `\s+` between two words spans a blank line. A Vale before 3.32.0 reads a
	// plain-text file as one block, so the match can join two paragraphs there.
	// A `raw` scope asks for the whole file. `summary` is every paragraph in
	// one block, in any format and any version.
	var spanning []string
	bases := scopeBases(r.Scope)
	for _, pat := range pats {
		if !bases["raw"] && crossBlockGap(pat) {
			spanning = appendNew(spanning, pat)
		}
	}
	if n := len(spanning); n > 0 && bases["summary"] {
		add(checkCrossBlockGap,
			fmt.Sprintf("%s %s %s two words with `\\s+`, which matches a blank line as readily as a space, and `summary` holds every paragraph of the document in one block, so %s can join the end of one paragraph to the start of the next",
				agree(n, "the pattern", "the patterns"), listPhrase(spanning),
				agree(n, "joins", "join"), agree(n, "the match", "the matches")),
			"write the gap as `(?!\\s*\\n\\s*\\n)\\s+`, which stops at a blank line")
	} else if n > 0 {
		out = append(out, auditFinding{
			Rule: ref, Extends: extends, Kind: kindUpgrade,
			Check: checkCrossBlockGap, Since: paragraphScoping, Link: docsRoot + "formats/text",
			Reason: fmt.Sprintf("%s %s %s two words with `\\s+`, which matches a blank line as readily as a space. A Vale before %s reads a plain-text file as one block, so there %s can join the end of one paragraph to the start of the next",
				agree(n, "the pattern", "the patterns"), listPhrase(spanning),
				agree(n, "joins", "join"), paragraphScoping, agree(n, "the match", "the matches")),
			Fix: fmt.Sprintf("nothing to change in the rule: Vale %s reads plain text a paragraph at a time. Raise `vale_version` to `>=%s` to rely on it, or write the gap as `(?!\\s*\\n\\s*\\n)\\s+` for an older Vale", paragraphScoping, paragraphScoping),
		})
	}

	// What the reader is shown, checked against Vale's own dictionary.
	if words := misspelledMessage(r.Message, accept); len(words) > 0 {
		add(checkMisspelledText,
			fmt.Sprintf("the message has %s that %s one slip from a dictionary word: %s",
				agree(len(words), "a word", "words"), agree(len(words), "is", "are"), listPhrase(words)),
			"correct the spelling; quote the term if the message is talking about it, or add it to the package's vocabulary (`config/vocabularies/<name>/accept.txt`) if it is spelled as meant")
	}

	return out
}

// endsOpen reports whether a pattern ends on a word character with nothing
// asserting what comes after it.
func endsOpen(pat string) bool {
	pat = strings.TrimSpace(pat)

	// A lookbehind at the end consumes nothing, so what precedes it decides.
	for strings.HasSuffix(pat, ")") {
		open := groupStart(pat)
		if open < 0 || !(strings.HasPrefix(pat[open:], "(?<=") || strings.HasPrefix(pat[open:], "(?<!")) {
			break
		}
		pat = pat[:open]
	}
	if pat == "" || strings.HasSuffix(pat, "$") || endsWithAssertion(pat) {
		return false
	}

	rs := []rune(pat)
	last := rs[len(rs)-1]

	// An escape ends the pattern: `\w` is a word character, and the rest are
	// a boundary (`\b`, `\z`), whitespace, punctuation, or a class of their own.
	if len(rs) >= 2 && escaped(rs, len(rs)-1) {
		return last == 'w'
	}
	if last != ')' {
		// An underscore closes emphasis far more often than it ends a word.
		return last != '_' && isWordChar(last)
	}

	// A group closes the pattern -- `(?:threat)`, `(?:of|off)`. Each branch
	// can be the end of the match, so one open branch is enough.
	open := groupStart(pat)
	if open < 0 {
		return false
	}
	inner := pat[open+1 : len(pat)-1]
	if strings.HasPrefix(inner, "?") {
		colon := strings.Index(inner, ":")
		if colon < 0 || strings.ContainsAny(inner[:colon], "=!<") {
			return false
		}
		inner = inner[colon+1:]
	}
	for _, branch := range splitBranches(inner) {
		if endsOpen(branch) {
			return true
		}
	}
	return false
}

// escaped reports whether the rune at i is the subject of a backslash.
func escaped(rs []rune, i int) bool {
	n := 0
	for j := i - 1; j >= 0 && rs[j] == '\\'; j-- {
		n++
	}
	return n%2 == 1
}

// groupStart returns the index of the paren that the one closing pat opens
// with, or -1.
func groupStart(pat string) int {
	rs := []rune(pat)
	depth, inClass := 0, false
	stack := []int{}
	start := -1
	for i := 0; i < len(rs); i++ {
		switch {
		case rs[i] == '\\':
			i++
		case inClass:
			if rs[i] == ']' {
				inClass = false
			}
		case rs[i] == '[':
			inClass = true
		case rs[i] == '(':
			stack = append(stack, i)
			depth++
		case rs[i] == ')' && depth > 0:
			depth--
			start = stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if i != len(rs)-1 {
				start = -1
			}
		}
	}
	if start < 0 {
		return -1
	}
	return len(string(rs[:start]))
}

// splitBranches splits a group's body on its own `|`s.
func splitBranches(body string) []string {
	var out []string
	rs := []rune(body)
	depth, inClass, from := 0, false, 0
	for i := 0; i < len(rs); i++ {
		switch {
		case rs[i] == '\\':
			i++
		case inClass:
			if rs[i] == ']' {
				inClass = false
			}
		case rs[i] == '[':
			inClass = true
		case rs[i] == '(':
			depth++
		case rs[i] == ')':
			depth--
		case rs[i] == '|' && depth == 0:
			out = append(out, string(rs[from:i]))
			from = i + 1
		}
	}
	return append(out, string(rs[from:]))
}

// probeWords are ordinary words. A pattern that matches every one of them
// names no text of its own.
var probeWords = []string{"the", "quick", "data", "is", "running"}

// matchesAnyWord reports whether pat matches each of a handful of ordinary
// words, which shows the breadth instead of inferring it from the syntax.
func matchesAnyWord(pat string, ignorecase bool) bool {
	if ignorecase {
		pat = "(?i)" + pat
	}
	re, err := regex.Compile(pat)
	if err != nil {
		return false
	}
	for _, word := range probeWords {
		if ok, merr := re.MatchString(word + " "); merr != nil || !ok {
			return false
		}
	}
	return true
}

// filtersBlocks reports whether a scope picks out a kind of block, such as a
// heading or a table cell, as opposed to dividing the same prose another way.
func filtersBlocks(scope interface{}) bool {
	bases := scopeBases(scope)
	if len(bases) == 0 {
		return false
	}
	for base := range bases {
		switch base {
		case "text", "sentence", "paragraph", "raw", "summary":
			return false
		}
	}
	return true
}

// endsWithAssertion reports whether the group closing pat is a lookaround.
//
// It has to be the closing group rather than one anywhere in the pattern: a
// guard earlier in the pattern says nothing about what follows the match.
func endsWithAssertion(pat string) bool {
	if !strings.HasSuffix(pat, ")") {
		return false
	}

	depth := 0
	for i := len(pat) - 1; i >= 0; i-- {
		if i > 0 && pat[i-1] == '\\' {
			continue
		}
		switch pat[i] {
		case ')':
			depth++
		case '(':
			if depth--; depth == 0 {
				return strings.HasPrefix(pat[i:], "(?=") || strings.HasPrefix(pat[i:], "(?!")
			}
		}
	}
	return false
}

// crossBlockGap reports whether a pattern joins two words with an unguarded
// whitespace run.
func crossBlockGap(pat string) bool {
	for i := strings.Index(pat, `\s+`); i >= 0; {
		before, after := pat[:i], pat[i+3:]

		// A lookaround immediately before the run is the guard this check asks
		// for -- `(?!\s*\n\s*\n)\s+` says "not across a blank line".
		if before != "" && after != "" && !endsWithAssertion(before) {
			br, ar := []rune(before), []rune(after)
			if isWordChar(br[len(br)-1]) && (isWordChar(ar[0]) || ar[0] == '(') {
				return true
			}
		}

		next := strings.Index(pat[i+3:], `\s+`)
		if next < 0 {
			return false
		}
		i += 3 + next
	}
	return false
}

func isWordChar(r rune) bool {
	return r == '_' || (r >= '0' && r <= '9') ||
		(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z')
}

// stringTokens returns the plain-string entries of a rule's token list. Map
// entries (a sequence rule's `- pattern:`/`- tag:` forms) are a different
// shape and are not part of a single alternation.
func stringTokens(r ruleShape) []string {
	out := make([]string, 0, len(r.Tokens))
	for _, t := range r.Tokens {
		if s, ok := t.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, s)
		}
	}
	return out
}

// appendNew appends the items of add not already in dst, preserving order.
func appendNew(dst []string, add ...string) []string {
	for _, s := range add {
		found := false
		for _, existing := range dst {
			if existing == s {
				found = true
				break
			}
		}
		if !found {
			dst = append(dst, s)
		}
	}
	return dst
}

// listPhrase renders up to three items inline and counts the rest, so one
// finding can name what it found without unbounded prose.
func listPhrase(items []string) string {
	const show = 3
	quoted := make([]string, 0, show)
	for i, s := range items {
		if i == show {
			break
		}
		quoted = append(quoted, "`"+truncate(s, 40)+"`")
	}
	joined := strings.Join(quoted, ", ")
	if len(items) > show {
		return fmt.Sprintf("%s and %d more", joined, len(items)-show)
	}
	return joined
}

// agree picks a form to match the count, so a finding about one group doesn't
// read like a finding about five.
func agree(n int, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}

// isAnchored reports whether pat is tied to a position, ignoring any leading
// inline-flag group like `(?i)`.
func isAnchored(pat string) bool {
	for strings.HasPrefix(pat, "(?") {
		end := strings.IndexRune(pat, ')')
		if end < 0 || strings.HasPrefix(pat, "(?:") {
			break // not a flag group
		}
		pat = pat[end+1:]
	}
	return strings.HasPrefix(pat, "^") || strings.HasPrefix(pat, `\A`) ||
		strings.HasSuffix(pat, "$") || strings.HasSuffix(pat, `\z`) || strings.HasSuffix(pat, `\Z`)
}

// straddlingRanges returns each `X-y` range inside a character class whose
// endpoints straddle the ASCII gap between the alphabets — `A-z` and friends,
// which silently admit [ \ ] ^ _ ` and are nearly always a typo for `A-Za-z`.
func straddlingRanges(pat string) []string {
	var out []string
	rs := []rune(pat)
	inClass, bodyStart := false, 0

	for i := 0; i < len(rs); i++ {
		switch {
		case rs[i] == '\\':
			i++ // an escaped rune is never structural
		case !inClass && rs[i] == '[':
			inClass = true
			bodyStart = i + 1
			if bodyStart < len(rs) && rs[bodyStart] == '^' {
				bodyStart++
			}
			if bodyStart < len(rs) && rs[bodyStart] == ']' {
				bodyStart++ // a leading ] is a literal, not the terminator
				i = bodyStart - 1
			}
		case inClass && rs[i] == ']':
			inClass = false
		case inClass && rs[i] == '-' && i > bodyStart && i+1 < len(rs) && rs[i+1] != ']':
			lo, hi := rs[i-1], rs[i+1]
			// Only the letter-to-letter form is unambiguous enough to claim.
			if lo >= 'A' && lo <= 'Z' && hi >= 'a' && hi <= 'z' {
				out = append(out, string([]rune{lo, '-', hi}))
			}
		}
	}
	return out
}

// noOpGroups returns each `(?:…)` group inside a word that carries neither a
// top-level alternation nor a quantifier. Such a group cannot affect what the
// pattern matches — `Apr(?:il)` is exactly `April` — so it is either dead
// syntax or, far more often, a `?` that was dropped.
func noOpGroups(pat string) []string {
	var out []string
	rs := []rune(pat)

	for i := 0; i+2 < len(rs); i++ {
		if rs[i] == '\\' {
			i++
			continue
		}
		if !(rs[i] == '(' && rs[i+1] == '?' && rs[i+2] == ':') {
			continue
		}
		end, alt := scanGroup(rs, i+3)
		if end < 0 || alt {
			continue
		}
		if end+1 < len(rs) && strings.ContainsRune("?*+{", rs[end+1]) {
			continue // quantified, so it is doing work
		}
		if end == i+3 {
			continue // an empty group is a different problem
		}
		// A dropped `?` leaves a group inside a word: `Apr(?:il)`. A group
		// standing on its own is a wrapper, which a generator writes freely.
		inWord := (i > 0 && isWordChar(rs[i-1]) && !escaped(rs, i-1)) ||
			(end+1 < len(rs) && isWordChar(rs[end+1]))
		if !inWord {
			continue
		}
		out = append(out, string(rs[i:end+1]))
		i = end
	}
	return out
}

// scanGroup walks from the first rune of a group body to its closing paren,
// reporting whether a `|` appeared at the body's own nesting level. It returns
// -1 if the group is unterminated.
func scanGroup(rs []rune, start int) (int, bool) {
	depth, inClass := 0, false
	hasAlt := false
	for i := start; i < len(rs); i++ {
		switch {
		case rs[i] == '\\':
			i++
		case inClass:
			if rs[i] == ']' {
				inClass = false
			}
		case rs[i] == '[':
			inClass = true
		case rs[i] == '(':
			depth++
		case rs[i] == ')':
			if depth == 0 {
				return i, hasAlt
			}
			depth--
		case rs[i] == '|' && depth == 0:
			hasAlt = true
		}
	}
	return -1, hasAlt
}

// hasQuantifiedGroup reports whether pat contains a `(…)` group followed by a
// quantifier — the idiom whose absence elsewhere in the same rule makes a no-op
// group look like a slip.
//
// Every group is examined, nested ones included: the case this exists for is
// `(?:Jan(?:uary)?|…|Apr(?:il)|…)`, where the corroborating `?` lives on an
// inner group and the outer one carries nothing. Skipping a matched group's
// body would step straight over the evidence.
func hasQuantifiedGroup(pat string) bool {
	rs := []rune(pat)
	for i := 0; i < len(rs); i++ {
		switch {
		case rs[i] == '\\':
			i++
		case rs[i] == '(':
			body := i + 1
			if body+1 < len(rs) && rs[body] == '?' && rs[body+1] == ':' {
				body += 2
			}
			if end, _ := scanGroup(rs, body); end >= 0 &&
				end+1 < len(rs) && strings.ContainsRune("?*+{", rs[end+1]) {
				return true
			}
		}
	}
	return false
}

// maxLiteralRun returns the length of the longest run of literal characters in
// pat — text that must appear verbatim for it to match. Character classes,
// escapes, and regex structure contribute nothing, so a pattern built only from
// `[a-zA-Z]+`, `\w`, and `.` scores 0 and matches essentially anything.
func maxLiteralRun(pat string) int {
	best, cur := 0, 0
	flush := func() {
		if cur > best {
			best = cur
		}
		cur = 0
	}

	rs := []rune(pat)
	for i := 0; i < len(rs); i++ {
		c := rs[i]
		switch {
		case c == '\\':
			i++
			flush()
		case c == '[':
			flush()
			for i < len(rs) && rs[i] != ']' {
				if rs[i] == '\\' {
					i++
				}
				i++
			}
		case strings.ContainsRune("()|^$.", c):
			flush()
		case strings.ContainsRune("?*+{}", c):
			// The preceding literal is optional or repeatable, so it is not
			// guaranteed text; drop it from the run rather than counting it.
			if cur > 0 {
				cur--
			}
			flush()
		default:
			cur++
		}
	}
	flush()
	return best
}
