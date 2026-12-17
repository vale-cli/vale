package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/jdkato/prose/v3/summarize"
	"github.com/jdkato/prose/v3/tag"

	"github.com/vale-cli/vale/v3/internal/nlp"
)

var commentControlRE = regexp.MustCompile(`^vale (.+\..+|[^.]+) = (YES|NO|on|off)$`)

var commentStyleRE = regexp.MustCompile(`^vale styles? = (.*)$`)

var commentControlMatchesRE = regexp.MustCompile(`^vale (.+\..+)(\[.+\]) = (YES|NO)$`)

// A File represents a linted text file.
type File struct {
	NLP     nlp.Info     // -
	Summary bytes.Buffer // holds content to be included in summarization checks

	// SummaryRuns place the summary's text in Content: each piece of prose
	// written to Summary records where it came from, so that a match found in
	// the summary can be reported at the text that was counted. Without them
	// the match is located by searching Content for its text, and a copy in
	// front matter, a code block or a heading -- none of which the summary
	// holds -- takes the alert. See #1191.
	SummaryRuns []nlp.Run
	// Placed is the page's blocks as written, once its reader has placed
	// them, for a rule on the whole page that asks for them.
	Placed []nlp.Placed
	// Commented and FrontMatter are where the page's comments and its
	// front matter are written, when a script asks for them.
	Commented   [][2]int
	FrontMatter *[2]int
	Directives  []nlp.Directive
	// Linked is the page's links, anchors and definitions as written, when
	// a script asks for them.
	Linked *nlp.Linked

	Alerts     []Alert           // all alerts associated with this file
	BaseStyles []string          // base style assigned in .vale
	Lines      []string          // the File's Content split into lines
	Sequences  []string          // tracks various info (e.g., defined abbreviations)
	Content    string            // the raw file contents
	Format     string            // 'code', 'markup' or 'prose'
	NormedExt  string            // the normalized extension (see util/format.go)
	Path       string            // the full path
	NormedPath string            // the normalized path
	Transform  string            // XLST transform
	Held       map[string]bool   // the conditional sections whose `if` held
	RealExt    string            // actual file extension
	Checks     map[string]bool   // syntax-specific checks assigned in .vale
	Unset      map[string]bool   // keys a section marked UNSET; no global setting applies
	Vocab      []string          // vocabularies the file's sections name
	ChkToCtx   map[string]string // maps a temporary context to a particular check

	// Levels holds the level each rule was given by the sections matching this
	// file, which is not the same as the level it was compiled with: the same
	// rule can be an error in one format and a warning in another. See #965.
	Levels map[string]string

	// chkMasked counts, per check and match text, the occurrences already
	// masked into ChkToCtx this block. An occurrence a prior alert consumed
	// is gone from the context, so it must not widen a later alert's
	// occurrence skip. Reset with ChkToCtx, in StartBlock.
	chkMasked  map[string]int
	chkPending map[string]pendingMask

	// The context that may be written to, each check's masks in it for this
	// block, and the check whose masks are written there now.
	liveCtx   []byte
	liveMasks map[string][]liveMask
	liveShown string

	// What blockIndex last found: the context, the block's text, and where.
	blockIn, blockTxt string
	blockAt           int

	// sanShifts records, per line, where the sanitizer's apostrophe rewrites
	// shortened the text, so spans can be mapped back to the file's bytes.
	sanShifts  map[int][]shift
	regions    map[string][]commentRegion // spans covered by comment directives
	configured map[string]ruleSetting     // what the configuration says of each rule, once asked
	Comments   map[string]bool            // comment control statements
	Metrics    map[string]int             // count-based metrics
	history    map[string]int             // -
	limits     map[string]int             // -
	tags       map[string]*nlp.TokenCache // tagging shared by every rule, per model
	lineIdx    []int                      // byte offset of each line start in lineIdxCtx
	lineIdxCtx string                     // the context lineIdx was built from
	ctxSums    []int                      // the runes of lineIdxCtx before each line
	lineSums   []int                      // the runes of Lines before each line
	simple     bool                       // -
	Lookup     bool                       // -
	MetaScope  string                     // extra scope context, e.g. a YAML key or comment

	// The running column count byteLoc keeps: the context and line start it
	// was taken in, the byte offset it reached, and the runes up to there.
	colCtx   string
	colLine  int
	colAt    int
	colRunes int

	// Scoped holds the text of every value a View found, by scope name, so
	// a rule can ask about a scope other than the one it runs in.
	Scoped map[string][]string

	// Refs is the link definitions a Markdown page holds, by label, and the
	// labels its reference links use.
	Refs struct{ Defined, Used []string }

	scopedSets map[string]map[string]bool
}

// pendingMask is a match to mask in a check's context: maskMatch's
// arguments, kept until the mask is read.
type pendingMask struct {
	ctx, match string
	hit        int
}

// lineStarts returns the byte offset at which each line of ctx begins.
//
// Locating an alert needs the number of newlines before it. Counting them per
// alert is a scan of the document each time, and alert count grows with
// document size, so the index is built once and searched instead.
func (f *File) lineStarts(ctx string) []int {
	// Comparing the context is cheap when it is the same string, which is the
	// common case: Go checks length and data pointer before any bytes.
	if f.lineIdx != nil && f.lineIdxCtx == ctx {
		return f.lineIdx
	}

	starts := make([]int, 1, strings.Count(ctx, "\n")+1)
	for i := 0; i < len(ctx); i++ {
		if ctx[i] == '\n' {
			starts = append(starts, i+1)
		}
	}

	f.lineIdx, f.lineIdxCtx, f.ctxSums = starts, ctx, nil

	return starts
}

