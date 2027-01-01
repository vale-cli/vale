package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/lint"
	"github.com/vale-cli/vale/v3/internal/system"
)

// maxFixPasses bounds how often a page is linted again for the fixes a
// pass left: a rule whose fix does not satisfy it would otherwise never end.
const maxFixPasses = 10

// A fixEdit is one unambiguous fix, resolved to the byte span it rewrites.
type fixEdit struct {
	begin, end int
	text       string
	check      string
	line, col  int
	// exact is a fix to the page as written, from a rule that reads it so.
	exact bool
	// lead is where a removal that opened its sentence ends: past it, up to
	// `end`, is the letter that takes over the capital.
	lead int
	// match is what the alert matched, by which a fix that had to be
	// taken back is known again.
	match string
	// beside counts, for each other rule, what it reported at this text
	// and had no fix for, before the fix was made.
	beside map[string]int
	// alert is what the fix is for, and safe whether it needs no decision.
	alert core.Alert
	safe  bool
}

// A written is what a pass wrote to one file: the file as it was, and the
// fixes made to it. It is kept until the page has been linted again, which
// is what says whether each fix stands.
type written struct {
	before []byte
	edits  []fixEdit
}

// A placedAlert is an alert by the bytes it is on, and whether a fix
// would be made for it.
type placedAlert struct {
	check      string
	match      string
	begin, end int
	fixable    bool
}

// A fixSkip is an alert `--apply` chose not to touch, and why.
type fixSkip struct {
	Check  string `json:"Check"`
	Line   int    `json:"Line"`
	Span   []int  `json:"Span"`
	Reason string `json:"Reason"`
	// match is what the alert matched, for a fix that was taken back.
	match string
}

// A fixedFile is one file's report: what was written and what was left.
type fixedFile struct {
	Path    string    `json:"Path"`
	Applied int       `json:"Applied"`
	Skipped []fixSkip `json:"Skipped"`
	// deferred counts the fixes left for another pass: see resolveEdits.
	deferred int
	// reverted is the fixes that were made and taken back: see verify.
	reverted []fixSkip
	// planned is every fix there is, for a run that writes none.
	planned []plannedFix
}

// A plannedFix is a fix as the preview shows it: what to make of a match, and
// whether that needs a decision. More than one replacement always does.
type plannedFix struct {
	Check        string   `json:"Check"`
	Line         int      `json:"Line"`
	Span         []int    `json:"Span"`
	Match        string   `json:"Match"`
	Replacements []string `json:"Replacements"`
	Safe         bool     `json:"Safe"`
}

