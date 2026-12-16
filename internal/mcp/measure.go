package mcp

import (
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/lint"
	"github.com/vale-cli/vale/v3/internal/system"
)

// Measured mode for audit_style: the static cost model says what a rule should
// cost, this says what it did.
//
// Two numbers, because they answer different questions. The compile floor is
// the whole style over an empty input -- no text, so all of it is startup, and
// on a short document that is most of the wall clock. Then each rule's own time
// over the sample, ranked slowest first, with alerts-per-millisecond beside it:
// a rule that is expensive *and* rarely fires is the one worth pruning, and
// neither number says that on its own.
//
// Per-rule time comes from lint.RuleHook, so every rule is measured inside one
// ordinary run and the setup they share is paid once, as it is in a real one.
// Timing them separately instead charged each of them for the whole tagger.

// measuredRule is one rule's cost over the sample.
type measuredRule struct {
	Rule        string  `json:"rule"`
	LintMs      float64 `json:"lintMs"`
	Alerts      int     `json:"alerts"`
	AlertsPerMs float64 `json:"alertsPerMs"`
	Note        string  `json:"note,omitempty"`
	Error       string  `json:"error,omitempty"`
}

type measuredResult struct {
	CompileFloorMs float64        `json:"compileFloorMs"`
	LintMs         float64        `json:"lintMs"`
	SampleBytes    int            `json:"sampleBytes"`
	Rules          []measuredRule `json:"rules"`
	Measured       int            `json:"measured"`
	Idle           int            `json:"idle,omitempty"`
	// FixableMs is the time of the rules an upgrade finding would speed up.
	FixableMs float64 `json:"fixableMs,omitempty"`
	Note      string  `json:"note"`
}

// measureRuns is how many times each measurement repeats; the median is kept.
// Three is enough to drop a scheduling outlier without turning an audit into a
// benchmark suite.
const measureRuns = 3

// measureStyle times a style package over sample text.
//
// One run of the whole style per repetition, with RuleHook attributing time as
// it goes: no rule is measured apart from the others, so none of them pays
// twice for the tagger. Every rule in the package is reported, including the
// ones the sample never exercised -- a rule that did not run is a fact about
// the sample, and silently dropping it would read as a rule that cost nothing.
func measureStyle(fs *system.MemFS, files map[string]string, text, format string) (measuredResult, error) {
	out := measuredResult{Rules: []measuredRule{}, SampleBytes: len(text)}

	if format == "" {
		format = "md"
	}

	// The floor: the whole style, no text. Everything it spends here is
	// compilation, which is paid whether or not a rule ever fires.
	ini, skipped := measureConfig(fs, files, format)

	floor, err := timeStyle(fs, files, ini, "", format)
	if err != nil {
		return out, err
	}
	out.CompileFloorMs = floor

	// Per-rule time, median over the repetitions, plus what each rule found.
	runs := map[string][]float64{}
	alerts := map[string]int{}
	var wall []float64

	for i := 0; i < measureRuns; i++ {
		took := map[string]time.Duration{}
		linted, ms, rerr := runWithHook(fs, files, ini, text, format, took)
		if rerr != nil {
			return out, rerr
		}
		wall = append(wall, ms)
		for name, d := range took {
			runs[name] = append(runs[name], float64(d.Microseconds())/1000)
		}
		if i == 0 {
			for _, f := range linted {
				for _, al := range f.Alerts {
					alerts[al.Check]++
				}
			}
		}
	}

	sort.Float64s(wall)
	out.LintMs = round(wall[len(wall)/2])

	refs := ruleRefs(files)
	for _, path := range ruleFiles(files) {
		name := refs[path]
		row := measuredRule{Rule: name, Alerts: alerts[name]}
		if why, ok := skipped[core.StyleName(name)]; ok {
			row.Error = "its style doesn't load on its own, so it was left out: " + why
			out.Idle++
		} else if times := runs[name]; len(times) > 0 {
			sort.Float64s(times)
			row.LintMs = round(times[len(times)/2])
			if row.LintMs > 0 {
				row.AlertsPerMs = round(float64(row.Alerts) / row.LintMs)
			}
		} else {
			row.Note = "did not run on this sample: out of scope, below MinAlertLevel, or the sample has no block it applies to"
			out.Idle++
		}
		out.Rules = append(out.Rules, row)
	}
	out.Measured = len(out.Rules) - out.Idle

	sort.SliceStable(out.Rules, func(i, j int) bool {
		return out.Rules[i].LintMs > out.Rules[j].LintMs
	})

	out.Note = measuredNote(out)
	return out, nil
}

