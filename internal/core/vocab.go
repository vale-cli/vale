package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	rx "github.com/vale-cli/vale/v3/internal/regex"
	"github.com/vale-cli/vale/v3/internal/spell"
	"github.com/vale-cli/vale/v3/internal/system"
)

// vocabFiles are the names a YAML vocabulary may have.
var vocabFiles = []string{"vocab.yml", "vocab.yaml"}

// vocabEntry is one item of a YAML vocabulary's `accept` or `reject` list:
// a term, or a term mapped to its options.
type vocabEntry struct {
	term string
	opts vocabOptions
	line int
}

// vocabOptions change how an entry's term is matched and used. An entry maps
// to the name of one, a list of them, or each with true or false.
type vocabOptions struct {
	Ignorecase, Regex, NoSuggest bool
}

var vocabKeys = []string{"ignorecase", "regex", "nosuggest"}

// read fills e from an item of a list.
func (e *vocabEntry) read(node *yaml.Node) error {
	node = resolveAlias(node)
	e.line = node.Line
	switch {
	case node.Kind == yaml.ScalarNode:
		e.term = node.Value
		return nil
	case node.Kind != yaml.MappingNode || len(node.Content) != 2:
		return &vocabError{line: node.Line, msg: "an entry is a term, or a term mapped to its options"}
	}

	key, value := node.Content[0], resolveAlias(node.Content[1])
	e.term = key.Value
	switch value.Kind { //nolint:exhaustive // the rest is the error below
	case yaml.ScalarNode:
		if value.Tag == nullTag {
			return nil
		} else if on := e.opts.named(value.Value); on != nil {
			*on = true
			return nil
		}
		return &vocabError{line: value.Line, msg: fmt.Sprintf(
			"'%s' maps to '%s', but a vocabulary entry maps to options; for a replacement, use a substitution rule",
			key.Value, value.Value)}
	case yaml.SequenceNode:
		for _, item := range value.Content {
			on := e.opts.named(item.Value)
			if on == nil {
				return unknownOption(item)
			}
			*on = true
		}
		return nil
	case yaml.MappingNode:
		for i := 0; i+1 < len(value.Content); i += 2 {
			k, v := value.Content[i], resolveAlias(value.Content[i+1])
			into := e.opts.named(k.Value)
			if into == nil {
				return unknownOption(k)
			}
			if err := v.Decode(into); err != nil {
				return &vocabError{line: v.Line, msg: fmt.Sprintf(
					"'%s' is true or false, not '%s'", k.Value, v.Value)}
			}
		}
		return nil
	}
	return &vocabError{line: value.Line, msg: fmt.Sprintf("'%s' should map to its options", key.Value)}
}

// named returns the option called name, or nil.
func (o *vocabOptions) named(name string) *bool {
	switch name {
	case "ignorecase":
		return &o.Ignorecase
	case "regex":
		return &o.Regex
	case "nosuggest":
		return &o.NoSuggest
	}
	return nil
}

func unknownOption(node *yaml.Node) error {
	return &vocabError{line: node.Line, msg: fmt.Sprintf(
		"'%s' isn't a vocabulary option; expected %s", node.Value, strings.Join(vocabKeys, ", "))}
}

const nullTag = "!!null"

// resolveAlias returns the node an alias stands for, or node itself.
func resolveAlias(node *yaml.Node) *yaml.Node {
	if node.Kind == yaml.AliasNode {
		return node.Alias
	}
	return node
}

type vocabError struct {
	line int
	msg  string
}

func (e *vocabError) Error() string { return e.msg }

type vocabFile struct {
	affix          string
	accept, reject []vocabEntry
	// unknown holds each key that isn't one a vocabulary has.
	unknown []*vocabError
}

// parseVocab reads the text of a YAML vocabulary.
func parseVocab(src []byte) (*vocabFile, error) {
	file := &vocabFile{}

	var doc yaml.Node
	if err := yaml.Unmarshal(src, &doc); err != nil {
		return nil, &vocabError{line: yamlErrorLine(err), msg: yamlErrorText(err)}
	} else if len(doc.Content) == 0 {
		return file, nil
	}

	root := resolveAlias(doc.Content[0])
	if root.Kind == yaml.ScalarNode && root.Tag == nullTag {
		return file, nil
	} else if root.Kind != yaml.MappingNode {
		return nil, &vocabError{line: root.Line, msg: "a vocabulary lists its terms under 'accept' and 'reject'"}
	}

	seen := map[string]bool{}
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i], resolveAlias(root.Content[i+1])
		if seen[key.Value] {
			return nil, &vocabError{line: key.Line, msg: fmt.Sprintf("'%s' is already set above", key.Value)}
		}
		seen[key.Value] = true

		var err error
		switch key.Value {
		case "affix":
			if value.Kind != yaml.ScalarNode {
				err = &vocabError{line: value.Line, msg: "'affix' is the name of an affix file"}
			} else if value.Tag != nullTag {
				file.affix = value.Value
			}
		case "accept":
			file.accept, err = readEntries(key.Value, value)
		case "reject":
			file.reject, err = readEntries(key.Value, value)
		default:
			file.unknown = append(file.unknown, &vocabError{line: key.Line, msg: fmt.Sprintf(
				"'%s' isn't a vocabulary key; expected affix, accept, reject", key.Value)})
		}
		if err != nil {
			return nil, err
		}
	}
	return file, nil
}

