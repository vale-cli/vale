package lint

import (
	"index/suffixarray"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/nlp"
)

func TestSubInplace(t *testing.T) {
	cases := []struct {
		desc     string
		ctx      string
		sub      string
		want     string
		expected bool
	}{
		{
			desc:     "simple word",
			ctx:      "the quick fox",
			sub:      "quick",
			want:     "the @@@@@ fox",
			expected: true,
		},
		{
			desc:     "only first occurrence",
			ctx:      "foo foo", //nolint:dupword // intentional repeat
			sub:      "foo",
			want:     "@@@ foo",
			expected: true,
		},
		{
			desc:     "not found",
			ctx:      "hello",
			sub:      "world",
			want:     "hello",
			expected: false,
		},
		{
			desc:     "whole context equals sub",
			ctx:      "/",
			sub:      "/",
			want:     "@",
			expected: true,
		},
		{
			desc:     "repeated symbols (see #1099)",
			ctx:      "////",
			sub:      "////",
			want:     "@@@@",
			expected: true,
		},
		{
			desc:     "newlines are preserved",
			ctx:      "a\nb",
			sub:      "a\nb",
			want:     "@\n@",
			expected: true,
		},
		{
			desc:     "multi-byte runes are preserved",
			ctx:      "café",
			sub:      "café",
			want:     "@@@é",
			expected: true,
		},
	}

	for _, c := range cases {
		t.Run(c.desc, func(t *testing.T) {
			buf := []byte(c.ctx)

			found := subInplace(buf, c.sub, '@')
			if found != c.expected {
				t.Fatalf("found = %v; want %v", found, c.expected)
			}

			if got := string(buf); got != c.want {
				t.Fatalf("result = %q; want %q", got, c.want)
			}

			// The mask is length-preserving: positions in the context must
			// remain stable so that later lookups still line up.
			if len(buf) != len(c.ctx) {
				t.Fatalf("length changed: got %d, want %d", len(buf), len(c.ctx))
			}
		})
	}
}

// TestSubInplaceReadOnlyBacking guards against the regression in #1099, where
// the walker aliased a (potentially read-only) string backing array and then
// wrote to it. newWalker now copies the content, so the buffer handed to
// subInplace is always writable -- even when f.Content is a constant.
func TestSubInplaceReadOnlyBacking(t *testing.T) {
	const constContent = "////" // lives in the binary's read-only data.

	buf := []byte(constContent)
	if !subInplace(buf, constContent, '@') {
		t.Fatal("expected a match")
	}

	if string(buf) != "@@@@" {
		t.Fatalf("result = %q; want %q", string(buf), "@@@@")
	}
}

func TestScopeSafe(t *testing.T) {
	cases := map[string]bool{
		"title":           true,
		"admonitionblock": true,
		"sect-level1":     true,
		"h2":              true,
		"":                false,
		"a.b":             false, // `.` separates scope parts
		"a&b":             false, // `&` combines them
		"~a":              false, // `~` negates one
	}
	for in, want := range cases {
		if got := scopeSafe(in); got != want {
			t.Errorf("scopeSafe(%q) = %v, want %v", in, got, want)
		}
	}
}

func TestWalkerClasses(t *testing.T) {
	tests := []struct {
		name string
		cls  []string
		want []string
	}{
		{"none", []string{"", ""}, nil},
		{"one", []string{"", "title"}, []string{"title"}},
		{"multi-valued", []string{"admonitionblock note"}, []string{"admonitionblock", "note"}},
		{"repeats collapse", []string{"title", "title"}, []string{"title"}},
		{"unsafe dropped", []string{"a.b good"}, []string{"good"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := &walker{clsHistory: tt.cls}
			got := w.classes()
			if len(got) != len(tt.want) {
				t.Fatalf("classes() = %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("classes() = %v, want %v", got, tt.want)
				}
			}
		})
	}
}

