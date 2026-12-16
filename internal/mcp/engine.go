package mcp

import (
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/lint"
	"github.com/vale-cli/vale/v3/internal/system"
)

// The engine operations behind the tools. A rule is compiled and run alone,
// in memory, over the project's assets: nothing a tool does touches the disk.

// staged is what the tool being run lays under the rule it is given: the
// project's own StylesPath, so a script, a dictionary or a module the rule
// names resolves, and where in it the rule goes. The server answers one call
// at a time, so one of these is enough.
var staged struct {
	assets      map[string]string
	style, name string
}

// rulePath is where the rule under test is put, and ruleINI the
// configuration that runs it alone.
func rulePath() string {
	return stylesRoot + "/" + firstNonEmpty(staged.style, "MCP") + "/" + firstNonEmpty(staged.name, "Rule") + ".yml"
}

func ruleINI() string {
	return "StylesPath = " + stylesRoot + "\nMinAlertLevel = suggestion\n\n[*]\n" +
		firstNonEmpty(staged.style, "MCP") + "." + firstNonEmpty(staged.name, "Rule") + " = YES\n"
}

// maxFileSize bounds any one file read into the engine.
const maxFileSize = 5 << 20 // 5MB

// loadFiles puts files in fs, over the project's assets.
func loadFiles(fs *system.MemFS, files map[string]string) error {
	fs.Reset()
	for path, contents := range staged.assets {
		fs.AddFile(path, []byte(contents))
	}
	for path, contents := range files {
		if len(contents) > maxFileSize {
			return fmt.Errorf("%s is %.1fMB, over the %dMB per-file limit", path, float64(len(contents))/(1<<20), maxFileSize>>20)
		}
		fs.AddFile(path, []byte(contents))
	}
	return nil
}

type diag struct {
	Line     int    `json:"line"`
	Col      int    `json:"col"`
	Severity string `json:"severity"`
	Message  string `json:"message"`
}

func diagnoseRule(fs *system.MemFS, ruleYAML string) []diag {
	err := loadFiles(fs, map[string]string{rulePath(): ruleYAML})
	if err == nil {
		var cfg *core.Config
		cfg, err = core.LoadConfigFromStringFS(fs, ruleINI())
		if err == nil {
			_, err = lint.NewLinter(cfg)
		}
	}
	if err == nil {
		return []diag{}
	}
	line, col := e201Pos(err)
	return []diag{{Line: line, Col: col, Severity: "error", Message: cleanError(err)}}
}

type ruleTest struct {
	Input       string `json:"input"`
	ExpectMatch bool   `json:"expectMatch"`
}

// testMatch is one alert a test case produced. Whether a rule fired is only
// half of what a rule change breaks -- which text it caught, and what it said
// about it, is the other half, and `vale --output=line` diffs are sensitive to
// both. The linter already carries all of this; reporting only a count meant
// callers had to build extra probe inputs to work out what actually matched.
type testMatch struct {
	Match    string `json:"match"`    // the matched text
	Message  string `json:"message"`  // the rendered alert message
	Line     int    `json:"line"`     // 1-based line within the input
	Span     []int  `json:"span"`     // [begin, end] within that line
	Severity string `json:"severity"` // suggestion | warning | error
}

// maxReportedMatches bounds the per-case detail so a broad rule on a long
// input can't balloon the response. Count is always the true total.
const maxReportedMatches = 20

type testOutcome struct {
	Pass    bool        `json:"pass"`
	Matched bool        `json:"matched"`
	Count   int         `json:"count"`
	Matches []testMatch `json:"matches,omitempty"`
	Error   string      `json:"error,omitempty"`
}

func testRule(fs *system.MemFS, ruleYAML, format string, tests []ruleTest) ([]testOutcome, error) {
	if err := loadFiles(fs, map[string]string{rulePath(): ruleYAML}); err != nil {
		return nil, err
	}
	cfg, err := core.LoadConfigFromStringFS(fs, ruleINI())
	if err != nil {
		return nil, err
	}
	linter, err := lint.NewLinter(cfg)
	if err != nil {
		return nil, err
	}
	name, err := inputName(format)
	if err != nil {
		return nil, err
	}

	results := make([]testOutcome, 0, len(tests))
	for _, t := range tests {
		linted, lerr := linter.LintStringAs(t.Input, name)
		if lerr != nil {
			results = append(results, testOutcome{Error: cleanError(lerr)})
			continue
		}
		// A rule skipped for its time found nothing, which isn't a pass.
		if slices.ContainsFunc(linted, check.FileUnfinished) {
			results = append(results, testOutcome{Error: "the rule did not finish within its time limit"})
			continue
		}
		n := 0
		matches := []testMatch{}
		for _, f := range linted {
			n += len(f.Alerts)
			for _, al := range f.Alerts {
				if len(matches) == maxReportedMatches {
					break
				}
				matches = append(matches, testMatch{
					Match:    al.Match,
					Message:  al.Message,
					Line:     al.Line,
					Span:     al.Span,
					Severity: al.Severity,
				})
			}
		}
		results = append(results, testOutcome{
			Count:   n,
			Matched: n > 0,
			Pass:    (n > 0) == t.ExpectMatch,
			Matches: matches,
		})
	}
	return results, nil
}

// ---- error shaping ----

var (
	reErrHeader   = regexp.MustCompile(`^(E\d{3})\b`)
	reCodeContext = regexp.MustCompile(`^\d+[* ] `)
	reE201Pos     = regexp.MustCompile(`\[[^\]]*:(\d+):(\d+)\]`)
)

func cleanError(err error) string {
	var lines []string
	for _, raw := range strings.Split(core.StripANSI(err.Error()), "\n") {
		ln := strings.TrimSpace(raw)
		switch {
		case ln == "" || strings.HasPrefix(ln, "Execution stopped"):
		case reErrHeader.MatchString(ln), reCodeContext.MatchString(ln):
		default:
			lines = append(lines, ln)
		}
	}
	if msg := strings.Join(lines, " "); msg != "" {
		return msg
	}
	return strings.TrimSpace(core.StripANSI(err.Error()))
}

func e201Pos(err error) (int, int) {
	line, col := 1, 1
	if m := reE201Pos.FindStringSubmatch(core.StripANSI(err.Error())); m != nil {
		if l, e := strconv.Atoi(m[1]); e == nil && l >= 1 {
			line = l
		}
		if c, e := strconv.Atoi(m[2]); e == nil && c >= 1 {
			col = c
		}
	}
	return line, col
}

func jsonString(v any) string {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return fmt.Sprintf("%v", v)
	}
	return string(b)
}
