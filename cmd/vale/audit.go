package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/mcp"
)

// ruleLike is what every rule has and other YAML rarely does.
var ruleLike = regexp.MustCompile(`(?m)^extends:\s*\w`)

// auditFileSize bounds any one file the audit reads.
const auditFileSize = 5 << 20

// An audited is what the audit answers with, as audit_style gives it.
type audited struct {
	Findings []struct {
		Rule      string   `json:"rule"`
		Rules     []string `json:"rules"`
		Kind      string   `json:"kind"`
		Check     string   `json:"check"`
		CostClass string   `json:"costClass"`
		Since     string   `json:"since"`
		Link      string   `json:"link"`
		Raises    bool     `json:"raisesFloor"`
		CostMs    float64  `json:"costMs"`
		Reason    string   `json:"reason"`
		Fix       string   `json:"fix"`
	} `json:"findings"`
	Count int `json:"count"`
	Rules int `json:"rulesAudited"`
	Vale  struct {
		Declared  string `json:"declared"`
		Needs     string `json:"upgradesNeed"`
		ByVersion []struct {
			Version string `json:"version"`
			Fixes   int    `json:"fixes"`
			Rules   int    `json:"rules"`
		} `json:"byVersion"`
	} `json:"vale"`
	Compared *mcp.Comparison `json:"compared"`
	Measured *struct {
		Floor    float64 `json:"compileFloorMs"`
		Lint     float64 `json:"lintMs"`
		Bytes    int     `json:"sampleBytes"`
		Idle     int     `json:"idle"`
		Unloaded int     `json:"unloaded"`
		Fixable  float64 `json:"fixableMs"`
		Rules    []struct {
			Rule   string  `json:"rule"`
			Ms     float64 `json:"lintMs"`
			Alerts int     `json:"alerts"`
			Error  string  `json:"error"`
		} `json:"rules"`
	} `json:"measured"`
}

// slowest is how many measured rules the report lists.
const slowest = 10

// auditTree reads the files of a style or a package under root, keyed by
// their place under its parent, which keeps a `styles` directory in view.
func auditTree(root string, into map[string]string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	if info, serr := os.Stat(abs); serr != nil || !info.IsDir() {
		return fmt.Errorf("%s is not a directory", root)
	}
	var paths []string
	err = filepath.WalkDir(abs, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil //nolint:nilerr // an unreadable entry is passed over
		}
		name := d.Name()
		if d.IsDir() {
			if name == ".git" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		// A package's own configuration says what language it is in.
		if strings.HasPrefix(name, ".") && name != ".vale.ini" {
			return nil
		}
		// A rule loads what sits beside it or under config/: dictionaries,
		// models, word lists, views, scripts. Without them the package
		// doesn't build, and a check that lints through it finds nothing.
		inConfig := strings.Contains(filepath.ToSlash(path), "/config/")
		switch strings.ToLower(filepath.Ext(name)) {
		case ".yml", ".yaml", ".tengo", ".tmpl", ".dic", ".aff", ".txt":
		default:
			if !inConfig && name != "meta.json" && name != ".vale.ini" {
				return nil
			}
		}
		if info, ierr := d.Info(); ierr == nil && info.Size() <= auditFileSize {
			paths = append(paths, path)
		}
		return nil
	})
	if err != nil {
		return err
	}

	for _, path := range paths {
		data, rerr := os.ReadFile(path)
		if rerr != nil {
			continue
		}
		// A repository holds YAML that is no rule: a workflow, a lockfile.
		if ext := strings.ToLower(filepath.Ext(path)); (ext == ".yml" || ext == ".yaml") &&
			!strings.HasSuffix(path, ".test.yml") && !ruleLike.Match(data) &&
			!strings.Contains(filepath.ToSlash(path), "/config/") {
			continue
		}
		rel, _ := filepath.Rel(filepath.Dir(abs), path)
		into[filepath.ToSlash(rel)] = string(data)
	}
	return nil
}

func runAudit(args []string, flags *core.CLIFlags) error {
	if len(args) == 0 {
		// A copy: reading the configuration writes its sources back.
		copied := *flags
		cfg, err := core.ReadPipeline(&copied, false)
		if err != nil {
			return err
		}
		if cfg.StylesPath() == "" {
			return core.NewUsageError("audit", errors.New("no StylesPath to audit; name a directory"))
		}
		args = []string{cfg.StylesPath()}
	}

	files := map[string]string{}
	for _, root := range args {
		if err := auditTree(root, files); err != nil {
			return core.NewE100("audit", err)
		}
	}

	var checks []string
	for _, c := range strings.Split(flags.Checks, ",") {
		if c = strings.TrimSpace(c); c != "" {
			checks = append(checks, c)
		}
	}

	result := mcp.AuditFiles(files, checks)
	if flags.Sample != "" {
		text, rerr := os.ReadFile(flags.Sample)
		if rerr != nil {
			return core.NewE100("audit", rerr)
		}
		format := strings.TrimPrefix(filepath.Ext(flags.Sample), ".")
		if merr := mcp.MeasureFiles(result, files, string(text), format); merr != nil {
			return core.NewE100("audit", merr)
		}
		if flags.Baseline != "" {
			before := map[string]string{}
			if berr := auditTree(flags.Baseline, before); berr != nil {
				return core.NewE100("audit", berr)
			}
			compared, cerr := mcp.CompareFiles(before, files, string(text), format)
			if cerr != nil {
				return core.NewE100("audit", cerr)
			}
			result["compared"] = compared
		}
	} else if flags.Baseline != "" {
		return core.NewUsageError("audit", errors.New("--baseline compares over a document; name one with --sample"))
	}

	out, err := json.MarshalIndent(result, "", "  ")
	if err != nil {
		return core.NewE100("audit", err)
	}
	if flags.Output == "JSON" {
		fmt.Println(string(out))
		return nil
	}

	var res audited
	if err = json.Unmarshal(out, &res); err != nil {
		return core.NewE100("audit", err)
	}
	fmt.Print(auditReport(res))
	return nil
}

