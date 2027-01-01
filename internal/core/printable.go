package core

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// Printable returns s with its control characters written out, as `\x1b`
// is for an escape. Text from a document is printed through it, so that a
// terminal shows those characters and does not act on them. Tabs and line
// breaks stay as they are.
func Printable(s string) string {
	at := controlAt(s)
	if at < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	b.WriteString(s[:at])
	for i := at; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		switch {
		case r == utf8.RuneError && size == 1:
			// A byte of no character: the 8-bit controls are among them.
			if s[i] < 0xA0 {
				fmt.Fprintf(&b, `\x%02x`, s[i])
			} else {
				b.WriteByte(s[i])
			}
		case isControl(r) && r < 0x80:
			fmt.Fprintf(&b, `\x%02x`, r)
		case isControl(r):
			fmt.Fprintf(&b, `\u%04x`, r)
		default:
			b.WriteString(s[i : i+size])
		}
		i += size
	}
	return b.String()
}

func isControl(r rune) bool {
	switch {
	case r == '\t' || r == '\n' || r == '\r':
		return false
	case r < 0x20 || r == 0x7F:
		return true
	}
	return r >= 0x80 && r < 0xA0
}

// controlAt is the offset of the first character of s that Printable
// writes out, or -1.
func controlAt(s string) int {
	for i := 0; i < len(s); {
		c := s[i]
		if c < 0x80 {
			if isControl(rune(c)) {
				return i
			}
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		if isControl(r) || (r == utf8.RuneError && size == 1 && c < 0xA0) {
			return i
		}
		i += size
	}
	return -1
}
