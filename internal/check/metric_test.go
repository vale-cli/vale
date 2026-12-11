package check

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/vale-cli/vale/v3/internal/nlp"
)

// A formula is substituted into the boilerplate, so one carrying its own
// parentheses could read as several statements. Only a single expression is a
// formula this rule can evaluate.
func TestEvalMathRejectsNonExpressions(t *testing.T) {
	notExpressions := []string{
		// Closes the substitution's parenthesis and reopens it, so what
		// arrives is three statements rather than one expression.
		"0); for { } ; x := (0",
		"0); x := 1; y := (0",
		// A statement rather than an expression.
		"x := 1",
	}

	for _, expr := range notExpressions {
		t.Run(expr, func(t *testing.T) {
			_, err := evalMath(context.Background(), expr, map[string]interface{}{})
			if err == nil {
				t.Fatalf("%q was accepted", expr)
			}
			if strings.Contains(err.Error(), "deadline") {
				t.Errorf("%q was evaluated and then timed out; it should have "+
					"been refused before that: %v", expr, err)
			}
		})
	}
}

// The formulas that ship with Vale have to keep working, including the
// multi-line ones and the ones calling into `math`.
func TestEvalMathAcceptsRealFormulas(t *testing.T) {
	params := map[string]interface{}{
		"words": 100.0, "sentences": 10.0, "syllables": 150.0,
		"long_words": 20.0, "polysyllabic_words": 5.0, "characters": 500.0,
	}

	formulas := []string{
		"words / sentences",
		"(words / sentences) + ((long_words * 100) / words)",
		"(0.39 * (words / sentences)) + (11.8 * (syllables / words)) - 15.59",
		"1.0430 * math.sqrt((polysyllabic_words * 30.0) / sentences) + 3.1291",
		// The block-scalar forms arrive with surrounding whitespace.
		"\n  words / sentences\n",
	}

	for _, expr := range formulas {
		t.Run(strings.TrimSpace(expr), func(t *testing.T) {
			if _, err := evalMath(context.Background(), expr, params); err != nil {
				t.Errorf("rejected a valid formula: %v", err)
			}
		})
	}
}

// `condition` is substituted the same way, after the computed value, so it
// needs the same check.
func TestEvalMathGuardsTheConditionPath(t *testing.T) {
	// What Metric.Run builds: the result, then the rule's condition.
	good := "12.500000 > 10"
	if _, err := evalMath(context.Background(), good, map[string]interface{}{}); err != nil {
		t.Errorf("rejected a valid condition: %v", err)
	}

	bad := "12.500000 > 0); for { } ; x := (0"
	_, err := evalMath(context.Background(), bad, map[string]interface{}{})
	if err == nil {
		t.Fatal("a condition that is not a single expression was accepted")
	}
	if strings.Contains(err.Error(), "deadline") {
		t.Errorf("the condition was evaluated rather than refused: %v", err)
	}
}

// The check has to happen before evaluation. A formula stopped by the deadline
// was still evaluated, which is a slower answer and a worse message.
func TestEvalMathRejectsWithoutRunning(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), tengoTimeout)
	defer cancel()

	start := time.Now()
	if _, err := evalMath(ctx, "0); for { } ; x := (0", map[string]interface{}{}); err == nil {
		t.Fatal("expected the expression to be rejected")
	}

	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("took %s, so it was evaluated and timed out rather than refused",
			elapsed)
	}
}

// `round` is a function of the formula's own, since Tengo's math module
// stops at floor, ceil, and trunc.
func TestEvalMathRound(t *testing.T) {
	params := map[string]interface{}{"grade": 9.456}

	for _, tt := range []struct {
		expr string
		want float64
	}{
		{"round(grade)", 9},
		{"round(grade, 1)", 9.5},
		{"round(grade, 2)", 9.46},
		{"round(2.5)", 3},
		{"round(-2.5)", -3},
		{"round(words)", 0},
	} {
		t.Run(tt.expr, func(t *testing.T) {
			params["words"] = 0.0
			got, err := evalMath(context.Background(), tt.expr, params)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got %v, want %v", got, tt.want)
			}
		})
	}

	for _, expr := range []string{"round()", "round(1, 2, 3)", `round("x")`, `round(1, "x")`} {
		if _, err := evalMath(context.Background(), expr, params); err == nil {
			t.Errorf("%q was accepted", expr)
		}
	}
}

// A plain expression is answered as the script answers it, and anything
// else is left to the script.
func TestPlainMath(t *testing.T) {
	params := map[string]interface{}{"blank_before": 0.0, "first": 0.0, "__value__": 0.0, "words": 12.0}
	cases := []struct {
		expr string
		want interface{}
		ok   bool
	}{
		{"blank_before", 0.0, true},
		{"__value__ < 1.0 && first == 0.0", true, true},
		{"__value__ < 1.0 && first == 1.0", false, true},
		{"__value__ > 1.0 || words >= 12.0", true, true},
		{"__value__ != 2.0", true, true},
		{"__value__ < 1", nil, false},       // an integer: the script's to judge
		{"(words / 2.0) > 1.0", nil, false}, // arithmetic
		{"__value__ < 1.0 && round(words) > 1.0", nil, false},
		{"missing > 1.0", nil, false},
	}
	for _, c := range cases {
		got, ok := plainMath(c.expr, params)
		if ok != c.ok || (ok && got != c.want) {
			t.Errorf("%q: got %v, %v; want %v, %v", c.expr, got, ok, c.want, c.ok)
		}
	}
}

