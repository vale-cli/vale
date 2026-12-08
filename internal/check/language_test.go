package check

import (
	"reflect"
	"testing"

	"github.com/jdkato/prose/v3/strcase"
)

func TestAsExceptions(t *testing.T) {
	got := asExceptions([]string{"*******", "Knoten", "C++", "(", "String"})
	want := []string{"Knoten", `C\+\+`, "String"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("asExceptions = %q, want %q", got, want)
	}

	// The exceptions must compile into the converter's pattern.
	sc := strcase.NewSentenceConverter(strcase.UsingVocab(got))
	if out := sc.Convert("Nutze C++ für Knoten"); out != "Nutze C++ für Knoten" {
		t.Errorf("Convert = %q", out)
	}
}
