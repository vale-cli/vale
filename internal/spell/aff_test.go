package spell

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestParseFlagsASCII(t *testing.T) {
	dc := dictConfig{Flag: "ASCII"}
	flags := dc.parseFlags("ABC")
	if len(flags) != 3 || flags[0] != "A" || flags[1] != "B" || flags[2] != "C" {
		t.Errorf("ASCII parseFlags(%q) = %v, want [A B C]", "ABC", flags)
	}
}

func TestParseFlagsNum(t *testing.T) {
	dc := dictConfig{Flag: "num"}
	flags := dc.parseFlags("14308,10482,4720")
	if len(flags) != 3 || flags[0] != "14308" || flags[1] != "10482" || flags[2] != "4720" {
		t.Errorf("num parseFlags(%q) = %v, want [14308 10482 4720]", "14308,10482,4720", flags)
	}
}

func TestParseFlagsLong(t *testing.T) {
	dc := dictConfig{Flag: "long"}
	flags := dc.parseFlags("AABB")
	if len(flags) != 2 || flags[0] != "AA" || flags[1] != "BB" {
		t.Errorf("long parseFlags(%q) = %v, want [AA BB]", "AABB", flags)
	}
}

func TestParseFlagsUTF8(t *testing.T) {
	dc := dictConfig{Flag: "UTF-8"}
	flags := dc.parseFlags("AğB")
	if len(flags) != 3 || flags[0] != "A" || flags[1] != "ğ" || flags[2] != "B" {
		t.Errorf("UTF-8 parseFlags(%q) = %v, want [A ğ B]", "AğB", flags)
	}
}

func TestFlagNumAffixParsing(t *testing.T) {
	// Minimal FLAG num AFF file
	affContent := `SET UTF-8
FLAG num

SFX 100 N 1
SFX 100 0 ler .

SFX 200 N 1
SFX 200 0 in .
`
	aff, err := newDictConfig(strings.NewReader(affContent))
	if err != nil {
		t.Fatalf("newDictConfig error: %v", err)
	}

	if aff.Flag != "num" {
		t.Errorf("Flag = %q, want %q", aff.Flag, "num")
	}

	// Check that affix 100 exists with "ler" suffix
	a100, ok := aff.AffixMap["100"]
	if !ok {
		t.Fatal("AffixMap missing flag 100")
	}
	if len(a100.Rules) != 1 || a100.Rules[0].AffixText != "ler" {
		t.Errorf("flag 100 rules = %v, want [{ler}]", a100.Rules)
	}

	// Check that affix 200 exists with "in" suffix
	a200, ok := aff.AffixMap["200"]
	if !ok {
		t.Fatal("AffixMap missing flag 200")
	}
	if len(a200.Rules) != 1 || a200.Rules[0].AffixText != "in" {
		t.Errorf("flag 200 rules = %v, want [{in}]", a200.Rules)
	}
}

func TestNoSuggestLongFlag(t *testing.T) {
	// French dictionaries declare `FLAG long` and use `--` as the NOSUGGEST
	// flag. This previously failed to parse ("NOSUGGEST stanza had more than
	// one flag"). See #862.
	affContent := `SET UTF-8
FLAG long
NOSUGGEST --

SFX Aa Y 1
SFX Aa 0 s .
`
	aff, err := newDictConfig(strings.NewReader(affContent))
	if err != nil {
		t.Fatalf("newDictConfig error: %v", err)
	}
	if aff.NoSuggestFlag != "--" {
		t.Errorf("NoSuggestFlag = %q, want %q", aff.NoSuggestFlag, "--")
	}
	if _, ok := aff.AffixMap["Aa"]; !ok {
		t.Error("AffixMap missing long flag 'Aa'")
	}
}

func TestFlagNumExpand(t *testing.T) {
	affContent := `SET UTF-8
FLAG num

SFX 100 N 1
SFX 100 0 ler .

SFX 200 N 1
SFX 200 0 in .
`
	aff, err := newDictConfig(strings.NewReader(affContent))
	if err != nil {
		t.Fatalf("newDictConfig error: %v", err)
	}

	// "belge/100,200" should expand to: belge, belgeler, belgein
	words, err := aff.expand("belge/100,200", nil)
	if err != nil {
		t.Fatalf("expand error: %v", err)
	}

	expected := map[string]bool{"belge": true, "belgeler": true, "belgein": true}
	for _, w := range words {
		if !expected[w] {
			t.Errorf("unexpected word %q in expansion", w)
		}
		delete(expected, w)
	}
	for w := range expected {
		t.Errorf("missing expected word %q", w)
	}
}