// applyFixes lints the given paths and writes each safe, unambiguous fix back
// to disk: an alert whose action resolves to exactly one suggestion that
// needs no decision, or any with `--all`, at a span no other fix touches.
// Without `--apply` it writes nothing and shows the fixes. Everything else is
// reported, not guessed at -- an alert with several suggestions, one whose fix
// overlaps another's, or one whose reported position no longer holds its
// match. A file with nothing to apply is never rewritten.
func applyFixes(paths []string, flags *core.CLIFlags) error {
	if len(paths) == 0 {
		return core.NewUsageError("fix", errors.New("at least one path expected"))
	}
	for _, p := range paths {
		if !system.FileExists(p) && !system.IsDir(p) {
			return core.NewUsageError("fix", fmt.Errorf("path '%s' does not exist", p))
		}
	}

	cfg, err := core.ReadPipeline(flags, false)
	if err != nil {
		return err
	}

	linter, err := lint.NewLinter(cfg)
	if err != nil {
		return err
	}

	// A pass fixes what it can, and the page is linted again. That says
	// what is left to fix: where two fixes to the page as written touched
	// the same text one was made and the other left, and a fix may be what
	// another rule then has a fix for. And it says whether each fix made
	// stands: one that leaves another rule reporting something new where
	// it was made, with no fix of its own, is taken back and left for a
	// person. So until a pass changes nothing.
	byPath := map[string]*fixedFile{}
	var order []string
	pending := map[string]*written{}
	rejected := map[string]map[string]bool{}
	for pass := 0; pass < maxFixPasses; pass++ {
		linted, lErr := linter.Lint(paths, flags.Glob)
		if lErr != nil {
			// Nothing says whether the last pass's fixes stand.
			if uErr := undo(pending); uErr != nil {
				return errors.Join(lErr, uErr)
			}
			return lErr
		}

		reverted := false
		for _, f := range linted {
			prev := pending[f.Path]
			if prev == nil {
				continue
			}
			delete(pending, f.Path)
			back, vErr := verify(f, prev, cfg)
			if vErr != nil {
				return vErr
			}
			if len(back) == 0 {
				continue
			}
			reverted = true
			total := byPath[f.Path]
			total.Applied -= len(back)
			total.reverted = append(total.reverted, back...)
			if rejected[f.Path] == nil {
				rejected[f.Path] = map[string]bool{}
			}
			for _, b := range back {
				rejected[f.Path][b.Check+"\x00"+b.match] = true
			}
		}
		if reverted {
			// The pages are not as they were linted: lint them again.
			continue
		}

		if !flags.Apply {
			return previewFixes(linted, cfg)
		}

		changed := false
		for _, f := range linted {
			report, made, fErr := fixFile(f, cfg, rejected[f.Path])
			if fErr != nil {
				return fErr
			}
			total, seen := byPath[f.Path]
			if !seen {
				total = &fixedFile{Path: f.Path}
				byPath[f.Path] = total
				order = append(order, f.Path)
			}
			total.Applied += report.Applied
			total.Skipped = report.Skipped
			if made != nil {
				pending[f.Path] = made
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	for _, total := range byPath {
		total.Skipped = append(total.Skipped, total.reverted...)
	}

	var reports []fixedFile
	for _, path := range order {
		if r := byPath[path]; r.Applied > 0 || len(r.Skipped) > 0 {
			reports = append(reports, *r)
		}
	}

	if flags.Output == "JSON" {
		return printJSON(reports)
	}

	for _, r := range reports {
		fmt.Printf("%s: applied %d, skipped %d\n", core.Printable(r.Path), r.Applied, len(r.Skipped))
		for _, s := range r.Skipped {
			fmt.Printf("  %d:%d\t%s\t%s\n", s.Line, s.Span[0], s.Check, s.Reason)
		}
	}

	return nil
}

// previewFixes shows the fixes in each file, and writes none of them.
func previewFixes(linted []*core.File, cfg *core.Config) error {
	type preview struct {
		Path    string       `json:"Path"`
		Fixes   []plannedFix `json:"Fixes"`
		Skipped []fixSkip    `json:"Skipped"`
	}
	previews := []preview{}
	safe, ask := 0, 0
	for _, f := range linted {
		report, _, err := fixFile(f, cfg, nil)
		if err != nil {
			return err
		}
		sort.SliceStable(report.planned, func(i, j int) bool {
			a, b := report.planned[i], report.planned[j]
			return a.Line < b.Line || a.Line == b.Line && a.Span[0] < b.Span[0]
		})
		// A fix that awaits a decision is shown as one, not as skipped.
		shown := map[string]bool{}
		for _, p := range report.planned {
			shown[fmt.Sprint(p.Check, p.Line, p.Span[0])] = true
			if p.Safe {
				safe++
			} else {
				ask++
			}
		}
		skipped := []fixSkip{}
		for _, s := range report.Skipped {
			if !shown[fmt.Sprint(s.Check, s.Line, s.Span[0])] {
				skipped = append(skipped, s)
			}
		}
		if len(report.planned) > 0 || len(skipped) > 0 {
			previews = append(previews, preview{Path: f.Path, Fixes: report.planned, Skipped: skipped})
		}
	}

	if cfg.Flags.Output == "JSON" {
		return printJSON(previews)
	}
	for _, p := range previews {
		fmt.Println(core.Printable(p.Path))
		for _, x := range p.Fixes {
			kind := "ask "
			if x.Safe {
				kind = "safe"
			}
			to := make([]string, len(x.Replacements))
			for i, r := range x.Replacements {
				if to[i] = strconv.Quote(r); r == "" {
					to[i] = "(remove)"
				}
			}
			fmt.Printf("  %d:%d\t%s\t%s -> %s\t%s\n", x.Line, x.Span[0], kind, strconv.Quote(x.Match), strings.Join(to, " | "), x.Check)
		}
		for _, s := range p.Skipped {
			fmt.Printf("  %d:%d\tskip\t%s\t%s\n", s.Line, s.Span[0], s.Reason, s.Check)
		}
	}
	fmt.Printf("%d safe, %d to decide. Nothing was written; --apply makes the safe ones.\n", safe, ask)
	return nil
}

// fixFile resolves and applies one file's fixes, reporting what it did and
// returning what it wrote, when it wrote anything. A fix that was made
// before and taken back is not made again. Without `--apply` it only plans.
func fixFile(f *core.File, cfg *core.Config, rejected map[string]bool) (fixedFile, *written, error) {
	report := fixedFile{Path: f.Path, Skipped: []fixSkip{}}

	raw, err := os.ReadFile(f.Path)
	if err != nil {
		return report, nil, err
	}
	starts := lineOffsets(raw)
	ext, meta := guardExt(f), frontMatterEnd(raw)

	skip := func(a core.Alert, reason string) {
		report.Skipped = append(report.Skipped, fixSkip{
			Check: a.Check, Line: a.Line, Span: a.Span, Reason: reason})
	}

	plan := func(a core.Alert, replacements []string, safe bool) {
		report.planned = append(report.planned, plannedFix{
			Check: a.Check, Line: a.Line, Span: a.Span, Match: a.Match, Replacements: replacements, Safe: safe})
	}

	// Identical matches of a rule are resolved once.
	type resolved struct {
		suggestions []string
		err         string
	}
	cache := map[string]resolved{}

	var candidates []fixEdit
	for _, a := range f.SortedAlerts() {
		if a.Action.Name == "" || rejected[a.Check+"\x00"+a.Match] {
			continue
		}

		// The lint pass has usually resolved the fix already, and what it
		// resolved is this alert's own: two alerts with the same match may
		// be fixed differently, a list's third item and its fifth. Spelling
		// leaves it unresolved: its suggestions are only words like this one.
		if isGuess(a) {
			skip(a, "needs a decision")
			continue
		}
		got := resolved{suggestions: a.Suggestions}
		if len(got.suggestions) == 0 {
			key := a.Check + "\x00" + a.Match
			cached, ok := cache[key]
			if !ok {
				suggestions, fErr := check.FixAlert(a, cfg)
				if fErr != nil {
					cached.err = fErr.Error()
				}
				cached.suggestions = suggestions
				cache[key] = cached
			}
			got = cached
		}

		if got.err != "" {
			skip(a, got.err)
			continue
		}
		if n := len(got.suggestions); n != 1 {
			skip(a, fmt.Sprintf("%d suggestions", n))
			if n > 1 {
				plan(a, got.suggestions, false)
			}
			continue
		}

		begin, end, ok := byteSpan(raw, starts, a)
		if !ok {
			skip(a, "match is not at its reported position")
			continue
		}
		text, lead := got.suggestions[0], 0
		safe := safeFix(a.Match, text)
		if text == "" && !a.Action.Exact {
			if to, first := openSentence(raw, begin, end); first != "" {
				lead, end, text = to, to+len(first), strings.ToUpper(first)
			} else {
				begin, end = widenRemoval(raw, begin, end)
			}
		}
		if a.Action.Exact && a.Action.Name == "remove" && len(a.Action.Params) == 1 && a.Action.Params[0] == "line" {
			// `remove` of `line`: the lines the match is on, whole.
			begin = bytes.LastIndexByte(raw[:begin], '\n') + 1
			if eol := bytes.IndexByte(raw[end:], '\n'); eol >= 0 {
				end += eol + 1
			} else {
				end = len(raw)
			}
		}

		if a.Action.Exact {
			begin, end, text = insertion(raw, begin, end, text)
		}

		edit := fixEdit{
			begin: begin, end: end, text: text,
			lead: lead, check: a.Check, line: a.Line, col: a.Span[0], exact: a.Action.Exact, match: a.Match}
		if reason := guard(raw, edit, ext, meta); reason != "" {
			skip(a, reason)
			continue
		}
		if !safe && !cfg.Flags.All {
			skip(a, "needs a decision")
			plan(a, got.suggestions, false)
			continue
		}
		a.Suggestions = got.suggestions
		edit.alert, edit.safe = a, safe
		candidates = append(candidates, edit)
	}

	kept := resolveEdits(candidates, &report)
	kept, broke := guardData(raw, kept, ext, meta)
	for _, e := range broke {
		report.Skipped = append(report.Skipped, fixSkip{
			Check: e.check, Line: e.line, Span: []int{e.col}, Reason: "its fix would change how the data around it reads"})
	}
	for _, e := range kept {
		plan(e.alert, e.alert.Suggestions, e.safe)
	}
	if len(kept) == 0 || !cfg.Flags.Apply {
		report.Applied = 0
		return report, nil, nil
	}

	// What each other rule reports at the text of a fix, and has no fix
	// for, before the fix is made: verify asks the same afterwards.
	placed := placeAlerts(raw, f.SortedAlerts(), cfg)
	for i := range kept {
		kept[i].beside = besideCounts(placed, kept[i].check, kept[i].begin, kept[i].end)
	}

	out := rewrite(raw, kept)

	mode := fs.FileMode(0o600)
	if info, sErr := os.Stat(f.Path); sErr == nil {
		mode = info.Mode()
	}
	if err = os.WriteFile(f.Path, out, mode); err != nil { //nolint:gosec // the file being fixed
		return report, nil, err
	}

	report.Applied = len(kept)
	return report, &written{before: raw, edits: kept}, nil
}

// undo puts back each file as it was before the pass that wrote it.
func undo(pending map[string]*written) error {
	for path, prev := range pending {
		if err := os.WriteFile(path, prev.before, 0o600); err != nil { // an existing file keeps its mode
			return err
		}
	}
	return nil
}

// rewrite is a file with the given fixes made, in the order they lie.
func rewrite(raw []byte, edits []fixEdit) []byte {
	out := make([]byte, 0, len(raw))
	last := 0
	for _, e := range edits {
		out = append(out, raw[last:e.begin]...)
		out = append(out, e.text...)
		last = e.end
	}
	return append(out, raw[last:]...)
}

// placeAlerts is a file's alerts by the bytes each is on, and whether a
// fix would be made for it: it has an action that comes to one suggestion.
func placeAlerts(raw []byte, alerts []core.Alert, cfg *core.Config) []placedAlert {
	starts := lineOffsets(raw)
	placed := make([]placedAlert, 0, len(alerts))
	for _, a := range alerts {
		if len(a.Span) != 2 || a.Line < 1 || a.Line > len(starts) || a.Span[0] < 1 {
			continue
		}
		ls := starts[a.Line-1]
		le := len(raw)
		if a.Line < len(starts) {
			le = starts[a.Line]
		}
		at := runeIndex(string(raw[ls:le]), a.Span[0]-1)
		if at < 0 {
			continue
		}
		fixable := false
		if a.Action.Name != "" && !isGuess(a) {
			suggestions := a.Suggestions
			if len(suggestions) == 0 {
				suggestions, _ = check.FixAlert(a, cfg)
			}
			fixable = len(suggestions) == 1 && (cfg.Flags.All || safeFix(a.Match, suggestions[0]))
		}
		placed = append(placed, placedAlert{
			check: a.Check, match: a.Match, begin: ls + at, end: ls + at + max(len(a.Match), 1), fixable: fixable})
	}
	return placed
}

// besideCounts is, for each rule but the fix's own, how many alerts it has
// on or beside the given text that no fix would be made for.
func besideCounts(placed []placedAlert, own string, begin, end int) map[string]int {
	counts := map[string]int{}
	for _, p := range placed {
		if p.check != own && !p.fixable && p.begin <= end && p.end >= begin {
			counts[p.check]++
		}
	}
	return counts
}

// verify asks of the fixes a pass made to a file, now that the file has
// been linted again, whether each stands. A fix stands unless another rule
// now reports something where it was made that it did not report before,
// and that nothing will fix: a word taken out that leaves a comma hanging,
// a blank line added where a rule wants none. Nor does it stand if its own
// rule reports what it did before. Such a fix is taken back,
// the file written without it, and it is returned to be reported. What a
// fix leaves for another rule's fix to tidy is left to that fix.
func verify(f *core.File, made *written, cfg *core.Config) ([]fixSkip, error) {
	raw, err := os.ReadFile(f.Path)
	if err != nil {
		return nil, err
	}
	if string(raw) != string(rewrite(made.before, made.edits)) {
		// Not the file this pass wrote: nothing can be said of it.
		return nil, nil
	}
	placed := placeAlerts(raw, f.SortedAlerts(), cfg)

	var back []fixSkip
	var stand []fixEdit
	shift := 0
	for _, e := range made.edits {
		begin := e.begin + shift
		end := begin + len(e.text)
		shift += len(e.text) - (e.end - e.begin)

		reason := ""
		for rule, n := range besideCounts(placed, e.check, begin, end) {
			if n > e.beside[rule] && (reason == "" || rule < reason) {
				reason = rule
			}
		}
		if reason != "" {
			reason = "its fix leaves " + reason + " something new to report"
		}
		// Its own rule reporting the same match inside what the fix wrote
		// is a fix that fixed nothing, and would be made again on every
		// pass. The same match beside it is not: a heading that ends `..`
		// loses one full stop to a fix and has the other to lose.
		for _, p := range placed {
			if e.match != "" && p.check == e.check && p.match == e.match &&
				p.begin >= begin && p.begin+len(p.match) <= end {
				reason = "its fix leaves its own rule reporting the same thing"
			}
		}
		if reason == "" {
			stand = append(stand, e)
			continue
		}
		back = append(back, fixSkip{
			Check: e.check, Line: e.line, Span: []int{e.col}, match: e.match, Reason: reason})
	}
	if len(back) == 0 {
		return nil, nil
	}

	mode := fs.FileMode(0o600)
	if info, sErr := os.Stat(f.Path); sErr == nil {
		mode = info.Mode()
	}
	if err = os.WriteFile(f.Path, rewrite(made.before, stand), mode); err != nil {
		return nil, err
	}
	return back, nil
}

// resolveEdits orders the candidates and keeps the ones that stand alone.
// Two rules asking for the same rewrite collapse into one; a span touched by
// two different rewrites is a conflict, and every member of an overlapping
// cluster is reported rather than resolved.
func resolveEdits(candidates []fixEdit, report *fixedFile) []fixEdit {
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].begin != candidates[j].begin {
			return candidates[i].begin < candidates[j].begin
		}
		return candidates[i].end < candidates[j].end
	})

	deduped := candidates[:0]
	for _, c := range candidates {
		n := len(deduped)
		if n > 0 && deduped[n-1].begin == c.begin &&
			deduped[n-1].end == c.end && deduped[n-1].text == c.text {
			continue
		}
		deduped = append(deduped, c)
	}

	// A removal that opened its sentence reaches the next word only to
	// capitalize it. A fix to that word is not in conflict: it is left for
	// the next pass, which reads the word as it then is.
	candidates, deduped = deduped, deduped[:0]
	for _, c := range candidates {
		if n := len(deduped); n > 0 {
			prev := deduped[n-1]
			if prev.lead > 0 && c.begin >= prev.lead && c.begin < prev.end {
				report.deferred++
				continue
			}
		}
		deduped = append(deduped, c)
	}

	var kept []fixEdit
	for i := 0; i < len(deduped); {
		j, maxEnd := i+1, deduped[i].end
		for j < len(deduped) && deduped[j].begin < maxEnd {
			maxEnd = max(maxEnd, deduped[j].end)
			j++
		}

		markup := true
		for k := i; k < j; k++ {
			markup = markup && deduped[k].exact
		}
		switch {
		case j == i+1:
			kept = append(kept, deduped[i])
		case markup:
			// Fixes to the page as written that touch the same text are
			// not two opinions of it, as two rewrites of a phrase are: a
			// heading wants a blank line above it and another below. The
			// first is made, and the rest are found again on the page it
			// leaves.
			kept = append(kept, deduped[i])
			report.deferred += j - i - 1
		default:
			names := make([]string, 0, j-i)
			for k := i; k < j; k++ {
				names = append(names, deduped[k].check)
			}
			for k := i; k < j; k++ {
				report.Skipped = append(report.Skipped, fixSkip{
					Check: deduped[k].check,
					Line:  deduped[k].line,
					Span:  []int{deduped[k].col},
					Reason: "overlaps " + strings.Join(
						append(names[:k-i:k-i], names[k-i+1:]...), ", "),
				})
			}
		}
		i = j
	}

	return kept
}