// A rule's formula and condition are compiled once, whatever each block's
// result is.
func TestMetricCompilesOnce(t *testing.T) {
	count := func() int {
		n := 0
		mathCache.Range(func(_, _ any) bool { n++; return true })
		return n
	}
	rule := Metric{Formula: "(words / sentences) + 0.5", Condition: "> 100 && result > 0"}

	var grown []int
	text := "One"
	for range 5 {
		text += " more word"
		if _, err := rule.Run(nlp.NewBlock("", text+".", "text"), nil, nil); err != nil {
			t.Fatal(err)
		}
		grown = append(grown, count())
	}
	if grown[len(grown)-1] != grown[0] {
		t.Errorf("compiled expressions after each block: %v", grown)
	}
}

// A formula with a comparison in it is the whole test; one without needs a
// condition or a bound to say when its number is a problem.
func TestMetricFormulaAsTest(t *testing.T) {
	if _, err := NewMetric(nil, baseCheck{"formula": "words"}, "r.yml"); err == nil {
		t.Error("a formula with nothing to test it by was accepted")
	}

	rule, err := NewMetric(nil, baseCheck{"formula": "words > 3"}, "r.yml")
	if err != nil {
		t.Fatal(err)
	}
	for text, want := range map[string]int{"One two three four five.": 1, "One two.": 0} {
		got, rerr := rule.Run(nlp.NewBlock("", text, "text"), nil, nil)
		if rerr != nil {
			t.Fatal(rerr)
		}
		if len(got) != want {
			t.Errorf("%q: %d alerts, want %d", text, len(got), want)
		}
	}
}

// A layout formula reads whole numbers as the decimals its counts are.
func TestDecimals(t *testing.T) {
	for in, want := range map[string]string{
		"blank_after < 1 && last == 0": "blank_after < 1.0 && last == 0.0",
		"indent != 2.0":                "indent != 2.0",
		"number != item - 1":           "number != item - 1.0",
		"heading_h2 > 10":              "heading_h2 > 10.0",
	} {
		if got := decimals(in); got != want {
			t.Errorf("decimals(%q) = %q, want %q", in, got, want)
		}
	}
}

// A sum on a side of a comparison, or a sum alone, is answered as the
// script answers it.
func TestPlainMathSums(t *testing.T) {
	params := map[string]interface{}{"heading_prev": 2.0, "heading_level": 4.0, "list_depth": 3.0, "indent": 6.0}
	for _, expr := range []string{
		"heading_prev > 0.0 && heading_level > heading_prev + 1.0",
		"heading_level > heading_prev + 2.0",
		"heading_level - heading_prev == 2.0",
		"list_depth * 2.0 != indent",
		"list_depth * 2.0 == indent",
		"list_depth * 2.0",
		"indent - list_depth",
		"indent + 0.5",
	} {
		got, ok := plainMath(expr, params)
		if !ok {
			t.Errorf("%q was left to the script", expr)
			continue
		}
		plainPlans.Store(expr, &plainPlan{})
		want, err := evalMath(context.Background(), expr, params)
		plainPlans.Delete(expr)
		if err != nil || got != want {
			t.Errorf("%q: got %v (%T); the script says %v (%T), %v", expr, got, got, want, want, err)
		}
	}
	for _, expr := range []string{"indent + list_depth * 2.0", "indent / 2.0", "indent + 1", "missing * 2.0"} {
		if _, ok := plainMath(expr, params); ok {
			t.Errorf("%q was answered without the script", expr)
		}
	}
}

// A count a block as written hasn't is 0 to a formula: a paragraph has no
// heading level, and a rule that names one still runs on it.
func TestMetricMissingLayoutCountIsZero(t *testing.T) {
	rule, err := NewMetric(nil, baseCheck{"formula": "heading_prev > 0 && heading_level > heading_prev + 1"}, "r.yml")
	if err != nil {
		t.Fatal(err)
	}
	blk := nlp.NewBlock("", "A paragraph.", "rawblock.md")
	blk.Layout = &nlp.Layout{}
	blk.Layout.Put(nlp.LayoutLine, 3)
	alerts, err := rule.Run(blk, nil, nil)
	if err != nil || len(alerts) != 0 {
		t.Fatalf("got %v, %v", alerts, err)
	}
}

func TestTableCellsPastAListMarker(t *testing.T) {
	for line, want := range map[string]int{
		"| a | b | c |":   3,
		"- | a | b | c |": 3,
		"  1. | a | b |":  2,
		"> - | a | b |":   2,
		"- a | b":         2,
		`| a \| b | c |`:  2,
	} {
		if got := tableCells(line); got != want {
			t.Errorf("%q: got %d, want %d", line, got, want)
		}
	}
}
