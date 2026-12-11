package mcp

import (
	"strings"

	"github.com/vale-cli/vale/v3/internal/system"
)

// Token shadowing: a token that can never fire because an earlier one in the
// same list already matches everywhere it would.
//
// check/existence.go joins tokens with `|` into a single alternation, and
// Vale's regexp2 is a backtracking engine, so alternatives are tried
// left-to-right and the first to match wins. `\bwe\b` listed before
// `we'(?:ve|re)` therefore consumes "we" inside "we've" and the later token
// never gets its turn.
//
// Rather than reason about that, this asks the engine. A token is reported
// dead only when linting the text it matches produces identical alerts with
// and without it — which is a demonstration, not an inference.
//
// The soundness condition is that the expansion be *exact*: the complete,
// finite set of strings the token matches. expandExact bails on anything it
// cannot enumerate (classes, `+`, `*`, `.`, `\w`), so a token is either
// enumerated precisely or skipped entirely. Never guessed at.

const (
	// maxShadowTokens skips lists large enough that the pairwise scan stops
	// being cheap. Those already draw the cost model's big-list finding.
	maxShadowTokens = 40
	// maxExpansions bounds one token's enumeration; beyond it, treat the token
	// as not exactly expandable.
	maxExpansions = 16
)

type shadowResult struct {
	Token     string // the token that never fires
	Shadow    string // the earlier token that starves it
	Duplicate bool   // the two are the same token, not merely overlapping
}

// findShadowedTokens returns the tokens in `tokens` that cannot fire.
func findShadowedTokens(fs *system.MemFS, extends string, tokens []string) []shadowResult {
	// Only `existence` joins a bare token list into one alternation this way.
	// substitution/consistency map keys to replacements, where a shadowed key
	// is a different (and less clear-cut) question.
	if extends != "existence" || len(tokens) < 2 || len(tokens) > maxShadowTokens {
		return nil
	}

	expanded := make([][]string, len(tokens))
	for i, t := range tokens {
		expanded[i], _ = expandExact(t)
	}

	var out []shadowResult
	for j := 1; j < len(tokens); j++ {
		if len(expanded[j]) == 0 {
			continue // not exactly enumerable, so nothing can be proven
		}
		for i := 0; i < j; i++ {
			if len(expanded[i]) == 0 {
				continue
			}
			dup, prefix := relation(expanded[i], expanded[j])
			if dup {
				// Identical tokens need no engine call to be redundant.
				out = append(out, shadowResult{Token: tokens[j], Shadow: tokens[i], Duplicate: true}) //nolint:gosec // i < j < len(tokens)
				break
			}
			if !prefix {
				continue
			}
			// A candidate on paper. Confirm against the engine before claiming it.
			if tokenIsDead(fs, tokens, j, expanded[j]) {
				out = append(out, shadowResult{Token: tokens[j], Shadow: tokens[i]}) //nolint:gosec // i < j < len(tokens)
				break
			}
		}
	}
	return out
}

// relation reports whether two expansions are identical sets, or whether some
// string in `earlier` is a proper prefix of one in `later` — the shape that can
// starve the later token under leftmost-first alternation.
func relation(earlier, later []string) (bool, bool) {
	if len(earlier) == len(later) {
		same := true
		set := map[string]bool{}
		for _, s := range earlier {
			set[s] = true
		}
		for _, s := range later {
			if !set[s] {
				same = false
				break
			}
		}
		if same {
			return true, false
		}
	}
	for _, e := range earlier {
		for _, l := range later {
			if e != l && strings.HasPrefix(l, e) {
				return false, true
			}
		}
	}
	return false, false
}

// tokenIsDead lints each string the token matches, with the full token list and
// with that token removed, and reports whether the two agree everywhere. If
// they do, the token contributed nothing on the only inputs it can match.
func tokenIsDead(fs *system.MemFS, tokens []string, idx int, examples []string) bool {
	without := make([]string, 0, len(tokens)-1)
	without = append(without, tokens[:idx]...)
	without = append(without, tokens[idx+1:]...)
	if len(without) == 0 {
		return false
	}

	for _, ex := range examples {
		full, err := lintTokenList(fs, tokens, ex)
		if err != nil {
			return false // can't demonstrate it, so don't claim it
		}
		trimmed, err := lintTokenList(fs, without, ex)
		if err != nil {
			return false
		}
		added, removed := diffAlerts(full, trimmed)
		if len(added) > 0 || len(removed) > 0 {
			return false
		}
	}
	return true
}