// NewFile initializes a File from a path, or from stdin's content when src
// is not a file.
func NewFile(src string, config *Config) (*File, error) {
	if config.FS.Exists(src) {
		fbytes, err := config.FS.ReadFile(src)
		if err != nil {
			return nil, NewDocumentError(src, readFailure(err))
		}
		return NewFileRead(src, fbytes, config)
	}
	return newFile(src, nil, false, config)
}

// readFailure is err without the path, which the error's context names.
func readFailure(err error) error {
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return fmt.Errorf("can't be read: %w", pe.Err)
	}
	return fmt.Errorf("can't be read: %w", err)
}

// ReadFailure is the error for a path that couldn't be read or listed.
func ReadFailure(path string, err error) error {
	return NewDocumentError(path, readFailure(err))
}

// NewFileRead is NewFile for a file on disk whose bytes the caller has
// already read.
func NewFileRead(src string, fbytes []byte, config *Config) (*File, error) {
	return newFile(src, fbytes, true, config)
}

// SourceExt is the normalized extension NewFile gives a file on disk.
func SourceExt(src string, config *Config) string {
	if config.Flags.InExt != ".txt" {
		ext, _ := FormatFromExt(config.Flags.InExt, config.Formats)
		return ext
	}
	ext, _ := FormatFromExt(src, config.Formats)
	return ext
}

func newFile(src string, fbytes []byte, exists bool, config *Config) (*File, error) {
	var format, ext string
	var lookup bool
	path := src

	if exists {
		if config.Flags.InExt != ".txt" {
			ext, format = FormatFromExt(config.Flags.InExt, config.Formats)
		} else {
			ext, format = FormatFromExt(src, config.Formats)
		}
	} else {
		fbytes = []byte(src)
		lookup = true
		// For stdin, allow an explicit path override to drive path-based config.
		if config.Flags.InPath != "" {
			path = config.Flags.InPath
		} else {
			path = "stdin" + config.Flags.InExt
		}
		// If --ext was explicitly set, respect it; otherwise infer from the path.
		if config.Flags.InExt != ".txt" {
			ext, format = FormatFromExt(config.Flags.InExt, config.Formats)
		} else {
			ext, format = FormatFromExt(path, config.Formats)
		}
	}

	return buildFile(path, ext, format, fbytes, lookup, config)
}

// NewFileFromContent initializes a File from content held in memory, read as
// the format name's extension says.
func NewFileFromContent(content, name string, config *Config) (*File, error) {
	ext, format := FormatFromExt(name, config.Formats)
	return buildFile(name, ext, format, []byte(content), true, config)
}

// buildFile resolves the configuration that applies to a document at path
// and reads its content.
func buildFile(path, ext, format string, fbytes []byte, lookup bool, config *Config) (*File, error) {
	filepaths := []string{path}
	normed := NormalizePath(path, config.Formats)

	// A conditional section, `[*.md if .Meta.draft]`, applies only where its
	// condition holds; every lookup below asks SectionApplies.
	held, err := heldConditions(path, string(fbytes), config)
	if err != nil {
		return nil, NewE201FromPosition(err.Error(), path, 1)
	}

	baseStyles := config.GBaseStyles
	stylesFrom := "*" // the section baseStyles came from
	checks := make(map[string]bool)
	levels := make(map[string]string)
	unset := make(map[string]bool)
	var vocab []string

	// `[*]` names vocabularies for every file; their rules are global.
	vocab = append(vocab, config.SVocab["*"]...)

	// Sections are visited in the order they were written, so a later one
	// wins -- for this file, and no other. See #965.
	for _, fp := range filepaths {
		for _, sec := range config.RuleKeys {
			if !config.SectionApplies(sec, held, fp) {
				continue
			}

			if styles, declared := config.SBaseStyles[sec]; declared {
				warnDroppedStyles(config, stylesFrom, sec, baseStyles, styles)
				baseStyles, stylesFrom = styles, sec
				if len(styles) == 0 {
					// `BasedOnStyles =` says nothing runs here: earlier
					// sections no longer apply, and global settings are off.
					checks = make(map[string]bool)
					levels = make(map[string]string)
					unset = make(map[string]bool)
					for k := range config.GChecks {
						checks[k] = false
					}
				}
			}

			for k, v := range config.SChecks[sec] {
				checks[k] = v
				delete(unset, k)
			}
			for k, v := range config.SLevels[sec] {
				levels[k] = v
			}
			for _, k := range config.SUnsets[sec] {
				delete(checks, k)
				delete(levels, k)
				unset[k] = true
			}
			for _, name := range config.SVocab[sec] {
				if !StringInSlice(name, vocab) {
					vocab = append(vocab, name)
				}
				// The section's own setting for one of these rules wins,
				// wherever it is written in the section.
				for _, rule := range []string{"Vale." + name + ".Terms", "Vale." + name + ".Avoid"} {
					if _, set := config.SChecks[sec][rule]; !set {
						checks[rule] = true
					}
				}
			}
		}
	}

	lang := "en"
	if code, found := config.FormatToLang["*"]; found && code != "" {
		lang = code
	}
	for _, sec := range config.RuleKeys {
		if config.SectionApplies(sec, held, path) {
			// Sections are visited in the order they were written, so a
			// later one wins -- for this file, and no other. See #965.
			if code, ok := config.FormatToLang[sec]; ok {
				lang = code
			}
		}
	}

	transform := ""
	if p, found := config.Stylesheets["*"]; found {
		transform = p
	}
	for _, sec := range config.RuleKeys {
		if config.SectionApplies(sec, held, path) {
			// Sections are visited in the order they were written, so a
			// later one wins -- for this file, and no other. See #965.
			if p, ok := config.Stylesheets[sec]; ok {
				transform = p
			}
		}
	}
	content := Sanitize(string(fbytes))

	// NOTE: We need to perform a clone here because we perform inplace editing
	// of the files contents that we don't want reflected in `lines`.
	//
	// See lint/walk.go.
	lines := strings.SplitAfter(strings.Clone(content), "\n")

	file := File{
		NormedExt: ext, Format: format, RealExt: filepath.Ext(path),
		BaseStyles: baseStyles, Checks: checks, Levels: levels, Unset: unset, Vocab: vocab,
		Lines: lines, Content: content,
		Comments: make(map[string]bool), history: make(map[string]int),
		simple: config.Flags.Simple, Transform: transform, Held: held,
		limits: make(map[string]int), Path: path, Metrics: make(map[string]int),
		NLP:    nlp.Info{Lang: lang},
		Lookup: lookup, NormedPath: normed,
		sanShifts: findShifts(string(fbytes)),
	}

	return &file, nil
}

