package spell

import (
	"bytes"
	"fmt"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/vale-cli/vale/v3/internal/system"
)

var defaultConfig = sync.OnceValues(func() (*dictConfig, error) {
	return newDictConfig(bytes.NewReader(defaultAff))
})

// defaultIndex is built only for a DictFlags.
var defaultIndex = sync.OnceValue(func() *dictIndex {
	return newDictIndex(defaultDic)
})

// affixFiles holds each `.aff` file ExpandWith has read, by path, and
// dictFiles the index of each `.dic` beside one that a DictFlags needed.
var (
	affixFiles sync.Map // path -> *dictConfig
	dictFiles  sync.Map // path -> *dictIndex
)

// DictFlags, given as a word's flags, stands for the endings the dictionary
// gives that word. Its prefixes are left out, since `un-` or `re-` makes
// another word rather than another form of this one.
const DictFlags = "*"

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
	return expandWith(aff, "the default dictionary", word, flags, func() (*dictIndex, error) {
		if len(defaultDic) == 0 {
			return nil, ErrNoDictionary
		}
		return defaultIndex(), nil
	})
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
	aff := cached.(*dictConfig) //nolint:errcheck // only *dictConfig is stored
	return expandWith(aff, filepath.Base(path), word, flags, func() (*dictIndex, error) {
		return readDictBeside(fsys, path)
	})
}

// readDictBeside returns the index of the `.dic` file beside the `.aff` file
// at path.
func readDictBeside(fsys system.FS, path string) (*dictIndex, error) {
	if cached, ok := dictFiles.Load(path); ok {
		return cached.(*dictIndex), nil //nolint:errcheck // only *dictIndex is stored
	}
	dicPath := strings.TrimSuffix(path, filepath.Ext(path)) + ".dic"
	dic, err := fsys.ReadFile(dicPath)
	if err != nil {
		return nil, fmt.Errorf("'%s' takes a word's flags from its dictionary, and '%s' can't be read",
			DictFlags, filepath.Base(dicPath))
	}
	aff, err := fsys.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if _, dic, err = decodeDictionary(aff, dic); err != nil {
		return nil, err
	}
	index := newDictIndex(dic)
	dictFiles.Store(path, index)
	return index, nil
}

// dictSuffixes returns the suffix flags dic gives word. A dictionary may hold
// a word only as a prefix on another, as `view/A` holds "review", and then the
// suffixes are the ones that word takes along with the prefix.
func (a *dictConfig) dictSuffixes(dic *dictIndex, word string) ([]string, error) {
	keys, found := a.entryFlags(dic, word)
	flags := a.suffixes(keys, false)
	if !found {
		for _, name := range slices.Sorted(maps.Keys(a.AffixMap)) {
			af := a.AffixMap[name]
			if af.Type != Prefix || !af.CrossProduct {
				continue
			}
			for _, r := range af.Rules {
				rest, ok := strings.CutPrefix(word, r.AffixText)
				root := r.Strip + rest
				if !ok || rest == "" || root == word || (r.matcher != nil && !r.matcher.MatchString(root)) {
					continue
				}
				if keys, ok = a.entryFlags(dic, root); ok && hasFlag(keys, name) {
					found = true
					flags = union(flags, a.suffixes(keys, true))
				}
			}
		}
	}
	if !found {
		return nil, fmt.Errorf("'%s' isn't in the dictionary, so '%s' has no flags to take; name them instead", word, DictFlags)
	}
	return flags, nil
}

// suffixes returns the flags that name a suffix, or with cross, one that
// combines with a prefix.
func (a *dictConfig) suffixes(flags []string, cross bool) []string {
	var out []string
	for _, flag := range flags {
		if af, ok := a.AffixMap[flag]; ok && af.Type == Suffix && (af.CrossProduct || !cross) {
			out = union(out, []string{flag})
		}
	}
	return out
}

// entryFlags returns the flags of word over all its entries in dic, and
// whether it has one.
func (a *dictConfig) entryFlags(dic *dictIndex, word string) ([]string, bool) {
	var flags []string
	found := false
	start := []byte(strings.ReplaceAll(word, "/", `\/`))
	dic.lines(word, func(line []byte) {
		if !bytes.HasPrefix(line, start) {
			return
		}
		text, _, _ := strings.Cut(string(line), "\t")
		fields := strings.Fields(text)
		if len(fields) == 0 || (len(fields) > 1 && !isMorphField(fields[1])) {
			return
		}
		entry, keys, _ := splitEntry(fields[0])
		if entry != word {
			return
		}
		parsed := a.parseFlags(keys)
		if hasFlag(parsed, a.ForbiddenFlag) {
			return
		}
		found = true
		flags = union(flags, parsed)
	})
	return flags, found
}

// ExpandEntry returns the words a dictionary entry, `word` or `word/FLAGS`,
// generates under the affix file given as text. dic is the text of the
// dictionary DictFlags reads.
func ExpandEntry(aff, dic, entry string) ([]string, error) {
	cfg, err := newDictConfig(strings.NewReader(aff))
	if err != nil {
		return nil, err
	}
	word, flags := entry, ""
	if i := strings.LastIndex(entry, "/"); i >= 0 {
		word, flags = entry[:i], entry[i+1:]
	}
	return words(expandWith(cfg, "the affix file", word, flags, func() (*dictIndex, error) {
		return newDictIndex([]byte(dic)), nil
	}))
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

// expandWith returns the forms of word. dict returns the index of aff's
// dictionary, and is called only for DictFlags.
func expandWith(aff *dictConfig, name, word, flags string, dict func() (*dictIndex, error)) ([]Form, error) {
	if flags == "" {
		return []Form{{Word: word}}, nil
	} else if word == "" {
		return nil, fmt.Errorf("flags '%s' need a word", flags)
	}

	keys := aff.parseFlags(flags)
	if _, taken := aff.AffixMap[DictFlags]; flags == DictFlags && !taken {
		dic, err := dict()
		if err != nil {
			return nil, err
		}
		if keys, err = aff.dictSuffixes(dic, word); err != nil {
			return nil, err
		}
	}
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
