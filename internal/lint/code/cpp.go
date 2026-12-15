package code

import (
	"regexp"

	"github.com/vale-cli/vale/v3/internal/core"
)

func Cpp() *Language {
	return &Language{
		Delims:    regexp.MustCompile(`//[/!]?|/\*[*!]?|\*/`),
		Prefix:    cStylePrefix,
		Grammar:   "cpp",
		DocMark:   doxygenMark,
		Queries:   []core.Scope{{Name: "", Expr: "(comment) @comment", Type: ""}},
		Padding:   doxygenStyle,
		Directive: cDirective,
	}
}