// insertion narrows a fix that keeps its match and adds to it down to what
// it adds, and where. A rule that wants a blank line above a heading says
// so by rewriting the heading's line with one before it, and a rule that
// wants one below the line above says so by rewriting that: narrowed, the
// two are the same line put in the same place, and are made once. And a
// line that wants one above and one below is two fixes side by side, not
// two rewrites of it.
func insertion(raw []byte, begin, end int, text string) (int, int, string) {
	match := string(raw[begin:end])
	switch {
	case match == "" || text == match:
		return begin, end, text
	case strings.HasSuffix(text, match):
		return begin, begin, strings.TrimSuffix(text, match)
	case strings.HasPrefix(text, match):
		added := strings.TrimPrefix(text, match)
		// A line added after a line's end is that line added before the
		// start of the next.
		if strings.HasPrefix(added, "\n") && end < len(raw) && raw[end] == '\n' {
			return end + 1, end + 1, added[1:] + "\n"
		}
		return end, end, added
	}
	return begin, end, text
}

// widenRemoval takes one adjacent space along with a removed match, so
// deleting a word does not leave two spaces behind: the one after it when
// nothing before it needs the space, otherwise the one before, when nothing
// after it does. A match against a word, `Wait... what`, leaves the space.
func widenRemoval(raw []byte, begin, end int) (int, int) {
	if end < len(raw) && raw[end] == ' ' {
		before := bytes.TrimRight(raw[:begin], removalMarks)
		r, _ := utf8.DecodeLastRune(before)
		if len(before) == 0 || unicode.IsSpace(r) || strings.ContainsRune("([{<“‘—–-/", r) {
			return begin, end + 1
		}
		return begin, end
	}
	if begin > 0 && raw[begin-1] == ' ' {
		after := bytes.TrimLeft(raw[end:], removalMarks)
		r, _ := utf8.DecodeRune(after)
		if len(after) == 0 || unicode.IsSpace(r) || strings.ContainsRune(".,;:!?)]}>”’…—–", r) {
			return begin - 1, end
		}
	}
	return begin, end
}

