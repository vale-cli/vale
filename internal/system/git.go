package system

import (
	"strings"
	"unicode"
)

// IsGitDir reports whether a file system may take name for `.git`: some
// ignore case, a trailing dot or space, or a character that isn't shown.
func IsGitDir(name string) bool {
	name, _, _ = strings.Cut(name, ":")
	name = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
	name = strings.ToLower(strings.TrimRight(name, ". "))
	return name == ".git" || name == "git~1"
}
