//go:build !vale_nocode && !vale_noconvert

package lint

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/system"
)

// isolationScopes are the scopes a probe rule is written with: each kind of
// term, alone, negated, and beside `raw`.
var isolationScopes = []string{
	"text", "paragraph", "sentence", "heading", "heading.h1", "list",
	"table", "table.cell", "table.header", "blockquote", "summary",
	"link", "code", "alt",
	"~heading", "~blockquote & ~heading", "~code", "~link", "~table",
	"raw", "raw & doc(p)", "raw & ~doc(pre)", "raw & code", "raw & link",
	"doc(p)", "doc(table)", "~doc(pre)", "doc(h1, h2)",
}

// isolationProse are the scopes that reach a page's prose in every format,
// so a probe with one reports something: an empty answer would match an
// empty answer beside the others, and say nothing.
var isolationProse = []string{
	"text", "paragraph", "sentence", "summary", "raw",
	"~heading", "~blockquote & ~heading", "~code", "~link", "~table", "~doc(pre)",
}

// everyWord are the probes that report each word their scope reaches.
var everyWord = []string{"conditional", "existence", "script", "substitution"}

// isolationProbes are the check types a probe is, each placing its alerts
// its own way: every word of four letters or more, wherever its scope reaches.
var isolationProbes = map[string]string{
	"existence":      "extends: existence\nmessage: m\nlevel: suggestion\nnonword: true\ntokens: ['[A-Za-z]{4,}']\n",
	"conditional":    "extends: conditional\nmessage: m\nlevel: suggestion\nfirst: '\\b([A-Za-z]{4,})\\b'\nsecond: 'zzqq ([A-Za-z]{4,})'\n",
	"substitution":   "extends: substitution\nmessage: m\nlevel: suggestion\nnonword: true\nswap:\n  '[A-Za-z]{4,}': zzqq\n",
	"repetition":     "extends: repetition\nmessage: m\nlevel: suggestion\nalpha: true\ntokens: ['[^\\s]+']\n",
	"capitalization": "extends: capitalization\nmessage: m\nlevel: suggestion\nmatch: $upper\n",
	"consistency":    "extends: consistency\nmessage: m\nlevel: suggestion\neither:\n  '[a-z]{4,}': '[A-Z][a-z]{3,}'\n",
	"occurrence":     "extends: occurrence\nmessage: m\nlevel: suggestion\nmax: 1\ntoken: '[A-Za-z]{4,}'\n",
	"spelling":       "extends: spelling\nmessage: m\nlevel: suggestion\n",
	"sequence":       "extends: sequence\nmessage: m\nlevel: suggestion\ntokens:\n  - tag: NN|NNS|NNP\n",
	"script":         "extends: script\nmessage: m\nlevel: suggestion\ntimeout: 60\nscript: |\n  text := import(\"text\")\n  matches := []\n  for m in text.re_find(`[A-Za-z]{4,}`, scope, -1) {\n    matches = append(matches, {begin: m[0].begin, end: m[0].end})\n  }\n",
}

// isolationKinds is isolationProbes' names in a fixed order.
var isolationKinds = []string{"capitalization", "conditional", "consistency", "existence", "occurrence", "repetition", "script", "sequence", "spelling", "substitution"}

// isolationCompanions are rules that make Vale build something more of the
// page: its blocks or spans as written, its links, its comments, its
// sections, its tags, its quotations. None should change what another rule
// reports.
var isolationCompanions = map[string]string{
	"blocks":   "extends: script\nmessage: m\nscope: raw\nscript: |\n  x := blocks\n  matches := []\n",
	"spans":    "extends: script\nmessage: m\nscope: raw\nscript: |\n  x := spans\n  matches := []\n",
	"links":    "extends: script\nmessage: m\nscope: raw\nscript: |\n  x := links\n  matches := []\n",
	"skipped":  "extends: script\nmessage: m\nscope: raw\nscript: |\n  x := comments\n  y := front_matter\n  matches := []\n",
	"sections": "extends: script\nmessage: m\nscope: raw\nscript: |\n  x := sections\n  matches := []\n",
	"rawpre":   "extends: existence\nmessage: m\nnonword: true\nscope: 'raw & doc(pre)'\ntokens: ['zzqq']\n",
	"rawcode":  "extends: existence\nmessage: m\nnonword: true\nscope: 'raw & code'\ntokens: ['zzqq']\n",
	"doctable": "extends: existence\nmessage: m\nscope: 'doc(table)'\ntokens: ['zzqq']\n",
	"quote":    "extends: existence\nmessage: m\nscope: quote\ntokens: ['zzqq']\n",
	"tagged":   "extends: sequence\nmessage: m\ntokens:\n  - tag: NN\n  - pattern: zzqq\n",
	"negated":  "extends: existence\nmessage: m\nscope: '~link'\ntokens: ['zzqq']\n",
	"code":     "extends: existence\nmessage: m\nscope: code\ntokens: ['zzqq']\n",
	"link":     "extends: existence\nmessage: m\nscope: link\ntokens: ['zzqq']\n",
	"strong":   "extends: existence\nmessage: m\nscope: strong\ntokens: ['zzqq']\n",
	"emphasis": "extends: existence\nmessage: m\nscope: emphasis\ntokens: ['zzqq']\n",
}