// An element's attributes are masked out of the context, but not the source
// bytes its own text still has to find. An autolink writes the URL once and
// the parser reports it twice -- as `href` and as text -- so masking the
// attribute first sent the text's search to the next copy of that URL, wherever
// in the document it happened to be. See #847.
func TestWalkerFlush(t *testing.T) {
	const src = "http://github.com here\nand http://github.com there\n"

	tests := []struct {
		name    string
		src     string
		pending [][]string
		text    string
		want    string
	}{
		{
			name:    "autolink keeps its own bytes",
			pending: [][]string{{"http://github.com"}},
			text:    "http://github.com",
			want:    "http://github.com here\nand http://github.com there\n",
		},
		{
			name:    "a link target is masked",
			pending: [][]string{{"http://github.com"}},
			text:    "read this",
			want:    "@@@@@@@@@@@@@@@@@ here\nand http://github.com there\n",
		},
		{
			name:    "no text of its own",
			pending: [][]string{{"http://github.com"}},
			text:    "",
			want:    "@@@@@@@@@@@@@@@@@ here\nand http://github.com there\n",
		},
		// A link target is masked by whichever of its forms the source
		// holds; a form that isn't there is never masked word by word. See
		// #1218.
		{
			name:    "an encoded target is masked as written",
			src:     "see [a b](a%20b.md) and a b here\n",
			pending: [][]string{{"a%20b.md", "a b.md"}},
			text:    "a b",
			want:    "see [a b](@@@@@@@@) and a b here\n",
		},
		{
			name:    "a spaced target is masked by its decoded form",
			src:     "see [a b](<a b.md>) and a b here\n",
			pending: [][]string{{"a%20b.md", "a b.md"}},
			text:    "a b",
			want:    "see [a b](<@@@@@@>) and a b here\n",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			text := tt.src
			if text == "" {
				text = src
			}
			w := &walker{context: []byte(text), pending: tt.pending}

			w.flush(tt.text)

			if got := w.getCtx(); got != tt.want {
				t.Errorf("flush(%q) left %q, want %q", tt.text, got, tt.want)
			}
			if w.pending != nil {
				t.Errorf("pending = %v, want nil", w.pending)
			}
		})
	}
}

// The index must answer exactly what a scan of the masked context answers,
// as masks accumulate: the first occurrence still present, or none.
func TestFirstMatchesScan(t *testing.T) {
	src := strings.Repeat("Click **Click here** to continue. Übung macht den Meister. ", 40) +
		"a\n\nb\n\nx y z\n" + strings.Repeat("the end of the line\n", 20)
	w := &walker{context: []byte(src), index: suffixarray.New([]byte(src))}

	needles := []string{"Click", "Click here", "Übung", "Meister.", "the", "line", "x y z", "nope", "", "\n\n"}
	check := func(step string) {
		ctx := string(w.context)
		for _, n := range needles {
			if got, want := w.first(n), strings.Index(ctx, n); got != want {
				t.Fatalf("%s: first(%q) = %d, want %d", step, n, got, want)
			}
		}
	}

	check("before masking")
	for i := 0; i < 60; i++ {
		for _, n := range []string{"Click here", "Click", "Übung macht den Meister.", "the end", "line"} {
			w.sub(n)
			check("after masking " + n)
		}
	}
}

// A walker with an index and one without place the same lines.
func TestAdvanceWithIndexMatchesScan(t *testing.T) {
	src := strings.Repeat("one two three\n\nfour five\n\n", 30)
	plain := &walker{context: []byte(src)}
	indexed := &walker{context: []byte(src), index: suffixarray.New([]byte(src))}

	for i := 0; i < 30; i++ {
		for _, text := range []string{"one two three", "four five", "six"} {
			a, b := plain.advance(text), indexed.advance(text)
			if a != b {
				t.Fatalf("advance(%q) = %d with index, %d without", text, b, a)
			}
			if a >= 0 {
				plain.idx, indexed.idx = a, a
			}
			plain.reset()
			indexed.reset()
			plain.append(text)
			indexed.append(text)
		}
	}
}

