package mcp

import (
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

func TestExpandExact(t *testing.T) {
	cases := []struct {
		pat  string
		want []string
		ok   bool
	}{
		{`we`, []string{"we"}, true},
		{`we'(?:ve|re)`, []string{"we've", "we're"}, true},
		{`Jan(?:uary)?`, []string{"January", "Jan"}, true},
		{`foo|bar`, []string{"foo", "bar"}, true},
		{`e\.g\.`, []string{"e.g."}, true},
		{`(?:a|b)(?:c|d)`, []string{"ac", "ad", "bc", "bd"}, true},

		// Not finitely enumerable — must refuse rather than approximate.
		{`[a-z]+`, nil, false},
		{`\w+`, nil, false},
		{`a.c`, nil, false},
		{`ab*`, nil, false},
		{`\bwe\b`, nil, false},
		{`^start`, nil, false},
		{`(capturing)`, nil, false},
		{`(?i)case`, nil, false},
		{``, nil, false},
	}

	for _, c := range cases {
		got, ok := expandExact(c.pat)
		if ok != c.ok {
			t.Errorf("expandExact(%q) ok = %v, want %v (got %v)", c.pat, ok, c.ok, got)
			continue
		}
		if ok && strings.Join(got, ",") != strings.Join(c.want, ",") {
			t.Errorf("expandExact(%q) = %v, want %v", c.pat, got, c.want)
		}
	}
}

// The case found by hand in We.yml: `\bwe\b` already matches inside "we've",
// so the later, more specific token never gets its turn.
func TestShadowedTokenDetected(t *testing.T) {
	rule := "extends: existence\nmessage: x\nlevel: warning\nscope: sentence\ntokens:\n  - we\n  - \"we'(?:ve|re)\"\n"

	findings := auditFindings(t, map[string]string{"styles/Acme/We.yml": rule})
	var found *auditFinding
	for i := range findings {
		if findings[i].Check == checkShadowedToken {
			found = &findings[i]
		}
	}
	if found == nil {
		t.Fatalf("expected a shadowed-token finding; got %+v", findings)
	}
	if !strings.Contains(found.Reason, "we'(?:ve|re)") {
		t.Errorf("reason should name the dead token; got %q", found.Reason)
	}
	if !strings.Contains(found.Reason, "starved by") {
		t.Errorf("reason should name the token doing the starving; got %q", found.Reason)
	}
}

// Order is the whole point: the specific token first is correct and must stay
// silent, even though the same two tokens are involved.
func TestShadowedTokenOrderMatters(t *testing.T) {
	ok := "extends: existence\nmessage: x\nlevel: warning\nscope: sentence\ntokens:\n  - \"we'(?:ve|re)\"\n  - we\n"

	for _, f := range auditFindings(t, map[string]string{"styles/Acme/Ok.yml": ok}) {
		if f.Check == checkShadowedToken {
			t.Errorf("the specific token comes first here, so nothing is starved: %s", f.Reason)
		}
	}
}

func TestDuplicateTokenDetected(t *testing.T) {
	rule := "extends: existence\nmessage: x\nlevel: warning\nscope: sentence\ntokens:\n  - very\n  - really\n  - very\n"

	var found bool
	for _, f := range auditFindings(t, map[string]string{"styles/Acme/Dup.yml": rule}) {
		if f.Check == checkDuplicateToken && strings.Contains(f.Reason, "very") {
			found = true
		}
	}
	if !found {
		t.Errorf("a repeated token should be reported")
	}
}

// Independent tokens must not be flagged — this is the check most at risk of
// crying wolf, so pin the quiet case hard.
func TestShadowNoFalsePositives(t *testing.T) {
	files := map[string]string{
		// Unrelated words.
		"styles/Acme/A.yml": "extends: existence\nmessage: x\nlevel: warning\nscope: sentence\ntokens:\n  - very\n  - really\n  - quite\n",
		// Shared prefix, but neither starves the other: "cat" does not appear
		// inside "catalog" as a whole word.
		"styles/Acme/B.yml": "extends: existence\nmessage: x\nlevel: warning\nscope: sentence\ntokens:\n  - cat\n  - catalog\n",
		// Patterns that cannot be enumerated must be skipped, not guessed at.
		"styles/Acme/C.yml": "extends: existence\nmessage: x\nlevel: warning\nscope: sentence\ntokens:\n  - '[a-z]+ing'\n  - 'testing'\n",
		// substitution is a different shape and is out of scope for this check.
		"styles/Acme/D.yml": "extends: substitution\nmessage: x\nlevel: warning\nscope: sentence\nswap:\n  utilise: utilize\n  utilises: utilizes\n",
	}

	for _, f := range auditFindings(t, files) {
		if f.Check == checkShadowedToken || f.Check == checkDuplicateToken {
			t.Errorf("false positive on %s: [%s] %s", f.Rule, f.Check, f.Reason)
		}
	}
}

// A single token has nothing to be shadowed by, and an oversized list is
// skipped rather than scanned pairwise.
func TestShadowBounds(t *testing.T) {
	fs := system.NewMemFS()

	if got := findShadowedTokens(fs, "existence", []string{"only"}); got != nil {
		t.Errorf("a lone token cannot be shadowed; got %+v", got)
	}

	big := make([]string, maxShadowTokens+1)
	for i := range big {
		big[i] = "we"
	}
	if got := findShadowedTokens(fs, "existence", big); got != nil {
		t.Errorf("oversized lists should be skipped; got %d findings", len(got))
	}
}

// A token with any multi-byte character must not read past the rune slice.
// Real styles use curly quotes and dashes; passing len(pat) as the end index
// into []rune(pat) panicked on every one of them.
func TestExpandExactHandlesMultibyte(t *testing.T) {
	for _, pat := range []string{
		"don’t",           // curly apostrophe
		"em—dash",         // em dash
		"naïve",           // combining-ish
		"(?:don’t|won’t)", // multi-byte inside a group
		"café(?:s)?",      // multi-byte plus optional group
		"日本語",             // wholly non-ASCII
	} {
		func() {
			defer func() {
				if r := recover(); r != nil {
					t.Errorf("expandExact(%q) panicked: %v", pat, r)
				}
			}()
			expandExact(pat)
		}()
	}

	// And it must still expand them correctly, not just survive.
	got, ok := expandExact("don’t")
	if !ok || len(got) != 1 || got[0] != "don’t" {
		t.Errorf("expandExact(\"don’t\") = %v, %v; want the term itself", got, ok)
	}
	if forms, valid := expandExact("(?:don’t|won’t)"); !valid || len(forms) != 2 {
		t.Errorf("expandExact of a multi-byte alternation = %v, %v; want 2 forms", forms, valid)
	}
}