// Tokens returns the tagged tokens of text, tagging it only once per document
// however many rules ask for it.
func (f *File) Tokens(text string) []tag.Token {
	toks, _ := f.TokensWith("", text)
	return toks
}

// TokensWith is Tokens, read with the named tagger.
//
// Two models disagree about the same sentence -- that is why a rule names
// one -- so each is cached separately.
func (f *File) TokensWith(model, text string) ([]tag.Token, error) {
	if f.tags == nil {
		f.tags = map[string]*nlp.TokenCache{}
	}

	cache, ok := f.tags[model]
	if !ok {
		cache = &nlp.TokenCache{}
		f.tags[model] = cache
	}

	return cache.TokensWith(model, text, &f.NLP)
}

// StartBlock resets the per-block alert state: the masked contexts, and the
// counts of what was masked into them.
func (f *File) StartBlock() {
	f.ChkToCtx = make(map[string]string)
	f.chkMasked = make(map[string]int)
	clear(f.chkPending)
	clear(f.liveMasks)
}

// MapAlertsToSource shifts and widens alert spans to account for the
// sanitizer's apostrophe rewrites, so every span indexes the file's actual
// text rather than the sanitized copy that was linted. See #687.
func (f *File) MapAlertsToSource() {
	if len(f.sanShifts) == 0 {
		return
	}

	for i := range f.Alerts {
		a := &f.Alerts[i]
		if len(a.Span) < 2 || a.Span[0] <= 0 {
			continue
		}

		d0, d1 := 0, 0
		for _, s := range f.sanShifts[a.Line] {
			if s.col < a.Span[0] {
				// A rewrite before the match moves the whole span right.
				d0 += s.width
				d1 += s.width
			} else if s.col <= a.Span[1] {
				// A rewrite inside the match widens it.
				d1 += s.width
			}
		}

		a.Span[0] += d0
		a.Span[1] += d1
	}
}

// SortedAlerts returns all of f's alerts sorted by line and column.
func (f *File) SortedAlerts() []Alert {
	// Alerts are added in rule order, and a stable sort keeps that order for
	// the ones that share a position -- two measurements of the same block,
	// say. An unstable sort kept it too, but only by accident, for a dozen
	// alerts or fewer: past that the algorithm changes, and two alerts at
	// one position came out in an order that depended on how many others
	// the file had.
	sort.Stable(ByPosition(f.Alerts))
	return f.Alerts
}

// ComputeMetrics returns all of f's metrics.
func (f *File) ComputeMetrics() (map[string]interface{}, error) {
	return BlockMetrics(summarize.NewDocument(f.Summary.String()), f.Metrics), nil
}

// BlockMetrics computes the metrics of one block: doc's counts plus the
// elements it holds. Empty when the text has no words.
func BlockMetrics(doc *summarize.Document, counts map[string]int) map[string]interface{} {
	params := map[string]interface{}{}

	if doc.NumWords == 0 {
		return params
	}

	for k, v := range counts {
		if strings.HasPrefix(k, "table") {
			continue
		}
		k = strings.ReplaceAll(k, ".", "_")
		params[k] = float64(v)
	}

	addTextMetrics(params, doc)
	return params
}

func addTextMetrics(params map[string]interface{}, doc *summarize.Document) {
	params["complex_words"] = doc.NumComplexWords
	params["long_words"] = doc.NumLongWords
	params["sentences"] = doc.NumSentences
	params["characters"] = doc.NumCharacters
	params["words"] = doc.NumWords
	params["polysyllabic_words"] = doc.NumPolysylWords
	params["syllables"] = doc.NumSyllables
	params["quote_words"] = float64(nlp.QuotedWords(doc.Content))
	for name, n := range nlp.HabitCounts(doc.Content) {
		params[name] = float64(n)
	}
	params["sentence_length_sd"] = sentenceLengthSD(doc)

	// Every score divides by the sentence count, and a block with words but
	// no sentence would put NaN in the output.
	if doc.NumSentences == 0 {
		return
	}
	params["automated_readability"] = doc.AutomatedReadability()
	params["coleman_liau"] = doc.ColemanLiau()
	params["dale_chall"] = doc.DaleChall()
	params["flesch_kincaid"] = doc.FleschKincaid()
	params["flesch_reading_ease"] = doc.FleschReadingEase()
	params["gunning_fog"] = doc.GunningFog()
	params["lix"] = doc.LIX()
	params["smog"] = doc.SMOG()
}