// runWithHook lints the sample once with every rule enabled, attributing time
// per rule as the linter goes.
func runWithHook(fs *system.MemFS, files map[string]string, ini, text, format string, took map[string]time.Duration) ([]*core.File, float64, error) {
	if err := loadFiles(fs, files); err != nil {
		return nil, 0, err
	}
	cfg, err := core.LoadConfigFromStringFS(fs, ini)
	if err != nil {
		return nil, 0, err
	}
	linter, err := lint.NewLinter(cfg)
	if err != nil {
		return nil, 0, err
	}
	linter.RuleHook = func(name string, d time.Duration) {
		took[name] += d
	}

	name, err := inputName(format)
	if err != nil {
		return nil, 0, err
	}
	start := system.Clock()
	linted, err := linter.LintStringAs(text, name)
	if err != nil {
		return nil, 0, err
	}
	return linted, float64((system.Clock() - start).Microseconds()) / 1000, nil
}

// timeStyle returns the median wall time of linting text with these files.
func timeStyle(fs *system.MemFS, files map[string]string, ini, text, format string) (float64, error) {
	var runs []float64
	for i := 0; i < measureRuns; i++ {
		if err := loadFiles(fs, files); err != nil {
			return 0, err
		}
		cfg, err := core.LoadConfigFromStringFS(fs, ini)
		if err != nil {
			return 0, err
		}

		start := system.Clock()
		linter, lerr := lint.NewLinter(cfg)
		if lerr != nil {
			return 0, lerr
		}
		name, lerr := inputName(format)
		if lerr != nil {
			return 0, lerr
		}
		if _, lerr = linter.LintStringAs(text, name); lerr != nil {
			return 0, lerr
		}
		runs = append(runs, float64((system.Clock()-start).Microseconds())/1000)
	}

	sort.Float64s(runs)
	return runs[len(runs)/2], nil
}

// styleOf names the styles the supplied rules belong to, as a
// BasedOnStyles value, taken from the paths the audit already parses:
// styles/<Style>/<Rule>.yml. Only rule files count: a filter or a template
// under config/ is no style, and naming one stopped the run ("Style
// 'filters' isn't on the StylesPath"). Every style is named, in order, so a
// project with several is measured whole and the same way each time.
// rulesStylesPath is where the supplied rules' styles live: whatever comes before
// <Style>/<Rule>.yml in their paths. A project is free to call it anything
// (`_vale`, `.github/styles`, `doc/.vale`), or to have no folder at all, and
// a style measured as if it were under `styles/` isn't found when it's not.
// Where the rules disagree, the folder most of them are under.
func rulesStylesPath(files map[string]string) string {
	counts := map[string]int{}
	for _, path := range ruleFiles(files) {
		parts := strings.Split(strings.Trim(path, "/"), "/")
		if len(parts) < 2 {
			continue
		}
		counts[joinDir(parts[:len(parts)-2])]++
	}
	// A rule in a subfolder of its style, Style/sub/Rule.yml, looks like one
	// a level down. Its rules belong to the folder its style sits in.
	for dir, n := range counts {
		for up := dir; up != "."; {
			at := strings.LastIndexByte(up, '/')
			parent := "."
			if at >= 0 {
				parent = up[:at]
			}
			if counts[parent] > 0 && parent != dir {
				counts[parent] += n
				delete(counts, dir)
				break
			}
			up = parent
		}
	}
	best, most := "styles", 0
	for dir, n := range counts {
		if n > most || n == most && dir < best {
			best, most = dir, n
		}
	}
	return best
}

func joinDir(parts []string) string {
	if len(parts) == 0 {
		return "."
	}
	return strings.Join(parts, "/")
}