// auditReport lays the findings out for a reader, a kind at a time.
func auditReport(res audited) string {
	var b strings.Builder
	kinds := []struct{ id, title string }{
		{"audit", "Unread"},
		{"correctness", "Correctness"},
		{"performance", "Performance"},
		{"upgrade", "Upgrades"},
	}
	var parts []string
	for _, kind := range kinds {
		n := 0
		for _, f := range res.Findings {
			if f.Kind != kind.id {
				continue
			}
			if n++; n == 1 {
				fmt.Fprintf(&b, "%s\n\n", kind.title)
			}
			name := f.Rule
			if name == "" {
				name = fmt.Sprintf("%d %s", len(f.Rules), pluralize("rule", len(f.Rules)))
			}
			head := []string{name, f.Check + f.CostClass}
			if f.Since != "" {
				head = append(head, "Vale >= "+f.Since)
			}
			if f.Raises {
				head = append(head, "raises the floor")
			}
			if f.CostMs > 0 {
				head = append(head, fmt.Sprintf("%.2f ms on the sample", f.CostMs))
			}
			fmt.Fprintf(&b, "  %s\n    %s\n    fix: %s\n", strings.Join(head, "  "), f.Reason, f.Fix)
			if f.Link != "" {
				fmt.Fprintf(&b, "    %s\n", f.Link)
			}
			if len(f.Rules) > 0 {
				fmt.Fprintf(&b, "    in: %s\n", strings.Join(f.Rules, ", "))
			}
			b.WriteString("\n")
		}
		if n > 0 {
			label := strings.ToLower(kind.title)
			if kind.id == "upgrade" {
				label = pluralize("upgrade", n)
			}
			parts = append(parts, fmt.Sprintf("%d %s", n, label))
		}
	}

	if m := res.Measured; m != nil {
		b.WriteString("Measured\n\n")
		for i, r := range m.Rules {
			if i == slowest || r.Ms == 0 {
				break
			}
			fmt.Fprintf(&b, "  %8.2f ms  %4d %-7s %s\n", r.Ms, r.Alerts, pluralize("alert", r.Alerts), r.Rule)
		}
		fmt.Fprintf(&b, "\n  %.1f ms to compile the style, then %.1f ms to lint %d bytes.\n", m.Floor, m.Lint, m.Bytes)
		if n := m.Idle - m.Unloaded; n > 0 {
			fmt.Fprintf(&b, "  %d %s never ran on this sample.\n", n, pluralize("rule", n))
		}
		if m.Fixable > 0 {
			fmt.Fprintf(&b, "  %.1f ms of that is in rules with a speed fix above.\n", m.Fixable)
		}
		if m.Unloaded > 0 {
			fmt.Fprintf(&b, "\n  %d %s not timed:\n", m.Unloaded, pluralize("rule", m.Unloaded))
			for _, r := range m.Rules {
				if r.Error != "" {
					fmt.Fprintf(&b, "    %s: %s\n", r.Rule, r.Error)
				}
			}
		}
		b.WriteString("\n")
	}

	if c := res.Compared; c != nil {
		b.WriteString("Compared with the baseline\n\n")
		for i, r := range c.Rules {
			if i == slowest {
				break
			}
			alerts := "same alerts"
			if !r.Same {
				alerts = fmt.Sprintf("alerts differ (%d, was %d)", r.AfterAlerts, r.BeforeAlerts)
			}
			lines := ""
			if r.BeforeLines != r.AfterLines {
				lines = fmt.Sprintf("  %d -> %d lines", r.BeforeLines, r.AfterLines)
			}
			fmt.Fprintf(&b, "  %8.2f ms -> %8.2f ms  %s  %s%s\n", r.BeforeMs, r.AfterMs, alerts, r.Rule, lines)
		}
		fmt.Fprintf(&b, "\n  %.1f ms -> %.1f ms to lint the sample.\n\n", c.BeforeMs, c.AfterMs)
	}

	fmt.Fprintf(&b, "%d %s, %d %s", res.Rules, pluralize("rule", res.Rules),
		res.Count, pluralize("finding", res.Count))
	if len(parts) > 0 {
		fmt.Fprintf(&b, ": %s", strings.Join(parts, ", "))
	}
	b.WriteString(".\n")
	for _, v := range res.Vale.ByVersion {
		fmt.Fprintf(&b, "Vale %s: %d %s", v.Version, v.Fixes, pluralize("fix", v.Fixes))
		if v.Rules > 0 {
			fmt.Fprintf(&b, " for %d %s", v.Rules, pluralize("rule", v.Rules))
		}
		b.WriteString(".\n")
	}
	if res.Vale.Needs != "" && res.Vale.Declared != "" {
		fmt.Fprintf(&b, "The package declares Vale %s; the upgrades need Vale >= %s.\n",
			res.Vale.Declared, res.Vale.Needs)
	}
	return b.String()
}