// FindLoc calculates the line and span of an Alert.
//
// `at` is where `s` begins in `ctx`, or -1 when that is not known; it lets the
// match be placed without searching for it.
func (f *File) FindLoc(ctx, s string, pad, count int, a Alert, at int) (int, []int, int) {
	return f.findLoc("", ctx, s, pad, count, a, at)
}

// findLoc is FindLoc for a ctx that is orig with matches masked, or orig.
func (f *File) findLoc(orig, ctx, s string, pad, count int, a Alert, at int) (int, []int, int) {
	var length int
	var lines []string

	given := ctx
	for _, s := range a.Offset {
		ctx, _ = Substitute(ctx, s, '@')
	}
	at = maskedOffset(given, ctx, at)

	searched := ctx
	pos, substring, hit := locateMatchIn(ctx, s, a, at, &located{
		runes: func(b int) int { return f.runesBefore(orig, searched, b) },
		index: func(txt string) int { return f.blockIndex(orig, searched, txt) },
	})
	if pos < 0 {
		// Shouldn't happen ...
		return pos, []int{0, 0}, -1
	}
	if hit >= 0 {
		// The Offset masks above map rune to rune; the tail keeps its place.
		hit += len(given) - len(ctx)
	}

	loc := a.Span
	if f.Format == "markup" && !f.simple || f.Format == "fragment" {
		// The file's own lines, whose lengths are counted once: walking
		// them from the first for every alert is quadratic in the page.
		lines = f.Lines
		sums := f.lineRuneSums()
		idx := sort.Search(len(lines), func(i int) bool { return sums[i+1] >= pos })
		if idx == len(lines) {
			return count, loc, hit
		}
		counter, width := sums[idx], sums[idx+1]-sums[idx]
		loc[0] = (pos - counter) + pad
		loc[1] = loc[0] + nlp.StrLen(substring) - 1
		extent := width + pad
		if loc[1] > extent {
			loc[1] = extent
		} else if loc[1] <= 0 {
			loc[1] = 1
		}
		return count - (len(lines) - (idx + 1)), loc, hit
	}
	lines = strings.SplitAfter(ctx, "\n")

	counter := 0
	for idx, l := range lines {
		length = nlp.StrLen(l)
		if (counter + length) >= pos {
			loc[0] = (pos - counter) + pad
			loc[1] = loc[0] + nlp.StrLen(substring) - 1
			extent := length + pad
			if loc[1] > extent {
				loc[1] = extent
			} else if loc[1] <= 0 {
				loc[1] = 1
			}
			return count - (len(lines) - (idx + 1)), loc, hit
		}
		counter += length
	}

	return count, loc, hit
}

func (f *File) assignLoc(ctx string, blk nlp.Block, pad int, a Alert) (int, []int) {
	loc := a.Span
	if loc[0] < 0 || loc[1] < 0 {
		return blk.Line + 1, a.Span
	}
	// Line by line as strings.SplitAfter would give them, without making
	// the lines: this runs for every alert. A context as long as the block's
	// own has its lines where that has them, and those are indexed.
	var starts []int
	if len(ctx) == len(blk.Context) && len(ctx) >= 4096 {
		starts = f.lineStarts(blk.Context)
	}
	width := loc[1] - loc[0]
	for idx, rest, last := 0, ctx, false; !last; idx++ {
		l := rest
		if starts != nil {
			lo, hi := starts[idx], len(ctx)
			if idx+1 < len(starts) {
				hi = starts[idx+1]
			} else {
				last = true
			}
			// The same test as below, on the line where it lies: nearly
			// every line fails it on its length or the match's first byte.
			if idx != blk.Line && (hi-lo <= loc[1] || width != len(a.Match) ||
				width > 0 && ctx[lo+loc[0]] != a.Match[0]) {
				continue
			}
			l = ctx[lo:hi]
		} else if i := strings.IndexByte(rest, '\n'); i >= 0 {
			l, rest = rest[:i+1], rest[i+1:]
		} else {
			last = true
		}
		// NOTE: This fixes #473, but the real issue is that `blk.Line` is
		// wrong. This seems related to `location.go#41`, but I'm not sure.
		//
		// At the very least, this change includes a representative test case
		// and a temporary fix.
		exact := len(l) > loc[1] && l[loc[0]:loc[1]] == a.Match
		if exact || idx == blk.Line {
			length := nlp.StrLen(l)
			// Mask the words preceding the match (computed in AddAlert when
			// the token occurs more than once) so the re-search below lands
			// on the right occurrence -- e.g. a line-final `and$` rather than
			// an earlier `and`. FindLoc already does this; assignLoc didn't.
			// See #892.
			masked := l
			for _, s := range a.Offset {
				masked, _ = Substitute(masked, s, '@')
			}
			// No offset hint: `masked` is a single line, so the block's own
			// offset is measured against something else entirely.
			pos, substring := initialPosition(masked, blk.Text, a)

			loc[0] = pos + pad
			loc[1] = pos + nlp.StrLen(substring) - 1

			extent := length + pad
			if loc[1] > extent {
				loc[1] = extent
			} else if loc[1] <= 0 {
				loc[1] = 1
			}

			return idx + 1, loc
		}
	}
	return blk.Line + 1, a.Span
}

// locFromByteOffset computes a 1-based line number and a [col, col+len] span
// from absolute byte offsets into the raw document text. This avoids the
// text-search approach used by FindLoc/initialPosition, which can report the
// wrong location when the matched text appears more than once.
func locFromByteOffset(ctx string, starts []int, begin, end, pad int) (int, []int) {
	if begin > len(ctx) {
		begin = len(ctx)
	}

	// The line is the number of starts at or before begin, which is already
	// 1-based because every document starts a line at offset 0.
	line := sort.Search(len(starts), func(i int) bool { return starts[i] > begin })
	lineStart := starts[line-1]

	return line, spanAt(ctx, nlp.StrLen(ctx[lineStart:begin])+1+pad, begin, end)
}