// lintTokenList runs a synthetic existence rule over one string.
func lintTokenList(fs *system.MemFS, tokens []string, text string) ([]diffAlert, error) {
	var b strings.Builder
	b.WriteString("extends: existence\nmessage: \"%s\"\nlevel: warning\ntokens:\n")
	for _, t := range tokens {
		b.WriteString("  - '")
		b.WriteString(strings.ReplaceAll(t, "'", "''"))
		b.WriteString("'\n")
	}

	byPath, err := alertsFor(fs, b.String(), map[string]string{"probe.md": text})
	if err != nil {
		return nil, err
	}
	return byPath["probe.md"], nil
}

// expandExact enumerates every string a pattern matches, or reports false when
// the pattern is not a finite, enumerable set. Only literal text, `(?:a|b)`
// alternation, top-level `|`, and `?` on a group or character are understood;
// anything else — a class, `+`, `*`, `.`, `\w`, an anchor, a lookaround —
// makes the pattern inexact and is refused outright.
func expandExact(pat string) ([]string, bool) {
	pat = strings.TrimSpace(pat)
	if pat == "" {
		return nil, false
	}
	// Bound by the rune count, not len(pat): a token containing any multi-byte
	// character (a curly quote, an em dash) has more bytes than runes, and
	// passing the byte length as the end index reads past the slice.
	rs := []rune(pat)
	out, ok := expandSeq(rs, 0, len(rs))
	if !ok || len(out) == 0 || len(out) > maxExpansions {
		return nil, false
	}
	return out, true
}

// expandSeq expands rs[start:end], which may contain top-level alternation.
func expandSeq(rs []rune, start, end int) ([]string, bool) {
	// Split on top-level `|` first.
	depth := 0
	for i := start; i < end; i++ {
		switch rs[i] {
		case '\\':
			i++
		case '(':
			depth++
		case ')':
			depth--
		case '|':
			if depth == 0 {
				left, ok1 := expandSeq(rs, start, i)
				right, ok2 := expandSeq(rs, i+1, end)
				if !ok1 || !ok2 {
					return nil, false
				}
				return append(left, right...), true
			}
		}
	}

	results := []string{""}
	for i := start; i < end; i++ {
		var pieces []string

		switch {
		case rs[i] == '\\':
			if i+1 >= end {
				return nil, false
			}
			c := rs[i+1]
			// Only escapes that stand for themselves are enumerable; a class
			// shorthand like \w or an anchor like \b is not.
			if isLiteralEscape(c) {
				pieces = []string{string(c)}
				i++
			} else {
				return nil, false
			}

		case rs[i] == '(':
			if !(i+2 < end && rs[i+1] == '?' && rs[i+2] == ':') {
				return nil, false // capturing or flag group: not handled
			}
			closes, _ := scanGroup(rs, i+3)
			if closes < 0 || closes >= end {
				return nil, false
			}
			inner, ok := expandSeq(rs, i+3, closes)
			if !ok {
				return nil, false
			}
			pieces = inner
			i = closes

		case strings.ContainsRune("[]{}*+.^$", rs[i]):
			return nil, false

		default:
			pieces = []string{string(rs[i])}
		}

		// An immediately following `?` makes the piece optional.
		if i+1 < end && rs[i+1] == '?' {
			pieces = append(pieces, "")
			i++
		}

		results = cross(results, pieces)
		if len(results) > maxExpansions {
			return nil, false
		}
	}
	return results, true
}

func cross(prefixes, pieces []string) []string {
	out := make([]string, 0, len(prefixes)*len(pieces))
	for _, p := range prefixes {
		for _, s := range pieces {
			out = append(out, p+s)
		}
	}
	return out
}

// isLiteralEscape reports whether `\c` simply means the character c.
func isLiteralEscape(c rune) bool {
	return strings.ContainsRune(`.\+*?()[]{}|^$/'"-`, c)
}