// ruleRefs names each rule as the engine does: Style.Rule, and
// Style.sub.Rule for one in a subfolder of its style.
func ruleRefs(files map[string]string) map[string]string {
	root := rulesStylesPath(files)
	out := map[string]string{}
	for _, path := range ruleFiles(files) {
		rel, ok := strings.CutPrefix(strings.Trim(path, "/"), root+"/")
		if root == "." {
			rel, ok = strings.Trim(path, "/"), true
		}
		if parts := strings.Split(ruleFileRe.ReplaceAllString(rel, ""), "/"); ok && len(parts) >= 2 {
			out[path] = strings.Join(parts, ".")
		} else {
			out[path] = ruleRef(path)
		}
	}
	return out
}

// measureConfig turns on every style. A View the package names comes too
// when its rules won't load without one: a scope it defines, such as a
// commit's body, is unknown otherwise. A View for another format, such as
// a notebook's, would read the sample as that format, so it's left out
// when it isn't needed. A style that won't load even alone, such as one
// that needs a dictionary its user supplies, is left out and returned.
func measureConfig(fs *system.MemFS, files map[string]string, format string) (string, map[string]string) {
	view := ""
	for path, text := range files {
		if path == ".vale.ini" || strings.HasSuffix(path, "/.vale.ini") {
			if m := iniView.FindStringSubmatch(text); m != nil {
				view = "\n[*." + format + "]\nView = " + m[1] + "\n"
				break
			}
		}
	}
	root := rulesStylesPath(files)
	build := func(styles []string) (string, error) {
		ini := "StylesPath = " + root + "\nMinAlertLevel = suggestion\n\n[*]\nBasedOnStyles = " + strings.Join(styles, ", ") + "\n"
		err := loads(fs, files, ini)
		if err != nil && view != "" && loads(fs, files, ini+view) == nil {
			return ini + view, nil
		}
		return ini, err
	}

	styles := strings.Split(styleOf(files), ", ")
	ini, err := build(styles)
	if err == nil || len(styles) < 2 {
		return ini, nil
	}
	skipped := map[string]string{}
	var kept []string
	for _, style := range styles {
		if _, serr := build([]string{style}); serr != nil {
			skipped[style] = loadError(serr)
		} else {
			kept = append(kept, style)
		}
	}
	if len(kept) == 0 || len(skipped) == 0 {
		return ini, nil
	}
	if trimmed, terr := build(kept); terr == nil {
		return trimmed, skipped
	}
	return ini, nil
}

// loadError is what went wrong, without the error's title.
func loadError(err error) string {
	var verr *core.Error
	if errors.As(err, &verr) && verr.Msg != "" {
		return firstLine(verr.Msg)
	}
	return firstLine(err.Error())
}

func loads(fs *system.MemFS, files map[string]string, ini string) error {
	if err := loadFiles(fs, files); err != nil {
		return err
	}
	cfg, err := core.LoadConfigFromStringFS(fs, ini)
	if err != nil {
		return err
	}
	_, err = lint.NewLinter(cfg)
	return err
}

var iniView = regexp.MustCompile(`(?m)^\s*View\s*=\s*(\S+)`)

func styleOf(files map[string]string) string {
	seen := map[string]bool{}
	var styles []string
	refs := ruleRefs(files)
	for _, path := range ruleFiles(files) {
		ref := refs[path]
		if i := strings.IndexByte(ref, '.'); i > 0 && !seen[ref[:i]] {
			seen[ref[:i]] = true
			styles = append(styles, ref[:i])
		}
	}
	if len(styles) == 0 {
		return "MCP"
	}
	return strings.Join(styles, ", ")
}

func round(f float64) float64 {
	return float64(int(f*1000+0.5)) / 1000
}

// measuredNote states what the numbers are, and says outright when rules in the
// package never ran.
func measuredNote(r measuredResult) string {
	note := fmt.Sprintf(
		"%.1f ms of this style is compilation, before any text is read; linting %d bytes then took %.1f ms. Per-rule times are attributed inside that single run, so the tokenization and tagging every rule shares is paid once rather than charged to each. A rule that is slow *and* low on alertsPerMs is the one worth pruning.",
		r.CompileFloorMs, r.SampleBytes, r.LintMs)
	if r.Idle > 0 {
		note += fmt.Sprintf(" %d rule(s) never ran on this sample and are listed at 0 ms; that is a fact about the sample, not about them.", r.Idle)
	}
	return note
}