// byteLoc is locFromByteOffset with the file's line index and a running column
// count. Alerts arrive in document order, so on a long line each count picks
// up where the last one stopped; counting from the line's start every time is
// quadratic on a paragraph written as one line.
func (f *File) byteLoc(ctx string, begin, end, pad int) (int, []int) {
	if begin > len(ctx) {
		begin = len(ctx)
	}

	starts := f.lineStarts(ctx)
	line := sort.Search(len(starts), func(i int) bool { return starts[i] > begin })
	lineStart := starts[line-1]

	// A count can only continue from a rune boundary: split inside one, the
	// two halves each count as a rune.
	if f.colCtx != ctx || f.colLine != lineStart || begin < f.colAt ||
		(f.colAt < len(ctx) && !utf8.RuneStart(ctx[f.colAt])) {
		f.colCtx, f.colLine, f.colAt, f.colRunes = ctx, lineStart, lineStart, 0
	}
	f.colRunes += nlp.StrLen(ctx[f.colAt:begin])
	f.colAt = begin

	return line, spanAt(ctx, f.colRunes+1+pad, begin, end)
}

// spanAt is the span of a match at column col that runs from begin to end.
func spanAt(ctx string, col, begin, end int) []int {
	span := []int{col, col + nlp.StrLen(ctx[begin:end]) - 1}
	if span[1] < span[0] {
		span[1] = span[0]
	}
	return span
}

// lineRuneSums is the runes in the file's lines before each one, and after
// the last.
func (f *File) lineRuneSums() []int {
	if len(f.lineSums) != len(f.Lines)+1 {
		f.lineSums = make([]int, len(f.Lines)+1)
		for i, l := range f.Lines {
			f.lineSums[i+1] = f.lineSums[i] + nlp.StrLen(l)
		}
	}
	return f.lineSums
}

// runesBefore counts the runes of ctx[:b], where ctx is orig or orig with
// matches masked. A mask writes one byte for each rune, so a masked copy as
// long as orig has orig's lines where orig has them, and the count is read
// from orig's line index and the one line. Counting from the context's
// start for every alert is quadratic in the page.
func (f *File) runesBefore(orig, ctx string, b int) int {
	if b > len(ctx) {
		b = len(ctx)
	}
	if orig == "" || len(orig) != len(ctx) || b < 0 {
		return nlp.StrLen(ctx[:b])
	}
	starts := f.lineStarts(orig)
	if len(f.ctxSums) != len(starts) {
		f.ctxSums = make([]int, len(starts))
		for i := 1; i < len(starts); i++ {
			f.ctxSums[i] = f.ctxSums[i-1] + nlp.StrLen(orig[starts[i-1]:starts[i]])
		}
	}
	line := sort.Search(len(starts), func(i int) bool { return starts[i] > b }) - 1
	return f.ctxSums[line] + nlp.StrLen(ctx[starts[line]:b])
}

// blockIndex is strings.Index(ctx, txt), where ctx is orig or orig with
// matches masked. A block's text is looked for by every alert in it, of
// every check, and is mostly not there to find, since the source holds the
// markup the text has lost: each search read the page to its end. What the
// page answers with no check's mask on it is kept. A mask takes occurrences
// away, and the kept answer is read on from; it makes one only where the
// text holds the mask's own character, and then only across the mask, where
// it is looked for.
func (f *File) blockIndex(orig, ctx, txt string) int {
	if orig == "" || len(orig) != len(ctx) || len(orig) < 4096 || txt == "" || strings.Contains(txt, "@") {
		return strings.Index(ctx, txt)
	}
	made := strings.Contains(txt, "#")
	if made && !same(orig, ctx) {
		return strings.Index(ctx, txt)
	}
	if !same(orig, f.blockIn) || !same(txt, f.blockTxt) {
		// Asked of the page with the check's masks off it.
		if f.liveShown != "" {
			f.hideMasks(f.liveShown)
		}
		f.blockIn, f.blockTxt, f.blockAt = orig, txt, strings.Index(orig, txt)
		if f.liveShown != "" {
			f.showMasks(f.liveShown)
		}
	}

	at := f.blockAt
	if at >= 0 && ctx[at:at+len(txt)] != txt {
		if next := strings.Index(ctx[at+1:], txt); next >= 0 {
			at += 1 + next
		} else {
			at = -1
		}
	}
	if made {
		// An occurrence the masks made, before the one they left.
		for _, m := range f.liveMasks[f.liveShown] {
			lo := max(m.from-len(txt)+1, 0)
			hi := min(m.from+len(m.saved)-1+len(txt), len(ctx))
			if at >= 0 {
				hi = min(hi, at+len(txt)-1)
			}
			if lo >= hi {
				continue
			}
			if i := strings.Index(ctx[lo:hi], txt); i >= 0 {
				at = lo + i
			}
		}
	}
	return at
}

// SetText updates the file's content, lines, and history.
func (f *File) SetText(s string) {
	f.Content = s
	f.lineSums = nil
	f.Lines = strings.SplitAfter(s, "\n")
	f.history = map[string]int{}
}

// RestoreText puts the file's text back after values were linted in its
// place, keeping the alerts already reported from being reported again.
func (f *File) RestoreText(s string) {
	f.SetText(s)
	for _, a := range f.Alerts {
		f.history[historyKey(a)] = 1
	}
}