func TestFlagNumGoSpellReader(t *testing.T) {
	affContent := `SET UTF-8
FLAG num

SFX 100 N 1
SFX 100 0 ler .

SFX 200 N 1
SFX 200 0 nin .
`
	dicContent := `2
belge/100,200
sistem/100,200
`

	gs, err := newGoSpellReader(
		strings.NewReader(affContent),
		strings.NewReader(dicContent),
	)
	if err != nil {
		t.Fatalf("newGoSpellReader error: %v", err)
	}

	tests := []struct {
		word string
		want bool
	}{
		{"belge", true},
		{"belgeler", true},
		{"belgenin", true},
		{"sistem", true},
		{"sistemler", true},
		{"sistemnin", true},
		{"bilinmeyen", false},
	}

	for _, tt := range tests {
		got := gs.spell(tt.word)
		if got != tt.want {
			t.Errorf("spell(%q) = %v, want %v", tt.word, got, tt.want)
		}
	}
}

// TestDanishDictionary covers the three parsing bugs exposed by the
// stavekontrolden.dk Danish dictionary (see #1065):
//
//  1. Affixes that carry their own continuation flags (e.g. `t/34,22`) must
//     have those flags stripped from the generated word.
//  2. Space-separated morphological fields (e.g. `coitus/10,39,31 al:coituum`)
//     must be stripped so they don't corrupt FLAG num parsing.
//  3. A single malformed entry (e.g. `/34 st:coitus`, flags but no word) must
//     not abort the whole dictionary, which would flag every word.
func TestDanishDictionary(t *testing.T) {
	affContent := `SET UTF-8
FLAG num

SFX 1 Y 1
SFX 1 0 t/34,22 e

SFX 34 Y 1
SFX 34 0 s .
`
	// Mirrors the real file: space-separated morphology, plus a malformed
	// orphan-slash entry split off from its word.
	dicContent := `3
stave/1,34 al:stave
coituum
/34 st:coitus
`

	gs, err := newGoSpellReader(
		strings.NewReader(affContent),
		strings.NewReader(dicContent),
	)
	if err != nil {
		t.Fatalf("newGoSpellReader error: %v", err)
	}

	tests := []struct {
		word string
		want bool
	}{
		{"stave", true},   // base word, morphology stripped
		{"stavet", true},  // SFX 1 with continuation flags stripped
		{"stavets", true}, // SFX 1, then its continuation into SFX 34
		{"staves", true},  // SFX 34
		{"coituum", true}, // word before the malformed line still loaded
		{"thtis", false},  // a genuine misspelling is still caught
	}

	for _, tt := range tests {
		if got := gs.spell(tt.word); got != tt.want {
			t.Errorf("spell(%q) = %v, want %v", tt.word, got, tt.want)
		}
	}
}

func TestASCIFlagBackwardCompatibility(t *testing.T) {
	// Original ASCII flag format must still work
	affContent := `SET UTF-8

SFX A N 1
SFX A 0 s .

SFX B N 1
SFX B 0 ed .
`
	dicContent := `1
test/AB
`

	gs, err := newGoSpellReader(
		strings.NewReader(affContent),
		strings.NewReader(dicContent),
	)
	if err != nil {
		t.Fatalf("newGoSpellReader error: %v", err)
	}

	tests := []struct {
		word string
		want bool
	}{
		{"test", true},
		{"tests", true},
		{"tested", true},
		{"testing", false},
	}

	for _, tt := range tests {
		got := gs.spell(tt.word)
		if got != tt.want {
			t.Errorf("spell(%q) = %v, want %v", tt.word, got, tt.want)
		}
	}
}

func TestCompoundSegmentation(t *testing.T) {
	// A dictionary that enables affix-flag compounding should accept words
	// that split into flagged dictionary segments (e.g. German
	// "Funktionswert"). See #848.
	dic := "3\nfoo/A\nbar/A\nbaz\n"

	withFlags := "SET UTF-8\nCOMPOUNDFLAG A\nCOMPOUNDMIN 2\n"
	gs, err := newGoSpellReader(strings.NewReader(withFlags), strings.NewReader(dic))
	if err != nil {
		t.Fatal(err)
	}
	if !gs.spell("foobar") {
		t.Error("expected 'foobar' (foo+bar) to be accepted as a compound")
	}
	if gs.spell("fooqux") {
		t.Error("expected 'fooqux' (qux not a word) to be rejected")
	}
	if gs.spell("foobaz") {
		t.Error("expected 'foobaz' (baz has no compound flag) to be rejected")
	}

	// Without compound flags, no segmentation happens (English behavior).
	noFlags := "SET UTF-8\n"
	gs2, err := newGoSpellReader(strings.NewReader(noFlags), strings.NewReader(dic))
	if err != nil {
		t.Fatal(err)
	}
	if gs2.spell("foobar") {
		t.Error("expected 'foobar' to be rejected when compounding is disabled")
	}
}

