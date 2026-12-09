//go:build !vale_noconvert

package lint

import (
	"strings"

	"github.com/vale-cli/vale/v3/internal/rstgo"
)

// rstOptions is how Vale reads reStructuredText: the flags in rstArgs, plus
// the Sphinx fallbacks for the configuration's `[sphinx]` section.
func (l *Linter) rstOptions() rstgo.Options {
	code := map[string]bool{}
	for name := range sphinxCode {
		code[name] = true
	}
	for _, name := range l.Manager.Config.SphinxNames("CodeDirectives") {
		code[strings.ToLower(name)] = true
	}
	prose := map[string]bool{}
	for name := range sphinxProse {
		prose[name] = true
	}
	for _, name := range l.Manager.Config.SphinxNames("ProseRoles") {
		prose[strings.ToLower(name)] = true
	}

	return rstgo.Options{
		ReportLevel:         5,
		HaltLevel:           5,
		LinkStylesheet:      true,
		NoFileInsertion:     true,
		TocBacklinks:        "none",
		NoFootnoteBacklinks: true,
		NoSectionNumbering:  true,
		// A section is a level under the title, as in every other format.
		InitialHeaderLevel: 2,
		UnknownDirective: func(name string) rstgo.DirectiveFallback {
			norm := strings.ToLower(name)
			if code[norm] || strings.HasPrefix(norm, "auto") {
				return rstgo.DirectiveLiteral
			}
			return rstgo.DirectiveProse
		},
		UnknownRole: func(name string) rstgo.RoleFallback {
			base := strings.ToLower(name)
			base = base[strings.LastIndexByte(base, ':')+1:]
			switch {
			case sphinxTargeted[base]:
				return rstgo.RoleReference
			case prose[base]:
				return rstgo.RoleText
			}
			return rstgo.RoleLiteral
		},
	}
}

// convertRST converts one document to the body of its HTML.
func (l *Linter) convertRST(text string) (string, error) {
	return l.convertRSTLines(text, false)
}

// convertRSTLines is convertRST with each block's line on it, when lines
// is set: for a text whose lines are the file's.
func (l *Linter) convertRSTLines(text string, lines bool) (string, error) {
	opts := l.rstOptions()
	opts.SourceLines = lines
	html, err := rstgo.Convert([]byte(text), opts)
	if err != nil {
		return "", err
	}
	return rstBody(string(html)), nil
}