// isolationAll is isolationCompanions' names in a fixed order.
var isolationAll = []string{"blocks", "code", "doctable", "emphasis", "link", "links", "negated", "quote", "rawcode", "rawpre", "sections", "skipped", "spans", "strong", "tagged"}

// isolationWritten are the companions that read only the page as written.
var isolationWritten = []string{"blocks", "links", "rawcode", "rawpre", "sections", "skipped", "spans"}

// TestScopeIsolation checks that a rule reports the same alerts whatever
// else is switched on, in every format, for every kind of scope: a rule
// that makes Vale build more of a page must not hand that to the others.
// It also checks that no alert lands before the first line.
func TestScopeIsolation(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "conformance", "corpus.json"))
	if err != nil {
		t.Fatal(err)
	}
	var list []conformanceCase
	if err = json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}

	for _, format := range conformanceFormats {
		var page strings.Builder
		for _, c := range list {
			if src, ok := c.Sources[format]; ok {
				page.WriteString(strings.TrimRight(src, "\n") + "\n\n" + paritySep[format] + "\n\n")
			}
		}
		text := asPage(format, page.String())

		t.Run(format, func(t *testing.T) {
			t.Parallel()
			for _, kind := range isolationKinds {
				for _, scope := range isolationScopes {
					prose := slices.Contains(everyWord, kind) && slices.Contains(isolationProse, scope)
					checkIsolation(t, kind, scope, prose, func(with []string) ([]string, error) {
						return probeAlerts(text, format, kind, scope, with)
					})
				}
			}
		})
	}
}

// checkIsolation runs a probe alone, then beside every companion and beside
// those that read only the page as written. It fails on an alert before the
// first line, on an empty answer where prose wants one, or on any change,
// naming the companions that make it.
func checkIsolation(t *testing.T, kind, scope string, prose bool, run func(with []string) ([]string, error)) {
	t.Helper()
	alone, err := run(nil)
	if err != nil {
		t.Errorf("%s %q: %v", kind, scope, err)
		return
	}
	if len(alone) == 0 && prose {
		t.Errorf("%s %q: reports nothing on a page of prose", kind, scope)
	}
	for _, a := range alone {
		if strings.HasPrefix(a, "0:") || strings.HasPrefix(a, "-") {
			t.Errorf("%s %q: an alert before the first line: %s", kind, scope, a)
		}
	}
	// While any rule reads the prose, Vale walks it whatever the others
	// want, so the page-as-written rules are tried on their own too.
	changed := false
	for _, group := range [][]string{isolationAll, isolationWritten} {
		beside, berr := run(group)
		if berr != nil {
			t.Errorf("%s %q beside %v: %v", kind, scope, group, berr)
		}
		changed = changed || berr == nil && !slices.Equal(alone, beside)
	}
	if !changed {
		return
	}
	var culprits []string
	for _, c := range isolationAll {
		got, cerr := run([]string{c})
		if cerr == nil && !slices.Equal(alone, got) {
			culprits = append(culprits, c+" "+diffAlerts(alone, got))
		}
	}
	if len(culprits) == 0 {
		culprits = []string{"the page-as-written rules together"}
	}
	t.Errorf("%s %q changes beside %s", kind, scope, strings.Join(culprits, "; "))
}

// probeAlerts lints text with a probe rule and the named companions, and
// returns the probe's alerts as line:column-end.
func probeAlerts(text, format, kind, scope string, with []string) ([]string, error) {
	return probeFiles(nil, "[*]\nBasedOnStyles = P\n", text, "t."+format, kind, scope, with)
}

// probeFiles is probeAlerts with more files and the sections of .vale.ini.
func probeFiles(files map[string][]byte, sections, text, name, kind, scope string, with []string) ([]string, error) {
	fs := system.NewMemFS()
	for path, b := range files {
		fs.AddFile(path, b)
	}
	fs.AddFile("/styles/P/Probe.yml", []byte(isolationProbes[kind]+"scope: '"+scope+"'\n"))
	for _, c := range with {
		fs.AddFile("/styles/P/C_"+c+".yml", []byte(isolationCompanions[c]))
	}
	cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n"+sections)
	if err != nil {
		return nil, err
	}
	l, err := NewLinter(cfg)
	if err != nil {
		return nil, err
	}
	// As the command line runs: a page no rule reads the prose of is walked
	// without it.
	l.SkipUnreadProse = true
	linted, err := l.LintStringAs(text, name)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range linted {
		for _, a := range f.SortedAlerts() {
			if a.Check == "P.Probe" {
				out = append(out, fmt.Sprintf("%d:%d-%d %s", a.Line, a.Span[0], a.Span[1], a.Match))
			}
		}
	}
	return out, nil
}

// diffAlerts says what got has that want doesn't, and the other way round.
func diffAlerts(want, got []string) string {
	var plus, minus []string
	for _, g := range got {
		if !slices.Contains(want, g) {
			plus = append(plus, g)
		}
	}
	for _, w := range want {
		if !slices.Contains(got, w) {
			minus = append(minus, w)
		}
	}
	return fmt.Sprintf("(+%d %v, -%d %v)", len(plus), first(plus, 3), len(minus), first(minus, 3))
}

func first(xs []string, n int) []string {
	if len(xs) > n {
		return xs[:n]
	}
	return xs
}