// A block whose lines wrap into indented or quoted source lines is placed
// by runs, one per line, and the first copy found is its own, not a later
// unindented copy of the same text.
func TestWrappedRuns(t *testing.T) {
	ctx := "- The item opens. The report was\n  generated last night.\n\nThe report was\ngenerated last night.\n"
	text := "The report was\ngenerated last night."

	runs, end := wrappedRuns(text, ctx, 0)
	want := []nlp.Run{{At: 0, Src: 18, N: 14}, {At: 15, Src: 35, N: 21}}
	if !reflect.DeepEqual(runs, want) || end != 56 {
		t.Fatalf("wrappedRuns = %v, %d; want %v, 56", runs, end, want)
	}
	for _, r := range runs {
		if got := ctx[r.Src : r.Src+r.N]; got != text[r.At:r.At+r.N] {
			t.Errorf("run %v places %q", r, got)
		}
	}

	quoted := "> The report was\n> generated last night.\n"
	runs, _ = wrappedRuns(text, quoted, 0)
	if wantQuoted := []nlp.Run{{At: 0, Src: 2, N: 14}, {At: 15, Src: 19, N: 21}}; !reflect.DeepEqual(runs, wantQuoted) {
		t.Errorf("quoted: wrappedRuns = %v, want %v", runs, wantQuoted)
	}

	// A line that ends in a space the text doesn't keep is still its own,
	// and not the later copy written without one. See #1249.
	spaced := "A `foo`. \nSee [widget](x.md).\nSee widget again.\n"
	runs, end = wrappedRuns(".\nSee ", spaced, 0)
	if wantSpaced := []nlp.Run{{At: 0, Src: 7, N: 1}, {At: 2, Src: 10, N: 4}}; !reflect.DeepEqual(runs, wantSpaced) || end != 14 {
		t.Errorf("spaced: wrappedRuns = %v, %d; want %v, 14", runs, end, wantSpaced)
	}

	if runs, _ = wrappedRuns("not here\nat all", ctx, 0); runs != nil {
		t.Errorf("absent text was placed: %v", runs)
	}
}

// A run that wraps inside a list item is mapped where it is, not to a later
// copy outside the item, and the cursor stops there. See #1227.
func TestMapRunWrapped(t *testing.T) {
	ctx := "- Hello there. This is some text,\n  and this is some more.\n\nMore text, unrelated,\nand yet more.\n"
	raw := ",\nand"

	w := &walker{context: []byte(ctx)}
	w.mapRun(5, raw)

	want := []nlp.Run{{At: 5, Src: 32, N: 1}, {At: 7, Src: 36, N: 3}}
	if !reflect.DeepEqual(w.spans, want) {
		t.Fatalf("spans = %v, want %v", w.spans, want)
	}
	if w.srcCursor != 39 {
		t.Errorf("srcCursor = %d, want 39", w.srcCursor)
	}

	w.mapRun(0, "More text")
	if w.spans[len(w.spans)-1].Src != 60 {
		t.Errorf("the run after the list item was placed at %d, want 60", w.spans[len(w.spans)-1].Src)
	}
}