// openSentence reports where the word after a removed match starts, and its
// first letter, when the match opened a sentence with a capital that word now
// needs. A comma that set the match off goes with it. There is no letter to
// give when the word is not a plain lowercase one, as `iOS` is not.
func openSentence(raw []byte, begin, end int) (int, string) {
	r, _ := utf8.DecodeRune(raw[begin:end])
	if !unicode.IsUpper(r) {
		return 0, ""
	}

	before := bytes.TrimRight(raw[:begin], removalMarks+" ")
	last, _ := utf8.DecodeLastRune(before)
	if len(before) > 0 && !strings.ContainsRune("\n.?!:>#-+|()[]“‘", last) {
		return 0, ""
	}

	rest := bytes.TrimPrefix(raw[end:], []byte(","))
	word := bytes.TrimLeft(rest, " ")
	if len(word) == len(rest) {
		return 0, ""
	}
	first, size := utf8.DecodeRune(word)
	if !unicode.IsLower(first) {
		return 0, ""
	}
	for _, c := range string(word[size:]) {
		if unicode.IsUpper(c) {
			return 0, ""
		}
		if !unicode.IsLetter(c) {
			break
		}
	}
	return len(raw) - len(word), string(first)
}

// removalMarks open or close text alike, so what is past them decides.
const removalMarks = "*_\"'`"

