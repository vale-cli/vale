package code

import (
	"bytes"
	"regexp"
)

// DelimitedComments finds source's comments by their delimiters, for a
// language whose grammar isn't installed, and returns them as GetComments
// does. patterns are the language's entry in core.CommentsByNormedExt.
func DelimitedComments(source []byte, lang *Language, patterns map[string]string) []Comment {
	inline := regexp.MustCompile(patterns["inline"])
	blockStart := regexp.MustCompile(patterns["blockStart"])
	blockEnd := regexp.MustCompile(patterns["blockEnd"])
	qe := NewQueryEngine(nil, lang)

	var comments []Comment
	open, openRow, openCol := -1, 0, 0
	at := 0
	for row, line := range bytes.SplitAfter(source, []byte("\n")) {
		text := bytes.TrimRight(line, "\r\n")
		switch {
		case open >= 0:
			if loc := blockEnd.FindIndex(text); loc != nil {
				end := at + loc[1]
				comments = append(comments, qe.comment(source, string(source[open:end]), open, openRow, openCol, end, "", "", "", true, false))
				open = -1
			}
		case inline.Match(text):
			loc := inline.FindIndex(text)
			comments = append(comments, qe.comment(source, string(text[loc[0]:loc[1]]), at+loc[0], row, loc[0], at+loc[1], "", "", "", true, false))
		case blockStart.Match(text):
			loc := blockStart.FindIndex(text)
			if end := blockEnd.FindIndex(text[loc[0]+1:]); end != nil {
				// Opened and closed on one line.
				stop := loc[0] + 1 + end[1]
				comments = append(comments, qe.comment(source, string(text[loc[0]:stop]), at+loc[0], row, loc[0], at+stop, "", "", "", true, false))
			} else {
				open, openRow, openCol = at+loc[0], row, loc[0]
			}
		}
		at += len(line)
	}
	return finish(comments, lang)
}