// historyKey identifies an alert by where it was reported.
func historyKey(a Alert) string {
	return strings.Join([]string{strconv.Itoa(a.Line), strconv.Itoa(a.Span[0]), a.Check}, "-")
}

// SetNormedExt sets the normalized extension of a File.
func (f *File) SetNormedExt(ext string) {
	f.NormedExt = "." + ext
}

// AddAlert calculates the in-text location of an Alert and adds it to a File.
func (f *File) AddAlert(a Alert, blk nlp.Block, lines, pad int, lookup bool) {
	ctx := blk.Context
	if m, ok := f.chkPending[a.Check]; ok {
		// The mask the check's last alert left to be made.
		f.ChkToCtx[a.Check] = maskMatch(m.ctx, m.match, m.hit)
		delete(f.chkPending, a.Check)
	}
	copied := false
	if old, ok := f.ChkToCtx[a.Check]; ok {
		ctx, copied = old, true
	}

	// Asked of the context before the check's masks go on it.
	rawExact := strings.HasPrefix(blk.Scope, "raw") && a.Match != "" &&
		a.Span[0] >= 0 && a.Span[0] <= a.Span[1] && a.Span[1] <= len(blk.Context) &&
		blk.Context[a.Span[0]:a.Span[1]] == a.Match

	// A check with no copy of its own reads the live context, under its
	// masks for as long as this alert takes.
	live := !copied && f.live(blk.Context)
	if live {
		f.showMasks(a.Check)
		f.liveShown = a.Check
		defer func() {
			f.hideMasks(a.Check)
			f.liveShown = ""
		}()
	}

	// When the alert carries byte offsets from a script rule and falls within
	// the document, compute line:column directly from those offsets instead of
	// performing a text search. This fixes incorrect position reporting for
	// script rules with `scope: raw` when the matched text appears more than
	// once.
	//
	// We use blk.Context (the original document) rather than ctx, which may
	// have been modified by ChkToCtx substitutions from earlier alerts.
	hit := -1 // where the match was found in ctx, for the mask below
	switch {
	case a.HasByteOffsets && a.Span[0] >= 0 && a.Span[1] <= len(blk.Context):
		// Before the measurement case: a zero-width match has no text either,
		// but it does have a place.
		a.Line, a.Span = f.byteLoc(blk.Context, a.Span[0], a.Span[1], pad)
	case a.Match == "" && f.locateMeasurement(&a, blk, pad):
		// A measurement has no text to find; locateMeasurement placed it.
	case rawExact:
		// For `scope: raw` the block *is* the whole document, so the span is
		// already an exact byte offset into it -- and the reported line needs
		// no further translation (unlike code comments/fragments). Use it
		// directly rather than re-searching a.Match, which can land on an
		// earlier occurrence; this replaces the capped word-masking heuristic
		// that mislocated `^`-anchored matches once the document exceeded 1k
		// bytes. See #869.
		a.Line, a.Span = f.byteLoc(blk.Context, a.Span[0], a.Span[1], pad)
	default:
		// For non-raw scopes the block text differs from the source, so the
		// span isn't a usable byte offset; fall back to a text search. When
		// the match's text also occurs earlier in the block, the search must
		// skip those occurrences -- counted here, where the span and the text
		// share a coordinate system. (This replaces masking the words before
		// the match, which read them from a document-sized context sliced at
		// this block-sized span: junk for any block but the first, and
		// capped, for cost, at contexts under 1,000 bytes.)
		//
		// A check that supplies its own Offset words -- `sequence` names the
		// candidates it rejected -- keeps them; the two must not stack.
		if len(a.Offset) == 0 && a.Match != "" &&
			a.Span[0] >= 0 && a.Span[0] <= len(blk.Text) {
			a.skipOcc = countPrior(blk.Text[:a.Span[0]], a.Match)

			// An occurrence a prior alert already masked out of the context
			// is not there to skip past.
			if a.skipOcc > 0 {
				a.skipOcc -= f.chkMasked[a.Check+"\x00"+a.Match]
				if a.skipOcc < 0 {
					a.skipOcc = 0
				}
			}
		}

		if !lookup {
			a.Line, a.Span = f.assignLoc(ctx, blk, pad, a)
		}
		if (!lookup && a.Span[0] < 0) || lookup {
			// An earlier alert's mask may have shortened ctx, so the block's
			// offset into its context is carried over to the masked copy.
			at := maskedOffset(blk.Context, ctx, blk.Offset)
			if at < 0 && blk.Anchor > 0 {
				at = maskedOffset(blk.Context, ctx, blk.Anchor)
			}
			a.Line, a.Span, hit = f.findLoc(blk.Context, ctx, blk.Text, pad, lines, a, at)
		}
	}

	// A directive inside the block has already cancelled out of the toggles
	// shouldRun reads, but its recorded region still covers this location.
	// Hidden rather than dropped: the masking below must still consume the
	// occurrence, or the next alert from this check finds it again.
	if !a.Hide && f.RegionDisabled(a.Check, a.Match, a.Line, a.Span[0]) {
		a.Hide = true
	}

	if a.Span[0] > 0 {
		// Masking the text we just reported keeps the *next* alert from this
		// check finding the same occurrence again. An alert located by byte
		// offset was never found by searching, so there is nothing to mask --
		// and skipping it avoids copying the whole context per alert, which
		// dominated Vale's allocations.
		if !a.HasByteOffsets {
			// The mask is a copy of the whole context, and only the check's
			// next alert in this block reads it: it is made when that alert
			// comes, which for most alerts is never.
			if from, to, ok := maskSpan(ctx, a.Match, hit); live && ok {
				// Written over the context itself: no copy at all. A match
				// that cannot be is copied, and the check keeps the copy.
				if !f.maskLive(a.Check, from, to) {
					f.ChkToCtx[a.Check] = maskMatch(ctx, a.Match, hit)
				}
			} else if !live {
				if f.chkPending == nil {
					f.chkPending = map[string]pendingMask{}
				}
				f.chkPending[a.Check] = pendingMask{ctx, a.Match, hit}
			}
			if f.chkMasked != nil {
				f.chkMasked[a.Check+"\x00"+a.Match]++
			}
		}
		if !a.Hide {
			// Ensure that we're not double-reporting an Alert:
			entry := historyKey(a)
			if _, found := f.history[entry]; !found {
				// Check rule-assigned limits for reporting:
				count, occur := f.limits[a.Check]
				if (!occur || a.Limit == 0) || count < a.Limit {
					f.Alerts = append(f.Alerts, a)

					f.history[entry] = 1
					if a.Limit > 0 {
						f.limits[a.Check]++
					}
				}
			}
		}
	}
}