// readEntries reads the list under key.
func readEntries(key string, list *yaml.Node) ([]vocabEntry, error) {
	if list.Kind == yaml.ScalarNode && list.Tag == nullTag {
		return nil, nil
	} else if list.Kind != yaml.SequenceNode {
		return nil, &vocabError{line: list.Line, msg: fmt.Sprintf(
			"'%s' is a list, with each term on a line of its own after '- '", key)}
	}

	entries := make([]vocabEntry, 0, len(list.Content))
	for _, item := range list.Content {
		if item.Kind == yaml.ScalarNode && item.Tag == nullTag && item.Value == "" {
			continue // a bare `-`
		}
		var e vocabEntry
		if err := e.read(item); err != nil {
			return nil, err
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// VocabTerms returns the patterns a YAML vocabulary accepts. affix finds the
// ExpandFunc for the affix file the vocabulary names.
func VocabTerms(src []byte, affix func(name string) (ExpandFunc, error)) ([]string, error) {
	file, err := parseVocab(src)
	if err != nil {
		return nil, err
	}
	var expand ExpandFunc
	if file.affix != "" {
		if expand, err = affix(file.affix); err != nil {
			return nil, err
		}
	}
	var out []string
	for _, e := range file.accept {
		patterns, perr := e.patterns(expand)
		if perr != nil {
			return nil, perr
		}
		out = append(out, patterns...)
	}
	return out, nil
}

// ExpandFunc returns the forms a word's affix flags name.
type ExpandFunc func(word, flags string) ([]string, error)

// BuiltinAffix names the affix file of Vale's built-in dictionary.
const BuiltinAffix = "en_US-web"

// AffixExpander returns the ExpandFunc for the affix file name, found as a
// spelling rule's dictionaries are: in each search path's dictionaries
// folder, then in $DICPATH. An empty name, or BuiltinAffix without a file
// of that name, is the built-in dictionary's.
func AffixExpander(cfg *Config, name string) (ExpandFunc, error) {
	if aff := findAffix(cfg, name); aff != "" {
		return func(word, flags string) ([]string, error) {
			return spell.ExpandWith(cfg.FS, aff, word, flags)
		}, nil
	} else if name == "" || name == BuiltinAffix {
		return spell.Expand, nil
	}
	return nil, fmt.Errorf("'%s.aff' not found in %s or $DICPATH", name, DictDir)
}

// FormsFunc returns the forms a word's affix flags name, with the flags
// behind each.
type FormsFunc func(word, flags string) ([]spell.Form, error)

// AffixForms is AffixExpander's FormsFunc.
func AffixForms(cfg *Config, name string) (FormsFunc, error) {
	if aff := findAffix(cfg, name); aff != "" {
		return func(word, flags string) ([]spell.Form, error) {
			return spell.ExpandFormsWith(cfg.FS, aff, word, flags)
		}, nil
	} else if name == "" || name == BuiltinAffix {
		return spell.ExpandForms, nil
	}
	return nil, fmt.Errorf("'%s.aff' not found in %s or $DICPATH", name, DictDir)
}

// readVocabYAML adds the entries of the YAML vocabulary at path to vocab.
func readVocabYAML(path string, vocab *Vocabulary, cfg *Config) error {
	fsys := system.Default
	if cfg != nil && cfg.FS != nil {
		fsys = cfg.FS
	}
	src, err := fsys.ReadFile(path)
	if err != nil {
		return err
	}

	path = RelToWD(path)

	file, err := parseVocab(src)
	if err != nil {
		return vocabE201(err, path)
	}
	for _, key := range file.unknown {
		if cfg.NoSkip() {
			return vocabE201(key, path)
		}
		Warn(fmt.Sprintf("%s:%d: %s; Vale is ignoring it.", DisplayPath(path), key.line, key.msg))
	}

	// A slash names flags only in a file that sets `affix`.
	var expand ExpandFunc
	if file.affix != "" {
		expand, err = AffixExpander(cfg, file.affix)
		if err != nil {
			return NewE201FromTarget(err.Error(), file.affix, path)
		}
	}

	for _, list := range []struct {
		entries []vocabEntry
		into    *[]string
	}{{file.accept, &vocab.Accepted}, {file.reject, &vocab.Rejected}} {
		for _, e := range list.entries {
			if e.opts.NoSuggest && list.into == &vocab.Rejected {
				return NewE201FromPosition(fmt.Sprintf(
					"'%s': 'nosuggest' is for accepted terms", e.term), path, e.line)
			}
			patterns, perr := e.patterns(expand)
			if perr != nil {
				return NewE201FromPosition(perr.Error(), path, e.line)
			}
			*list.into = append(*list.into, patterns...)
			if e.opts.NoSuggest {
				vocab.NoSuggest = append(vocab.NoSuggest, patterns...)
			}
		}
	}
	return nil
}

// patterns returns what an entry contributes, as the patterns a `.txt`
// vocabulary line would. With no expand, the file sets no `affix`, and a
// slash is text.
func (e *vocabEntry) patterns(expand ExpandFunc) ([]string, error) {
	term := strings.TrimSpace(e.term)
	if term == "" {
		return nil, errors.New("an entry needs a term")
	}

	var out []string
	if e.opts.Regex {
		if _, err := rx.Compile(term); err != nil {
			return nil, fmt.Errorf("'%s' isn't a valid pattern: %w", term, err)
		}
		out = []string{term}
	} else if expand == nil {
		out = []string{literalPattern(term)}
	} else if cut := UnescapedSlash(term); cut >= 0 {
		// `word/FLAGS`, as in a `.dic` file, at any place in a phrase; `\/`
		// is a literal slash.
		flags, rest, inPhrase := strings.Cut(term[cut+1:], " ")
		if inPhrase {
			rest = " " + strings.ReplaceAll(rest, `\/`, "/")
			if flags == "" {
				return nil, fmt.Errorf("'%s' has a slash with no affix flags after it; write a literal slash as '\\/'", term)
			}
		}
		words, err := expand(strings.ReplaceAll(term[:cut], `\/`, "/"), flags)
		if err != nil {
			return nil, fmt.Errorf("'%s': %w; write a literal slash as '\\/'", term, err)
		}
		for _, w := range words {
			out = append(out, literalPattern(w+rest))
		}
	} else {
		out = []string{literalPattern(strings.ReplaceAll(term, `\/`, "/"))}
	}

	if e.opts.Ignorecase {
		for i, p := range out {
			out[i] = "(?i)" + p
		}
	}
	return out, nil
}

// vocabE201 is err, from parseVocab, at its line of the file at path.
func vocabE201(err error, path string) error {
	var ve *vocabError
	if errors.As(err, &ve) {
		return NewE201FromPosition(ve.msg, path, ve.line)
	}
	return err
}

// UnescapedSlash returns the index of the last `/` in s not preceded by a
// backslash, or -1.
func UnescapedSlash(s string) int {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == '/' && (i == 0 || s[i-1] != '\\') {
			return i
		}
	}
	return -1
}

// RelToWD returns path relative to the working directory when it's inside
// it, so an error names a file as the user would.
func RelToWD(path string) string {
	if wd, err := os.Getwd(); err == nil {
		path, _ = system.RelInside(wd, path)
	}
	return path
}

// findAffix returns the path of the `.aff` file named name, looked up as a
// spelling rule's dictionaries are: in each search path's dictionaries
// folder, then in $DICPATH.
func findAffix(cfg *Config, name string) string {
	if name == "" {
		return ""
	}
	file := name + ".aff"
	var roots []string
	if cfg != nil {
		for _, p := range cfg.SearchPaths() {
			roots = append(roots, filepath.Join(p, DictDir))
		}
	}
	if dicpath := os.Getenv("DICPATH"); dicpath != "" {
		roots = append(roots, dicpath)
	}
	for _, root := range roots {
		if candidate := filepath.Join(root, file); cfg.FS.Exists(candidate) {
			return candidate
		}
	}
	return ""
}

// literalPattern returns a pattern that matches term as written. A term
// whose only special character is a period is left alone, as in a `.txt`
// vocabulary, where periods are matched literally.
func literalPattern(term string) string {
	bare := strings.ReplaceAll(term, ".", "")
	if regexp.QuoteMeta(bare) == bare {
		return term
	}
	return regexp.QuoteMeta(term)
}

var (
	yamlLine   = regexp.MustCompile(`line (\d+):`)
	yamlPrefix = regexp.MustCompile(`^yaml: (?:line \d+: )?`)
)

// yamlErrorText returns a yaml.v3 syntax error without its prefix, for a
// message that already gives the line.
func yamlErrorText(err error) string {
	return yamlPrefix.ReplaceAllString(err.Error(), "")
}

// yamlErrorLine returns the first line a yaml.v3 error names, or 0.
func yamlErrorLine(err error) int {
	var line int
	if m := yamlLine.FindStringSubmatch(err.Error()); m != nil {
		_, _ = fmt.Sscan(m[1], &line)
	}
	return line
}
