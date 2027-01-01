package lint

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
)

func (l *Linter) lintMetadata(f *core.File) error {
	metadata := make(map[string]any)

	body, _, err := core.ParseFrontMatter(f.Content, &metadata)
	if err != nil {
		return l.unreadFrontMatter(f, err, true)
	}

	fm, fmErr := extractFrontMatter(f.Content, body)
	if fmErr != nil {
		return core.NewE201FromPosition(fmErr.Error(), f.Path, 1)
	}

	ignored := check.NewScope(l.Manager.Config.IgnoredScopes)
	if open := strings.TrimSpace(fm); !strings.HasPrefix(open, "+++") && !strings.HasPrefix(open, "---toml") {
		return l.lintFrontMatterValues(f, fm, ignored)
	}

	// TOML front matter is placed by searching for each value.
	for key, value := range metadata {
		if s, ok := value.(string); ok {
			i, _ := findBestLineBySubstring(fm, s)
			if i < 0 {
				continue
			}
			scope := "text.frontmatter." + key + f.RealExt

			block := nlp.NewLinedBlock(f.Content, s, scope, i-1)
			if ignored.Matches(block) {
				continue
			}

			lErr := l.lintBlock(f, block, len(f.Lines), 0, false)
			if lErr != nil {
				return lErr
			}
		}
	}

	return nil
}

// lintFrontMatterValues lints YAML or JSON front matter field by field,
// each placed by its scalar's position rather than by a text search, which
// found a value inside an earlier field that shared its prefix.
func (l *Linter) lintFrontMatterValues(f *core.File, fm string, ignored check.Scope) error {
	values, err := core.FrontMatterValues(fm, strings.Split(f.Content, "\n"))
	if err != nil {
		return l.unreadFrontMatter(f, err, false)
	}

	kept := values[:0]
	for _, v := range values {
		if !ignored.Matches(nlp.Block{Scope: "text." + v.Scope + f.RealExt}) {
			kept = append(kept, v)
		}
	}

	// The values are linted in the file's place; the body follows, so what
	// they change is put back.
	normed, meta := f.NormedExt, f.MetaScope
	err = l.lintScopedValues(f, kept)
	f.NormedExt, f.MetaScope = normed, meta
	return err
}

// decodeLine is the line a decoder's error names, and the text before the
// message itself.
var decodeLine = regexp.MustCompile(`^(?:yaml|toml): line (\d+)(?: \([^)]*\))?: `)

// unreadFrontMatter answers front matter that can't be decoded: the page is
// still linted, without its fields. With `--no-skip` it's an error.
//
// The decoder counts lines from the one after the opening delimiter when
// inner is set, and from the top of the file otherwise.
func (l *Linter) unreadFrontMatter(f *core.File, err error, inner bool) error {
	lines := strings.Split(f.Content, "\n")
	first := 0
	for first < len(lines)-1 && strings.TrimSpace(lines[first]) == "" {
		first++
	}
	last := first + 1
	for last < len(lines) && !slices.Contains([]string{"---", "+++", ";;;", "}"}, strings.TrimSpace(lines[last])) {
		last++
	}

	// Lines count from 1: the opening delimiter is on first+1, and the
	// fields run to the line numbered last.
	why, at := err.Error(), first+1
	if m := decodeLine.FindStringSubmatch(why); m != nil {
		n, _ := strconv.Atoi(m[1])
		if at, why = n, why[len(m[0]):]; inner {
			at += first + 1
		}
		// Decoders place some errors a line late: keep to the fields.
		at = max(first+2, min(at, last))
	}

	if l.Manager.Config.NoSkip() {
		return core.NewE201FromPosition(why, f.Path, at)
	}
	core.Warn(fmt.Sprintf("%s:%d: the front matter can't be read, so its fields aren't linted: %s",
		core.DisplayPath(f.Path), at, why))
	return nil
}

func extractFrontMatter(file, body string) (string, error) {
	if body == "" {
		// A page that is only front matter: all of it.
		return file, nil
	}
	startIndex := strings.Index(file, body)
	if startIndex == -1 {
		return "", fmt.Errorf("body not found in the file")
	}
	return file[:startIndex], nil
}