// locateMeasurement places an alert that has no text to find -- a measurement
// -- and reports whether it could.
//
// It lands at the start of its block's first line: the file's for the summary,
// the heading's for a section, the paragraph's for a paragraph. Two kinds of
// block are placed by where they begin instead. A sentence is the one block
// that can begin mid-line, and it carries its paragraph's line: reported
// there, every sentence after the first landed on a position already taken
// and was dropped as a duplicate, so a sentence-scoped metric measured each
// sentence and reported one. And a block with no line of its own -- plain
// text is a single block with none, and its paragraphs and sentences inherit
// that -- has only its offset to say where it is. Plain text is also its own
// context, so those blocks are placed in the file's content.
func (f *File) locateMeasurement(a *Alert, blk nlp.Block, pad int) bool {
	if strings.HasPrefix(blk.Scope, "sentence") || blk.Line < 0 {
		ctx := blk.Context
		if ctx == "" {
			ctx = f.Content
		}
		if at := blk.SourceOffset(0); at >= 0 && at < len(ctx) {
			a.Line, a.Span = f.byteLoc(ctx, at, at, pad)
			return true
		}
	}
	if blk.Line >= 0 && blk.Line < len(f.Lines) {
		a.Line, a.Span = blk.Line+1, []int{1, 1}
		return true
	}
	return false
}

// commentRegion is the span of the source between a comment directive that
// turned a check off and the one that turned it back on. Positions are the
// 1-based (line, column) pairs alerts carry, so a located alert compares
// directly; an open region runs to the end of the file.
type commentRegion struct {
	begin [2]int
	end   [2]int
	open  bool
}

// DropDisabled removes the alerts that fall inside a comment region, for
// the regions recorded after those alerts were added.
func (f *File) DropDisabled() {
	if len(f.regions) == 0 {
		return
	}
	kept := f.Alerts[:0]
	for _, a := range f.Alerts {
		if !f.RegionDisabled(a.Check, a.Match, a.Line, a.Span[0]) {
			kept = append(kept, a)
		}
	}
	f.Alerts = kept
}

// UpdateComments sets a new status based on comment.
func (f *File) UpdateComments(comment string) {
	f.UpdateCommentsAt(comment, -1)
}

// UpdateCommentsAt sets a new status based on comment, which begins at byte
// offset `off` of the file's content, or -1 when its position isn't known.
//
// The position is what lets a directive work inside a block. The toggles are
// read once per block, so a NO/YES pair inside one paragraph -- which is what
// a deep continuation indent makes of them, since an indent of four or more
// past the list's content column fails CommonMark's HTML-block test and
// leaves the comments inline -- has cancelled out by the time the paragraph
// is linted. The recorded region suppresses the located alerts instead.
func (f *File) UpdateCommentsAt(comment string, off int) {
	// A region too, since a footnote's text is walked where the document
	// renders it, at the end, not where it is written.
	if comment == "vale off" { //nolint:gocritic
		f.setComment("off", true, off)
	} else if comment == "vale on" {
		f.setComment("off", false, off)
	} else if commentControlMatchesRE.MatchString(comment) {
		check := commentControlMatchesRE.FindStringSubmatch(comment)
		if len(check) == 4 {
			var parts []string
			if err := json.Unmarshal([]byte(check[2]), &parts); err == nil {
				for i := range parts {
					f.setComment(check[1]+"["+parts[i]+"]", check[3] == "NO", off)
				}
			}
		}
	} else if commentControlRE.MatchString(comment) {
		check := commentControlRE.FindStringSubmatch(comment)
		if len(check) == 3 {
			f.setComment(check[1], check[2] == "NO" || check[2] == "off", off)
		}
	} else if commentStyleRE.MatchString(comment) {
		for _, style := range f.BaseStyles {
			f.Comments[style] = true
		}
		check := commentStyleRE.FindStringSubmatch(comment)
		for _, style := range strings.Split(check[1], ", ") {
			f.Comments[style] = false
		}
	}
}

// setComment flips one directive key and, when the directive's position is
// known, opens or closes the region it covers.
func (f *File) setComment(key string, disabled bool, off int) {
	f.Comments[key] = disabled
	if off < 0 {
		return
	}
	if off > len(f.Content) {
		off = len(f.Content)
	}

	line, span := locFromByteOffset(f.Content, f.lineStarts(f.Content), off, off, 0)
	at := [2]int{line, span[0]}

	if disabled {
		if n := len(f.regions[key]); n > 0 && f.regions[key][n-1].open {
			return
		}
		if f.regions == nil {
			f.regions = map[string][]commentRegion{}
		}
		f.regions[key] = append(f.regions[key], commentRegion{begin: at, open: true})
	} else if n := len(f.regions[key]); n > 0 && f.regions[key][n-1].open {
		f.regions[key][n-1].end = at
		f.regions[key][n-1].open = false
	}
}

