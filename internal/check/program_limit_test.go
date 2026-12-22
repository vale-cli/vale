package check

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/vale-cli/tengo/v2"

	rx "github.com/vale-cli/vale/v3/internal/regex"
)

func textFunc(t *testing.T, name string) tengo.CallableFunc {
	t.Helper()
	text := moduleMap("text").GetBuiltinModule("text")
	fn, ok := text.Attrs[name].(*tengo.UserFunction)
	if !ok {
		t.Fatalf("text.%s is not a function", name)
	}
	return fn.Value
}

// The text module's searches cannot be stopped part-way, so a large one is
// given up on, and a pattern past any use is refused.
func TestTextSearchRunsOutOfTime(t *testing.T) {
	searchLimit = 20 * time.Millisecond
	t.Cleanup(func() { searchLimit = rx.MatchLimit })

	match := textFunc(t, "re_match")
	pattern := &tengo.String{Value: strings.Repeat(`(?:a?){1000}`, 20) + "b"}
	subject := &tengo.String{Value: strings.Repeat("a", 20000)}

	start := time.Now()
	_, err := match(pattern, subject)
	failed := (*rx.MatchError)(nil)
	if !errors.As(err, &failed) || !failed.TimedOut() {
		t.Fatalf("got %v, want a search out of time", err)
	}
	if took := time.Since(start); took > 2*time.Second {
		t.Errorf("gave up after %v", took)
	}

	huge := &tengo.String{Value: strings.Repeat(`(?:a?){1000}`, 300) + "b"}
	if _, err = match(huge, subject); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("got %v, want the pattern refused", err)
	}

	if got, merr := match(&tengo.String{Value: `a+b`}, &tengo.String{Value: "xaab"}); merr != nil || got != tengo.TrueValue {
		t.Errorf("an ordinary search: %v, %v", got, merr)
	}
}

func TestScriptStringsAreHeldToALimit(t *testing.T) {
	repeat := textFunc(t, "repeat")
	if _, err := repeat(&tengo.String{Value: "x"}, &tengo.Int{Value: maxScriptString + 1}); err == nil {
		t.Error("a string past the limit was built")
	}
}

// A script nested past what the parser has stack for is refused: running
// out of stack ends the process, and no error is returned from that.
func TestScriptShape(t *testing.T) {
	for _, src := range []string{
		"x := " + strings.Repeat("(", 1000000) + "1" + strings.Repeat(")", 1000000),
		"x := " + strings.Repeat("[", 5000) + strings.Repeat("]", 5000),
		"x := " + strings.Repeat("!", 5000) + "true",
		"x := `" + strings.Repeat("a", maxScript) + "`",
	} {
		if _, err := compileProgram([]byte(src), nil, nil); err == nil {
			t.Errorf("%.20s: not refused", src)
		}
	}
	ok := "x := " + strings.Repeat("(", 50) + "1" + strings.Repeat(")", 50) + "\nmatches := []\n"
	if _, err := compileProgram([]byte(ok), nil, nil); err != nil {
		t.Errorf("an ordinary script: %v", err)
	}

	// A module that is a table of words, as large as a package ships.
	table := "x := {\n" + strings.Repeat("\"abandonment\": \"N\",\n", 200000) + "\"last\": \"N\"}\nmatches := []\n"
	if _, err := compileProgram([]byte(table), nil, nil); err != nil {
		t.Errorf("a table of %d bytes: %v", len(table), err)
	}
}

// An array doubled until it is past the limit is the script's error.
func TestScriptArraysAreHeldToALimit(t *testing.T) {
	p, err := compileProgram([]byte("a := [0]\nfor i := 0; i < 26; i++ { a = a + a }\nmatches := []\n"), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = p.run(5*time.Second, nil); err == nil || !strings.Contains(err.Error(), "array size limit") {
		t.Fatalf("got %v, want the array refused", err)
	}
}
