package core

import (
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"

	"github.com/vale-cli/vale/v3/internal/glob"
	"github.com/vale-cli/vale/v3/internal/system"
)

// TestFileSuffixes name the YAML that holds a rule's test cases rather than a
// rule. `.yml` is the spelling Vale uses elsewhere and the one to document;
// `.yaml` is accepted so that a configuration written the other way still
// works.
//
// A rule's cases live beside it, which puts them inside the StylesPath: the
// loader that has to skip them and the runner that has to find them must agree
// on which is which. See #1122.
var TestFileSuffixes = []string{".test.yml", ".test.yaml"}

// IsTestFile reports whether a file name holds test cases rather than a rule.
func IsTestFile(name string) bool {
	for _, suffix := range TestFileSuffixes {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	return false
}

// RuleExtensions are the extensions a rule file may have, in order of
// preference: a rule written as both `Rule.yml` and `Rule.yaml` is read from
// `Rule.yml`. See #1217.
var RuleExtensions = []string{".yml", ".yaml"}

// HasRuleExt reports whether a file name ends in one of RuleExtensions.
func HasRuleExt(name string) bool {
	return slices.Contains(RuleExtensions, filepath.Ext(name))
}

// FindRuleFile returns the file that defines the rule at stem -- its path
// without an extension -- trying each of RuleExtensions in turn.
func FindRuleFile(fsys system.FS, stem string) (string, bool) {
	for _, ext := range RuleExtensions {
		if path := stem + ext; fsys.Exists(path) {
			return path, true
		}
	}
	return "", false
}

// CommentsByNormedExt determines what parts of a file we should lint -- e.g.,
// we only want to lint ; comments in a Clojure file.
//
// Deprecated: When possible, we now use tree-sitter grammars to determine the
// comment delimiters for a given file. See the `lint/code` package for more
// information.
//
// Only Clojure (no bundled grammar uses `;` comments) and PowerShell (a
// stand-in grammar would lose `<# #>` block interiors) remain here.
// CommentsByNormedExt is how each code format's comments are found when
// its tree-sitter grammar is not installed: the pattern of a line comment,
// and of a block comment's first and last lines. `$^` matches nothing, for
// a form the language lacks.
var CommentsByNormedExt = map[string]map[string]string{
	".clj": {
		"inline":     `(;+.+)`,
		"blockStart": `$^`,
		"blockEnd":   `$^`,
	},
	".ps1": {
		"inline":     `(#.+)`,
		"blockStart": `(<#.*)`,
		"blockEnd":   `(.*#>)`,
	},
	".c":     cStyleComments,
	".cpp":   cStyleComments,
	".cs":    cStyleComments,
	".go":    cStyleComments,
	".java":  cStyleComments,
	".js":    cStyleComments,
	".kt":    cStyleComments,
	".proto": cStyleComments,
	".qml":   cStyleComments,
	".rs":    cStyleComments,
	".ts":    cStyleComments,
	".css": {
		"inline":     `$^`,
		"blockStart": `(/\*.*)`,
		"blockEnd":   `(.*\*/)`,
	},
	".php": {
		"inline":     `((?://|#).+)`,
		"blockStart": `(/\*.*)`,
		"blockEnd":   `(.*\*/)`,
	},
	".ex": hashComments,
	".r":  hashComments,
	".py": {
		"inline":     `(#.+)`,
		"blockStart": `(^\s*["']{3}.*)`,
		"blockEnd":   `(.*["']{3}\s*$)`,
	},
	".rb": {
		"inline":     `(#.+)`,
		"blockStart": `(^=begin.*)`,
		"blockEnd":   `(^=end.*)`,
	},
	".jl": {
		"inline":     `(#.+)`,
		"blockStart": `(#=.*)`,
		"blockEnd":   `(.*=#)`,
	},
	".lua": {
		"inline":     `(--.+)`,
		"blockStart": `(--\[\[.*)`,
		"blockEnd":   `(.*\]\])`,
	},
	".hs": {
		"inline":     `(--.+)`,
		"blockStart": `(\{-.*)`,
		"blockEnd":   `(.*-\})`,
	},
}

// cStyleComments and hashComments are the two shapes most languages share.
var (
	cStyleComments = map[string]string{
		"inline":     `(//.+)`,
		"blockStart": `(/\*.*)`,
		"blockEnd":   `(.*\*/)`,
	}
	hashComments = map[string]string{
		"inline":     `(#.+)`,
		"blockStart": `$^`,
		"blockEnd":   `$^`,
	}
)

// FormatByExtension associates a file extension with its "normed" extension
// and its format (markup, code or text).
var FormatByExtension = map[string][]string{
	`\.(?:[rc]?py[3w]?|[Ss][Cc]onstruct)$`:     {".py", "code"},
	`\.(?:adoc|asciidoc|asc)$`:                 {".adoc", "markup"},
	`\.(?:clj|cljs|cljc|cljd)$`:                {".clj", "code"},
	`\.(?:cpp|cc|c|cp|cxx|c\+\+|h|hpp|h\+\+)$`: {".cpp", "code"},
	`\.(?:css)$`:                             {".css", "code"},
	`\.(?:cs|csx)$`:                          {".cs", "code"},
	`\.(?:dita)$`:                            {".dita", "markup"},
	`\.(?:ex|exs)$`:                          {".ex", "code"},
	`\.(?:go)$`:                              {".go", "code"},
	`\.(?:hs)$`:                              {".hs", "code"},
	`\.(?:html|htm|shtml|xhtml)$`:            {".html", "markup"},
	`\.(?:ipynb)$`:                           {".ipynb", "markup"},
	`\.(?:java|bsh)$`:                        {".java", "code"},
	`\.(?:jl)$`:                              {".jl", "code"},
	`\.(?:kt|kts)$`:                          {".kt", "code"},
	`\.(?:js|jsx|mjs|cjs)$`:                  {".js", "code"},
	`\.(?:lua)$`:                             {".lua", "code"},
	`\.(?:md|mdown|markdown|markdn|[Rr]md)$`: {".md", "markup"},
	`\.(?:mdx)$`:                             {".mdx", "markup"},
	`\.(?:mdoc|markdoc)$`:                    {".mdoc", "markup"},
	`\.(?:myst)$`:                            {".myst", "markup"},
	`\.(?:qdoc|qdocinc)$`:                    {".qdoc", "markup"},
	`\.(?:qmd)$`:                             {".qmd", "markup"},
	`\.(?:qml)$`:                             {".qml", "code"},
	`\.(?:org)$`:                             {".org", "markup"},
	`\.(?:php)$`:                             {".php", "code"},
	`\.(?:pl|pm|pod)$`:                       {".r", "code"},
	`\.(?:proto)$`:                           {".proto", "code"},
	`\.(?:ps1|psm1|psd1)$`:                   {".ps1", "code"},
	`\.(?:rb|Gemfile|Rakefile|Brewfile|gemspec)$`: {".rb", "code"},
	`\.(?:rs)$`:             {".rs", "code"},
	`\.(?:rst|rest)$`:       {".rst", "markup"},
	`\.(?:r|R)$`:            {".r", "code"},
	`\.(?:sass|scss|less)$`: {".c", "code"},
	`\.(?:scala|sbt)$`:      {".c", "code"},
	`\.(?:swift)$`:          {".c", "code"},
	`\.(?:tex|ltx|latex)$`:  {".tex", "markup"},
	`\.(?:ts|tsx|mts|cts)$`: {".ts", "code"},
	`\.(?:typ)$`:            {".typ", "markup"},
	`\.(?:txt)$`:            {".txt", "text"},
	`\.(?:xml|xsd)$`:        {".xml", "markup"},
	`\.(?:yaml|yml)$`:       {".yml", "data"},
	`\.(?:json)$`:           {".json", "data"},
	`\.(?:toml)$`:           {".toml", "data"},
}

// FormatFromExt takes a file extension and returns its [normExt, format]
// list, if supported.
func FormatFromExt(path string, mapping map[string]string) (string, string) {
	base := strings.Trim(filepath.Ext(path), ".")
	kind := getFormat("." + base)

	if format, found := formatFor(path, mapping); found {
		if kind == "code" && getFormat("."+format) == "markup" {
			// NOTE: This is a special case of embedded markup within code.
			return "." + format, "fragment"
		} else if kind == "data" && getFormat("."+format) == "markup" {
			// NOTE: This is a special case of embedded markup within data.
			//
			// Unlike code, data formats are *always* linted as a fragment with
			// the default format as plain text.
			return "." + format, "data"
		}
		base = format
	}

	base = "." + base
	if hit, ok := formatCache.Load(base); ok {
		f := hit.([2]string) //nolint:errcheck // only [2]string is stored
		return f[0], f[1]
	}
	for r, f := range FormatByExtension {
		m, _ := regexp.MatchString(r, base)
		if m {
			formatCache.Store(base, [2]string{f[0], f[1]})
			return f[0], f[1]
		}
	}

	formatCache.Store(base, [2]string{"unknown", "unknown"})
	return "unknown", "unknown"
}

// formatFor returns the format `[formats]` maps path to: by its extension,
// or by a key naming the file or a glob it matches.
func formatFor(path string, mapping map[string]string) (string, bool) {
	if format, found := mapping[strings.Trim(filepath.Ext(path), ".")]; found {
		return format, true
	}

	keys := make([]string, 0, len(mapping))
	for k := range mapping {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	name := filepath.Base(path)
	slashed := filepath.ToSlash(path)
	for _, k := range keys {
		if !strings.ContainsAny(k, "*?[{/") {
			if k == name {
				return mapping[k], true
			}
			continue
		}
		pat, err := glob.Compile(k)
		if err != nil {
			continue
		}
		if pat.Match(name) || pat.Match(slashed) {
			return mapping[k], true
		}
	}
	return "", false
}

// NormalizePath returns path with the extension `[formats]` maps it to, so
// that a section matches the format a file is read as.
func NormalizePath(path string, mapping map[string]string) string {
	format, found := formatFor(path, mapping)
	if !found {
		return path
	}
	return strings.TrimSuffix(path, filepath.Ext(path)) + "." + format
}

func getFormat(ext string) string {
	if hit, ok := kindCache.Load(ext); ok {
		return hit.(string) //nolint:errcheck // only strings are stored
	}
	kind := ""
	for r, f := range FormatByExtension {
		m, _ := regexp.MatchString(r, ext)
		if m {
			kind = f[1]
			break
		}
	}
	kindCache.Store(ext, kind)
	return kind
}

// formatCache and kindCache hold what each extension was found to be: it
// is asked for every block.
var formatCache, kindCache sync.Map

func GetNormedExt(ext string) string {
	for r, f := range FormatByExtension {
		m, _ := regexp.MatchString(r, ext)
		if m {
			return f[0]
		}
	}
	return ""
}