// byteSpan maps an alert's line and character columns onto the bytes of the
// file as it sits on disk, refusing the mapping unless those bytes are the
// alert's own match -- the file may have changed since the lint pass, or the
// span may describe text extraction rewrote.
func byteSpan(raw []byte, starts []int, a core.Alert) (int, int, bool) {
	if len(a.Span) != 2 || a.Span[0] < 1 || a.Span[1] < a.Span[0] ||
		a.Line < 1 || a.Line > len(starts) {
		return 0, 0, false
	}

	ls := starts[a.Line-1]
	le := len(raw)
	if a.Line < len(starts) {
		le = starts[a.Line]
	}
	line := string(raw[ls:le])

	begin := runeIndex(line, a.Span[0]-1)
	if begin < 0 {
		return 0, 0, false
	}

	// The match starts on the alert's line and runs as far as it does: a
	// rule about markup may match a heading and its underline, or the
	// line ending itself.
	b := ls + begin
	e := b + len(a.Match)
	if a.Span[1]-a.Span[0]+1 != utf8.RuneCountInString(a.Match) ||
		e > len(raw) || string(raw[b:e]) != a.Match {
		return 0, 0, false
	}
	return b, e, true
}

// runeIndex returns the byte index of the n-th rune of s, or -1 when s ends
// first.
func runeIndex(s string, n int) int {
	i := 0
	for ; n > 0; n-- {
		if i >= len(s) {
			return -1
		}
		_, w := utf8.DecodeRuneInString(s[i:])
		i += w
	}
	return i
}

// lineOffsets returns the byte offset at which each line of raw begins.
func lineOffsets(raw []byte) []int {
	starts := []int{0}
	for i, b := range raw {
		if b == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}