func TestConditionlessAffixRule(t *testing.T) {
	// OpenTaal's Dutch dictionary writes affix rules without the (optional)
	// condition field, e.g. `SFX CA 0 /CaCp`. A 4-field rule must not be
	// mistaken for a header and parsed as a cross-product flag ("CrossProduct
	// is not Y or N: got 0"). See #776.
	aff := "SET UTF-8\nFLAG long\nSFX Xx Y 1\nSFX Xx 0 s\n"
	dic := "1\nkat/Xx\n"

	gs, err := newGoSpellReader(strings.NewReader(aff), strings.NewReader(dic))
	if err != nil {
		t.Fatalf("newGoSpellReader error: %v", err)
	}
	if !gs.spell("kat") {
		t.Error("expected base word 'kat' to be recognized")
	}
	if !gs.spell("kats") {
		t.Error("expected suffixed 'kats' (conditionless SFX rule) to be recognized")
	}
}

// TestContinuationCycleTerminates covers an .aff file whose affix class
// continues to itself. Nothing in the format forbids it, and following it
// faithfully would not terminate, so expansion is bounded -- the point of the
// test is that loading finishes at all and still recognizes the forms the
// bound does allow.
func TestContinuationCycleTerminates(t *testing.T) {
	affContent := `SET UTF-8
FLAG num

SFX 1 Y 1
SFX 1 0 s/1 .
`
	dicContent := `1
loop/1
`

	done := make(chan *goSpell, 1)
	go func() {
		gs, err := newGoSpellReader(
			strings.NewReader(affContent),
			strings.NewReader(dicContent),
		)
		if err != nil {
			t.Error(err)
			done <- nil
			return
		}
		done <- gs
	}()

	select {
	case gs := <-done:
		if gs == nil {
			return
		}
		for _, w := range []string{"loop", "loops"} {
			if !gs.spell(w) {
				t.Errorf("spell(%q) = false, want true", w)
			}
		}
	case <-time.After(10 * time.Second):
		t.Fatal("expansion did not terminate on a self-continuing affix class")
	}
}

// A `.aff` is data Vale is handed, so a COMPOUNDMIN it cannot use must not
// reach the code that treats it as a length.
func TestCompoundMinIsBounded(t *testing.T) {
	tests := map[string]int{
		"COMPOUNDMIN 4":                   4,
		"COMPOUNDMIN 1":                   1,
		"COMPOUNDMIN 0":                   defaultCompoundMin,
		"COMPOUNDMIN -1":                  defaultCompoundMin,
		"COMPOUNDMIN 9223372036854775807": defaultCompoundMin,
	}

	for line, want := range tests {
		aff, err := newDictConfig(strings.NewReader(line))
		if err != nil {
			t.Errorf("%q: %v", line, err)
			continue
		}
		if aff.CompoundMin != want {
			t.Errorf("%q: CompoundMin = %d, want %d", line, aff.CompoundMin, want)
		}
	}
}

// A number too large to represent is refused outright, as any other
// unparseable COMPOUNDMIN already was.
func TestCompoundMinRejectsUnparseable(t *testing.T) {
	for _, line := range []string{
		"COMPOUNDMIN 99999999999999999999",
		"COMPOUNDMIN four",
	} {
		if _, err := newDictConfig(strings.NewReader(line)); err == nil {
			t.Errorf("%q: expected an error", line)
		}
	}
}

// A COMPOUNDRULE count only preallocates, so a wild one must not be able to
// ask for an enormous allocation.
func TestCompoundRuleCapacityIsBounded(t *testing.T) {
	aff, err := newDictConfig(strings.NewReader("COMPOUNDRULE 9223372036854775807"))
	if err != nil {
		t.Fatalf("parsing: %v", err)
	}
	if cap(aff.CompoundRule) > maxCompoundRules {
		t.Errorf("capacity = %d, want <= %d", cap(aff.CompoundRule), maxCompoundRules)
	}
}