// A run the converter rewrote is mapped by its words, so a match in it is
// placed where the word is rather than wherever the text first appears.
func TestMapWords(t *testing.T) {
	cases := []struct {
		desc string
		ctx  string
		raw  string
		want []nlp.Run
	}{
		{
			desc: "a role reduced to its title",
			ctx:  "Wrap in :ref:`rsp-only <c>` block.",
			raw:  "Wrap in rsp-only block.",
			want: []nlp.Run{{At: 0, Src: 0, N: 4}, {At: 5, Src: 5, N: 2}, {At: 8, Src: 14, N: 8}, {At: 17, Src: 28, N: 6}},
		},
		{
			desc: "an escape leaves the letters around it mapped",
			ctx:  "Files (\\*.in.rst) with rsp",
			raw:  "Files (*.in.rst) with rsp",
			want: []nlp.Run{
				{At: 0, Src: 0, N: 5}, {At: 6, Src: 6, N: 1}, {At: 7, Src: 8, N: 1},
				{At: 8, Src: 9, N: 1}, {At: 9, Src: 10, N: 2}, {At: 11, Src: 12, N: 1},
				{At: 12, Src: 13, N: 3}, {At: 15, Src: 16, N: 1}, {At: 17, Src: 18, N: 4},
				{At: 22, Src: 23, N: 3},
			},
		},
		{
			desc: "rewritten punctuation leaves its word mapped",
			ctx:  "a ``quoted'' word---here",
			raw:  "a “quoted” word—here",
			want: []nlp.Run{
				{At: 0, Src: 0, N: 1}, {At: 2, Src: 2, N: 1}, {At: 3, Src: 3, N: 1},
				{At: 4, Src: 3, N: 1}, {At: 5, Src: 4, N: 6}, {At: 11, Src: 10, N: 1},
				{At: 12, Src: 11, N: 1}, {At: 13, Src: 11, N: 1}, {At: 15, Src: 13, N: 4},
				{At: 19, Src: 17, N: 3}, {At: 22, Src: 20, N: 4},
			},
		},
		{
			desc: "an accented letter spans its command",
			ctx:  "Montr\\'eal and na\\\"{\\i}ve",
			raw:  "Montréal and naïve",
			want: []nlp.Run{
				{At: 0, Src: 0, N: 5}, {At: 5, Src: 5, N: 1}, {At: 6, Src: 7, N: 1},
				{At: 7, Src: 8, N: 2}, {At: 10, Src: 11, N: 3}, {At: 14, Src: 15, N: 2},
				{At: 16, Src: 17, N: 1}, {At: 17, Src: 22, N: 1}, {At: 18, Src: 23, N: 2},
			},
		},
		{
			desc: "punctuation on a later line belongs to another run",
			ctx:  "<a>x</a> The word\n<a>y</a>] next",
			raw:  "] The word",
			want: []nlp.Run{{At: 2, Src: 9, N: 3}, {At: 6, Src: 13, N: 4}},
		},
		{
			desc: "an escaped character is found past its backslash",
			ctx:  "R\\&D,",
			raw:  "R&D,",
			want: []nlp.Run{{At: 0, Src: 0, N: 1}, {At: 1, Src: 2, N: 1}, {At: 2, Src: 3, N: 1}, {At: 3, Src: 4, N: 1}},
		},
	}

	for _, tc := range cases {
		w := &walker{}
		w.mapWords(0, tc.raw, tc.ctx)
		if !reflect.DeepEqual(w.spans, tc.want) {
			t.Errorf("%s:\n got: %v\nwant: %v", tc.desc, w.spans, tc.want)
		}
	}
}

// An id is masked where its format writes one: reStructuredText gives a
// directive its id as the `:name:` option, and a target as `.. _id:`.
func TestOpensID(t *testing.T) {
	for _, tc := range []struct {
		ext, ctx, id string
		want         bool
	}{
		{".rst", ".. figure:: a.png\n   :name: phy-delay\n", "phy-delay", true},
		{".rst", ".. _phy-delay:\n", "phy-delay", true},
		{".rst", "The phy-delay is long.\n", "phy-delay", false},
		{".adoc", "   :name: phy-delay\n", "phy-delay", false},
		{".org", ":CUSTOM_ID: phy-delay\n", "phy-delay", true},
	} {
		w := &walker{ext: tc.ext}
		if got := w.opensID(tc.ctx, strings.Index(tc.ctx, tc.id)); got != tc.want {
			t.Errorf("%s %q: got %v, want %v", tc.ext, tc.ctx, got, tc.want)
		}
	}
}

// A quotation's later blocks take its tag from the containers still open
// around them. See #1251.
func TestScopeTagsInsideQuotation(t *testing.T) {
	w := &walker{}
	w.enclose("blockquote", "", "")
	w.addTag("p", "", "")
	if got := w.scopeTags(); !slices.Equal(got, []string{"blockquote", "p"}) {
		t.Errorf("got %v", got)
	}

	// The first block already has it, and it isn't added twice.
	w.tagHistory = []string{"blockquote", "p"}
	if got := w.scopeTags(); !slices.Equal(got, []string{"blockquote", "p"}) {
		t.Errorf("got %v", got)
	}

	w.unclose("blockquote")
	w.tagHistory = []string{"p"}
	if got := w.scopeTags(); !slices.Equal(got, []string{"p"}) {
		t.Errorf("after the quotation closes, got %v", got)
	}
}