// RegionDisabled reports whether a comment directive covers check at the
// given location -- a 1-based line and column, as alerts carry them.
func (f *File) RegionDisabled(check, match string, line, col int) bool {
	if len(f.regions) == 0 {
		return false
	}

	keys := []string{"off", check}
	if style := StyleName(check); style != check {
		keys = append(keys, style)
	}
	if match != "" {
		keys = append(keys, check+"["+match+"]")
	}

	at := [2]int{line, col}
	for _, key := range keys {
		for _, r := range f.regions[key] {
			after := r.begin[0] < at[0] || (r.begin[0] == at[0] && r.begin[1] <= at[1])
			before := r.open || at[0] < r.end[0] || (at[0] == r.end[0] && at[1] < r.end[1])
			if after && before {
				return true
			}
		}
	}
	return false
}

// QueryComments checks if there has been an in-text comment for this check.
func (f *File) QueryComments(check string) bool {
	if f.Comments["off"] {
		return true
	}
	if style, _, ok := strings.Cut(check, "."); ok {
		if status := f.Comments[style]; status {
			return true
		}
	}
	if status := f.Comments[check]; status {
		return true
	}
	return false
}

// ruleSetting is what a file's configuration says of one rule: the name it
// knows the rule by, and whether it runs it.
type ruleSetting struct {
	rule string
	run  bool
}

// Configured returns what Configure was told of the rule called name, and
// whether it has been told.
func (f *File) Configured(name string) (string, bool, bool) {
	set, known := f.configured[name]
	return set.rule, set.run, known
}

// Configure records that the configuration knows name as rule, and whether
// it runs it. A file's blocks are linted one after another, so this is not
// guarded.
func (f *File) Configure(name, rule string, run bool) {
	if f.configured == nil {
		f.configured = map[string]ruleSetting{}
	}
	f.configured[name] = ruleSetting{rule: rule, run: run}
}

// ScopedSet returns the set a rule builds once from another scope's values,
// building it the first time it is asked for.
func (f *File) ScopedSet(key string, build func() map[string]bool) map[string]bool {
	if set, ok := f.scopedSets[key]; ok {
		return set
	}
	if f.scopedSets == nil {
		f.scopedSets = map[string]map[string]bool{}
	}
	set := build()
	f.scopedSets[key] = set
	return set
}

// SuspendComments sets the comments' switches aside and returns a function
// that puts them back. A block linted out of the page's order is judged by
// where its alert lands, which RegionDisabled knows, not by the switches
// as the last comment read left them.
func (f *File) SuspendComments() func() {
	saved := f.Comments
	f.Comments = map[string]bool{}
	return func() { f.Comments = saved }
}

// ResetComments resets the state of all checks back to active.
func (f *File) ResetComments() {
	for check := range f.Comments {
		if check != "off" {
			f.Comments[check] = false
		}
	}
}

// SetMetaScope sets an optional scope appended to each check's scope, giving
// it extra context. It lives on the file because files are linted
// concurrently.
func (f *File) SetMetaScope(scope string) {
	if scope != "" {
		f.MetaScope = "." + scope
	} else {
		f.MetaScope = ""
	}
}

// Level returns the level `name` should report at in this file, falling back
// to the level it was compiled with.
//
// A rule's own level covers it; a level set for its style covers the rest of
// that style, mirroring how the two are resolved at compile time.
func (f *File) Level(name, compiled string) string {
	if level, ok := f.Levels[name]; ok {
		return level
	} else if level, ok = f.Levels[StyleName(name)]; ok {
		return level
	}
	return compiled
}

// sentenceLengthSD is the standard deviation of the words per sentence: how
// much the sentences vary in length, which a document of one long sentence
// after another and a document of short ones both put at zero.
func sentenceLengthSD(doc *summarize.Document) float64 {
	n := float64(len(doc.Sentences))
	if n == 0 {
		return 0
	}
	mean := 0.0
	for _, s := range doc.Sentences {
		mean += float64(s.Length)
	}
	mean /= n
	sum := 0.0
	for _, s := range doc.Sentences {
		d := float64(s.Length) - mean
		sum += d * d
	}
	return math.Sqrt(sum / n)
}

// droppedWarned holds the pairs of sections warnDroppedStyles has reported.
var droppedWarned sync.Map

// warnDroppedStyles says, once per pair of sections, when a project's
// section replaces styles a package's section turned on and leaves some
// out: the package's own section is in a file the project never sees.
func warnDroppedStyles(cfg *Config, from, to string, before, after []string) {
	pkg := packageOf(cfg.StyleSources[from])
	if pkg == "" || packageOf(cfg.StyleSources[to]) != "" || len(after) == 0 {
		return
	}
	var dropped []string
	for _, s := range before {
		if !StringInSlice(s, after) {
			dropped = append(dropped, s)
		}
	}
	if len(dropped) == 0 {
		return
	}
	if _, seen := droppedWarned.LoadOrStore(from+"\x00"+to, true); seen {
		return
	}
	Warn(fmt.Sprintf("[%s] replaces the styles the %s package turns on for its files (%s). To keep them, list them too: BasedOnStyles = %s",
		to, pkg, strings.Join(dropped, ", "), strings.Join(append(dropped, after...), ", ")))
}
