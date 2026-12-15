package spell

import (
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/vale-cli/vale/v3/internal/system"
)

var defaultConfig = sync.OnceValues(func() (*dictConfig, error) {
	return newDictConfig(bytes.NewReader(defaultAff))
})

// affixFiles holds each `.aff` file ExpandWith has read, by path.
var affixFiles sync.Map // path -> *dictConfig

// Form is a word an entry generates, with Via naming the flags, and the rule
// of each, applied to build it; Via is empty for the word itself.
type Form struct {
	Word, Via string
}

// ruleIndex matches the rule numbers of a Form's Via.
var ruleIndex = regexp.MustCompile("\x01[0-9]+")

// Flags returns Via without its rule numbers: the flags alone.
func (f Form) Flags() string {
	return ruleIndex.ReplaceAllString(f.Via, "")
}

// Expand returns the words that word with the given affix flags, such as
// `failover` and `S`, generates under Vale's default affix file.
func Expand(word, flags string) ([]string, error) {
	return words(ExpandForms(word, flags))
}

// ExpandWith is Expand under the `.aff` file at path.
func ExpandWith(fsys system.FS, path, word, flags string) ([]string, error) {
	return words(ExpandFormsWith(fsys, path, word, flags))
}

// ExpandForms is Expand with the flags behind each word.
func ExpandForms(word, flags string) ([]Form, error) {
	aff, err := defaultConfig()
	if err != nil {
		return nil, err
	}
	return expandWith(aff, "the default dictionary", word, flags)
}

// ExpandFormsWith is ExpandForms under the `.aff` file at path.
func ExpandFormsWith(fsys system.FS, path, word, flags string) ([]Form, error) {
	cached, ok := affixFiles.Load(path)
	if !ok {
		raw, err := fsys.ReadFile(path)
		if err != nil {
			return nil, err
		}
		raw, _, err = decodeDictionary(raw, nil)
		if err != nil {
			return nil, err
		}
		aff, err := newDictConfig(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		cached, _ = affixFiles.LoadOrStore(path, aff)
	}
	return expandWith(cached.(*dictConfig), filepath.Base(path), word, flags) //nolint:errcheck // only *dictConfig is stored
}

// ExpandEntry returns the words a dictionary entry, `word` or `word/FLAGS`,
// generates under the affix file given as text.
func ExpandEntry(aff, entry string) ([]string, error) {
	cfg, err := newDictConfig(strings.NewReader(aff))
	if err != nil {
		return nil, err
	}
	word, flags := entry, ""
	if i := strings.LastIndex(entry, "/"); i >= 0 {
		word, flags = entry[:i], entry[i+1:]
	}
	return words(expandWith(cfg, "the affix file", word, flags))
}

// words returns the words of forms, each once.
func words(forms []Form, err error) ([]string, error) {
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(forms))
	out := make([]string, 0, len(forms))
	for _, f := range forms {
		if !seen[f.Word] {
			seen[f.Word] = true
			out = append(out, f.Word)
		}
	}
	return out, nil
}

func expandWith(aff *dictConfig, name, word, flags string) ([]Form, error) {
	if flags == "" {
		return []Form{{Word: word}}, nil
	} else if word == "" {
		return nil, fmt.Errorf("flags '%s' need a word", flags)
	}

	keys := aff.parseFlags(flags)
	for _, flag := range keys {
		if _, ok := aff.AffixMap[flag]; !ok {
			return nil, fmt.Errorf("'%s' isn't an affix flag in %s", flag, name)
		}
	}

	e := aff.expander(nil, nil)
	e.tag = true
	entries := e.root(word, keys)
	forms := make([]Form, len(entries))
	for i, f := range entries {
		forms[i] = Form{Word: f.Word, Via: f.via}
	}
	return forms, nil
}