// A dictionary's BREAK rules let a word pass when each piece does. See
// #1165.
func TestBreakRules(t *testing.T) {
	dic := "2\nfoo\nbar\n"
	load := func(aff string) *goSpell {
		t.Helper()
		gs, err := newGoSpellReader(strings.NewReader(aff), strings.NewReader(dic))
		if err != nil {
			t.Fatal(err)
		}
		return gs
	}

	plain := load("SET UTF-8\nBREAK 1\nBREAK -\nWORDCHARS -\n")
	for word, want := range map[string]bool{
		"foo-bar":     true,
		"foo-bar-foo": true, // split more than once
		"foo-qux":     false,
		"qux-bar":     false,
		"-foo":        false, // an interior rule needs both sides
		"foo-":        false,
		"foo--bar":    false,
	} {
		if got := plain.spell(word); got != want {
			t.Errorf("BREAK -: spell(%q) = %v, want %v", word, got, want)
		}
	}

	anchored := load("SET UTF-8\nBREAK 2\nBREAK ^-\nBREAK -$\n")
	for word, want := range map[string]bool{
		"-foo":    true,
		"foo-":    true,
		"-foo-":   true,
		"foo-bar": false, // no interior rule
		"-":       false,
	} {
		if got := anchored.spell(word); got != want {
			t.Errorf("anchored BREAK: spell(%q) = %v, want %v", word, got, want)
		}
	}

	// No BREAK line means Hunspell's defaults: `-`, `^-`, and `-$`.
	defaults := load("SET UTF-8\n")
	for word, want := range map[string]bool{
		"foo-bar": true, "-foo": true, "foo-": true, "foo-qux": false, "-": false,
	} {
		if got := defaults.spell(word); got != want {
			t.Errorf("default BREAK: spell(%q) = %v, want %v", word, got, want)
		}
	}

	// `BREAK 0` declares that there are none.
	none := load("SET UTF-8\nBREAK 0\n")
	if none.spell("foo-bar") {
		t.Error("expected 'foo-bar' to be rejected under BREAK 0")
	}
}

func TestBreakRulesParse(t *testing.T) {
	tests := map[string][]string{
		"BREAK 0":                    nil,
		"BREAK 2\nBREAK -\nBREAK ^-": {"-", "^-"},
		"BREAK -\nBREAK --":          {"-", "--"}, // count is optional
		"BREAK 1\nBREAK 3":           {"3"},       // only the first number is a count
	}
	for src, want := range tests {
		aff, err := newDictConfig(strings.NewReader(src))
		if err != nil {
			t.Errorf("%q: %v", src, err)
			continue
		}
		if strings.Join(aff.Break, ",") != strings.Join(want, ",") {
			t.Errorf("%q: Break = %q, want %q", src, aff.Break, want)
		}
	}
	if _, err := newDictConfig(strings.NewReader("BREAK")); err == nil {
		t.Error("expected a bare BREAK line to be rejected")
	}
}

// A directive the reader does not implement is recorded once, so a caller
// can tell a dictionary that loaded from one that loaded faithfully.
func TestUnsupportedDirectivesAreRecorded(t *testing.T) {
	affContent := `# a comment line
SET UTF-8
COMPLEXPREFIXES
MAP 2
MAP uü
COMPLEXPREFIXES
TRY esianrtolcdugmphbyfvkwzESIANRTOLCDUGMPHBYFVKWZ'

SFX A Y 1
SFX A 0 s .
`
	aff, err := newDictConfig(strings.NewReader(affContent))
	if err != nil {
		t.Fatalf("newDictConfig error: %v", err)
	}

	want := []string{"COMPLEXPREFIXES", "MAP"}
	if !reflect.DeepEqual(aff.Ignored, want) {
		t.Errorf("Ignored = %v, want %v", aff.Ignored, want)
	}
}

// The count on a .dic's first line only sizes the tables, so a missing or
// wrong one still loads every entry.
func TestDicCountIsAHint(t *testing.T) {
	for _, header := range []string{"2", "1", "", "x", "999999999"} {
		gs, err := newGoSpellReader(strings.NewReader("SET UTF-8\n"), strings.NewReader(header+"\nCeph\nJsonnet\n"))
		if err != nil {
			t.Fatalf("header %q: %v", header, err)
		}
		for _, word := range []string{"Ceph", "Jsonnet"} {
			if !gs.spell(word) {
				t.Errorf("header %q: spell(%q) = false", header, word)
			}
		}
	}
}

// Affixes that take nothing off a word give reverseSet a new string for
// each one at every step; it stops at maxReverse of them.
func TestReverseSetIsBounded(t *testing.T) {
	var aff strings.Builder
	aff.WriteString("SET UTF-8\nSFX A Y 40\n")
	for i := range 40 {
		fmt.Fprintf(&aff, "SFX A %c%c 0/A .\n", 'a'+i%26, 'a'+i/26)
	}
	cfg, err := newDictConfig(strings.NewReader(aff.String()))
	if err != nil {
		t.Fatal(err)
	}
	cfg.buildIndex()
	if n := len(cfg.reverseSet("wurld", false)); n > maxReverse+1 {
		t.Errorf("followed %d strings, want at most %d", n, maxReverse)
	}
}
