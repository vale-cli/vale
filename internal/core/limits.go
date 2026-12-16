package core

import "errors"

const (
	// maxExprNesting is how deep an expression's brackets may go, and
	// maxExprClosures how deep its `{...}` may: each one inside another
	// multiplies how many times the innermost runs.
	maxExprNesting  = 64
	maxExprClosures = 2
)

// CheckExpr refuses an expression nested too deeply to compile or to run
// in a time worth waiting for.
func CheckExpr(src string) error {
	var open []byte
	braces := 0
	for i := 0; i < len(src); i++ {
		switch c := src[i]; c {
		case '"', '\'', '`':
			for i++; i < len(src) && src[i] != c; i++ {
				if src[i] == '\\' && c != '`' {
					i++
				}
			}
		case '(', '[', '{':
			open = append(open, c)
			if c == '{' {
				braces++
			}
			if len(open) > maxExprNesting {
				return errors.New("the expression is nested too deeply")
			}
			if braces > maxExprClosures {
				return errors.New("the expression nests `{...}` more than two deep")
			}
		case ')', ']', '}':
			if n := len(open); n > 0 {
				if open[n-1] == '{' {
					braces--
				}
				open = open[:n-1]
			}
		}
	}
	return nil
}
