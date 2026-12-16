package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/lint"
	"github.com/vale-cli/vale/v3/internal/system"
)

type obj = map[string]any

func strProp(desc string) obj { return obj{"type": "string", "description": desc} }

func listProp(desc string) obj {
	return obj{"type": "array", "description": desc, "items": obj{"type": "string"}}
}

// ruleProps are the two ways a tool is given a rule, with its other
// properties.
func ruleProps(more obj) obj {
	props := obj{
		"rule": strProp("the rule's YAML, for a rule that is not saved"),
		"path": strProp("a rule file in the project, read as it is on disk, e.g. styles/Acme/Wordy.yml"),
	}
	for k, v := range more {
		props[k] = v
	}
	return props
}

// tool couples a definition with its handler. fs is memory for the call.
type tool struct {
	name        string
	description string
	schema      obj
	run         func(s *Server, args json.RawMessage, fs *system.MemFS) (string, error)
}

func toolDefs() []tool {
	return []tool{
		{
			"lint_text",
			"Lint text, or a file in the project, with the project's own .vale.ini and return the alerts. Pass `path` alone to lint a file as it is on disk. Pass `text` to lint text in hand; add `path` to say where it will be saved, so the configuration's sections apply to it as they would to that file.",
			obj{"type": "object", "properties": obj{
				"text":   strProp("the text to lint"),
				"format": strProp("file extension deciding the parser for `text` with no `path`: md (default), mdx, adoc, rst, html, ..."),
				"path":   strProp("a file in the project to lint, or with `text`, the path the text will be saved at"),
			}},
			func(s *Server, a json.RawMessage, _ *system.MemFS) (string, error) {
				var p struct{ Text, Format, Path string }
				if err := json.Unmarshal(a, &p); err != nil {
					return "", err
				}
				return s.lintText(p.Text, p.Format, p.Path)
			},
		},
		{
			"list_rules",
			"List the rules the project's configuration runs on a file, each with its level, check type and message. Pass the file's `path`, since a configuration's sections turn rules on and off by path; it need not exist yet.",
			obj{"type": "object", "properties": obj{
				"path": strProp("the file the rules are for, e.g. docs/guide.md; defaults to a Markdown file at the project's root"),
			}},
			func(s *Server, a json.RawMessage, _ *system.MemFS) (string, error) {
				var p struct{ Path string }
				if err := json.Unmarshal(a, &p); err != nil {
					return "", err
				}
				rules, err := s.activeRules(p.Path)
				if err != nil {
					return "", err
				}
				out := make([]obj, len(rules))
				for i, r := range rules {
					out[i] = obj{"rule": r.Name, "level": r.Level, "extends": r.Extends, "message": r.Message}
				}
				return jsonString(obj{"rules": out, "count": len(out)}), nil
			},
		},
		{
			"explain_rule",
			"Explain a rule by the name an alert gives it, e.g. Acme.Wordy: its message, level, scope, description and link, the file it is defined in, and its YAML. Use it to decide how to fix an alert, or before changing the rule.",
			obj{"type": "object", "properties": obj{
				"rule": strProp("the rule's name, as an alert's `Check` gives it"),
				"path": strProp("optional file the question is about, for the level and whether the rule runs on it"),
			}, "required": []string{"rule"}},
			func(s *Server, a json.RawMessage, _ *system.MemFS) (string, error) {
				var p struct{ Rule, Path string }
				if err := json.Unmarshal(a, &p); err != nil {
					return "", err
				}
				return s.explainRule(p.Rule, p.Path)
			},
		},
		{
			"sync",
			"Run `vale sync`: download and install the packages the project's .vale.ini names under `Packages` into its StylesPath. This is the one tool that writes files and uses the network. Run it when a lint fails because a style is missing, or after `Packages` changes.",
			obj{"type": "object", "properties": obj{}},
			func(s *Server, _ json.RawMessage, _ *system.MemFS) (string, error) {
				if s.Sync == nil {
					return "", fmt.Errorf("sync is not available in this server")
				}
				out, err := s.Sync()
				out = strings.TrimSpace(out)
				if err != nil {
					return "", fmt.Errorf("vale sync failed: %s", firstNonEmpty(out, err.Error()))
				}
				return firstNonEmpty(out, "Synced: nothing to install."), nil
			},
		},
		{
			"scaffold_rule",
			"A valid starter rule for a check type, compiled before it is returned, with the check's keys and the path to save it at. Nothing is written: save `rule` at `path` yourself. Check types: " + checkNames() + ".",
			obj{"type": "object", "properties": obj{
				"check_type": strProp("the check type, used as the rule's `extends`"),
				"message":    strProp("optional alert message"),
				"level":      strProp("optional level: suggestion, warning, or error"),
				"style":      strProp("the style the rule belongs to, for the path; defaults to Custom"),
				"name":       strProp("the rule's name (the file stem), e.g. Wordy; defaults to the check type"),
			}, "required": []string{"check_type"}},
			func(s *Server, a json.RawMessage, fs *system.MemFS) (string, error) {
				var p struct {
					CheckType string `json:"check_type"`
					Message   string
					Level     string
					Style     string
					Name      string
				}
				if err := json.Unmarshal(a, &p); err != nil {
					return "", err
				}
				e := findEntry(checks, p.CheckType)
				if e == nil {
					return "", fmt.Errorf("unknown check type %q; the check types are %s", p.CheckType, checkNames())
				}
				style := firstNonEmpty(p.Style, "Custom")
				name := capitalize(firstNonEmpty(p.Name, p.CheckType))
				for _, part := range []string{style, name} {
					if !partName.MatchString(part) {
						return "", fmt.Errorf("%q: a style or rule name is letters, digits, `-` and `_`", part)
					}
				}
				if p.Level != "" && !slices.Contains(core.AlertLevels, p.Level) {
					return "", fmt.Errorf("level %q: a level is suggestion, warning, or error", p.Level)
				}
				y := e.Example
				if p.Message != "" {
					y = replaceOrAdd(y, "message", fmt.Sprintf("%q", p.Message))
				}
				if p.Level != "" {
					y = replaceOrAdd(y, "level", p.Level)
				}
				if _, err := s.rule(y, ""); err != nil {
					return "", err
				}
				d := diagnoseRule(fs, y)
				note := "valid"
				if len(d) > 0 {
					note = "has an issue: " + d[0].Message
				}
				return jsonString(obj{
					"path":   s.rulePathFor(style, name),
					"rule":   y + "\n",
					"keys":   e.Syntax,
					"about":  e.Summary,
					"enable": fmt.Sprintf("Add `%s` to BasedOnStyles in .vale.ini, or `%s.%s = YES` to a section.", style, style, name),
					"valid":  len(d) == 0,
					"note":   note,
				}), nil
			},
		},
		{
			"diagnose_rule",
			"Compile a rule and report any error (a bad regex, key or structure) with its position.",
			obj{"type": "object", "properties": ruleProps(nil)},
			func(s *Server, a json.RawMessage, fs *system.MemFS) (string, error) {
				var p struct{ Rule, Path string }
				if err := json.Unmarshal(a, &p); err != nil {
					return "", err
				}
				src, err := s.rule(p.Rule, p.Path)
				if err != nil {
					return "", err
				}
				d := diagnoseRule(fs, src)
				if len(d) == 0 {
					return "No problems: the rule compiles.", nil
				}
				return jsonString(d), nil
			},
		},
		{
			"test_rule",
			"Lint each input against a rule alone and check whether it should match: unit tests for the rule. Each case reports {pass, matched, count} and `matches`: the text each alert caught, its message, line, span and severity, so a failing case shows what matched.",
			obj{"type": "object", "properties": ruleProps(obj{
				"format": strProp("markup format for the inputs; defaults to md"),
				"tests": obj{"type": "array", "description": "cases: {input, expectMatch}",
					"items": obj{"type": "object", "properties": obj{
						"input":       strProp("the text to lint"),
						"expectMatch": obj{"type": "boolean", "description": "should the rule flag it?"},
					}}},
			}), "required": []string{"tests"}},
			func(s *Server, a json.RawMessage, fs *system.MemFS) (string, error) {
				var p struct {
					Rule, Path, Format string
					Tests              []ruleTest
				}
				if err := json.Unmarshal(a, &p); err != nil {
					return "", err
				}
				src, err := s.rule(p.Rule, p.Path)
				if err != nil {
					return "", err
				}
				res, err := testRule(fs, src, p.Format, p.Tests)
				if err != nil {
					return "", err
				}
				return jsonString(res), nil
			},
		},
		{
			"stress_rule",
			"Build near-miss inputs from a rule's own tokens and report the ones it fires on: the false positives its examples miss. The probes put each token inside a longer word, a code span and a URL, and for digit patterns in version and section numbers, times and list markers. A probe that fires is a candidate, not a verdict: some rules mean to match inside words.",
			obj{"type": "object", "properties": ruleProps(obj{
				"format": strProp("markup format for the probes; defaults to md"),
				"extra":  listProp("more text the rule should leave alone"),
			})},
			func(s *Server, a json.RawMessage, fs *system.MemFS) (string, error) {
				var p struct {
					Rule, Path, Format string
					Extra              []string
				}
				if err := json.Unmarshal(a, &p); err != nil {
					return "", err
				}
				src, err := s.rule(p.Rule, p.Path)
				if err != nil {
					return "", err
				}
				fired, probed, err := stressRule(fs, src, p.Format, p.Extra)
				if err != nil {
					return "", err
				}
				if fired == nil {
					fired = []stressFinding{}
				}
				out := obj{"probed": probed, "fired": fired, "clean": probed - len(fired)}
				if probed == 0 {
					out["note"] = "no probes: the rule has no plain-literal tokens to build them from, so pass `extra` with text it should leave alone"
				} else if len(fired) > 0 {
					out["note"] = "each entry is text the rule flagged that a writer would not expect it to; confirm each is intended"
				}
				return jsonString(out), nil
			},
		},
		{
			"diff_rule",
			"Run two versions of a rule over documents in the project and report which alerts the change adds and removes, per file. test_rule proves a rule behaves on cases you thought of; this catches the alert that vanishes from a file you didn't. " +
				"Give each version as YAML (`old_rule`, `new_rule`) or as a file (`old_path`, `new_path`); leave one side out to measure adding or deleting the rule. The usual call is `old_path` for the rule on disk and `new_rule` for the change you are about to make. " +
				"`coverage` says whether the documents touch what changed: \"unexercised\" means a no-change result proves nothing. " +
				"`beforeMs` and `afterMs` are what each version took over the documents, so a change made for speed can be seen to be faster with the same alerts. " +
				"Alert `span` is [start, end], 1-indexed and inclusive.",
			obj{"type": "object", "properties": obj{
				"old_rule": strProp("the rule's YAML before the change"),
				"old_path": strProp("or the rule file holding the version before the change"),
				"new_rule": strProp("the rule's YAML after the change"),
				"new_path": strProp("or the rule file holding the version after the change"),
				"corpus":   listProp("the documents to lint: files, directories and globs in the project, e.g. [\"docs\"]"),
			}, "required": []string{"corpus"}},
			func(s *Server, a json.RawMessage, fs *system.MemFS) (string, error) {
				var p struct {
					OldRule string `json:"old_rule"`
					OldPath string `json:"old_path"`
					NewRule string `json:"new_rule"`
					NewPath string `json:"new_path"`
					Corpus  []string
				}
				if err := json.Unmarshal(a, &p); err != nil {
					return "", err
				}
				if len(p.Corpus) == 0 {
					return "", fmt.Errorf("a corpus is required: name the files or directories to lint")
				}
				oldRule, err := s.optionalRule(p.OldRule, p.OldPath)
				if err != nil {
					return "", fmt.Errorf("old: %w", err)
				}
				style, name := staged.style, staged.name
				newRule, err := s.optionalRule(p.NewRule, p.NewPath)
				if err != nil {
					return "", fmt.Errorf("new: %w", err)
				}
				// Both versions run where the saved one lives.
				if staged.style == "" {
					staged.style, staged.name = style, name
				}
				if strings.TrimSpace(oldRule) == "" && strings.TrimSpace(newRule) == "" {
					return "", fmt.Errorf("give a version of the rule on at least one side: two empty rules have no difference to report")
				}
				corpus, err := s.corpus(p.Corpus)
				if err != nil {
					return "", err
				}
				res, err := diffRule(fs, oldRule, newRule, corpus)
				if err != nil {
					return "", err
				}
				return jsonString(res), nil
			},
		},
		{
			"audit_style",
			"Audit a style on the project's StylesPath for defects that compiling doesn't catch. Correctness: character-class ranges that straddle the alphabets (`[A-z]`), non-capturing groups with no alternation and no quantifier (usually a dropped `?`), unanchored `raw` entries with no literal text, patterns left unbounded by `nonword: true`, whitespace runs that span a blank line in `summary`, and tokens that can never fire because an earlier token in the same list already matches everywhere they would (confirmed against the engine). Performance: `sequence` rules with no literal word to rule a sentence out, patterns that repeat a repeat without bound, and rules large enough to set how long the style takes to start. Upgrade: a script or an output template doing by hand what Vale has since learned to do, a script a `metric` rule replaces, a script that rebuilds on every block what `setup` builds once or compiles a pattern on each turn of a loop, rules that each split the same block, rules with no test case, and a meta.json whose `vale_version` is missing, below what the rules use, or without earlier releases to fall back to. Each gives the release its fix arrived in as `since` and its documentation as `link`. Against the `vale_version` the style declares, a finding whose fix needs a newer Vale has `raisesFloor`, and `vale` counts both kinds: make the fixes within the floor freely, and ask before raising it. An upgrade is read from a rule's source, so check it against what the rule does before changing it. A rule that can't be read is reported too. Pass `sample` to also measure each rule's time over a document.",
			obj{"type": "object", "properties": obj{
				"style":  strProp("the style's name: a directory on the StylesPath, e.g. Acme"),
				"checks": listProp("which kinds to run: \"performance\", \"correctness\", \"upgrade\". Omit for all."),
				"sample": obj{"type": "object", "description": "a document to measure the style over: {path}, or {text, format}. Reports the compile floor and each rule's time and alerts per ms, slowest first.",
					"properties": obj{
						"path":   strProp("a document in the project"),
						"text":   strProp("or the sample text itself"),
						"format": strProp("file extension for `text`, e.g. md (default)"),
					}},
			}, "required": []string{"style"}},
			func(s *Server, a json.RawMessage, fs *system.MemFS) (string, error) {
				var p struct {
					Style  string
					Checks []string
					Sample struct{ Path, Text, Format string }
				}
				if err := json.Unmarshal(a, &p); err != nil {
					return "", err
				}
				files, err := s.style(p.Style)
				if err != nil {
					return "", err
				}
				audited := ruleFiles(files)
				if len(audited) == 0 {
					return "", fmt.Errorf("the style %s has no rules: a rule is a .yml file directly in the style's directory", p.Style)
				}
				// The project's configuration says which rules run together.
				if ini := s.projectINI(); ini != "" {
					files[".vale.ini"] = ini
				}
				// Scripts and templates live beside the styles, under config.
				shared := s.shared()
				for path, src := range shared {
					files[path] = src
				}
				findings := auditStyle(fs, files, p.Checks)
				result := auditResult(files, findings)
				delete(files, ".vale.ini")
				for path := range shared {
					delete(files, path)
				}

				text, format := p.Sample.Text, p.Sample.Format
				if p.Sample.Path != "" {
					if text, err = s.read(p.Sample.Path); err != nil {
						return "", err
					}
					format = strings.TrimPrefix(filepath.Ext(p.Sample.Path), ".")
				}
				if text != "" {
					m, merr := measureStyle(fs, files, text, format)
					if merr != nil {
						return "", merr
					}
					withCost(result, m)
				}
				return jsonString(result), nil
			},
		},
	}
}

// lintText lints text, or the file at path, with the project's
// configuration.
func (s *Server) lintText(text, format, path string) (string, error) {
	name, nameErr := inputName(format)
	if nameErr != nil && path == "" {
		return "", nameErr
	}
	if xmlEntity.MatchString(text) {
		return "", fmt.Errorf("`text` declares an external entity, which is not read")
	}
	switch {
	case path != "" && text == "":
		src, err := s.read(path)
		if err != nil {
			return "", err
		}
		text = src
		fallthrough
	case path != "":
		full, err := s.resolve(path)
		if err != nil {
			return "", err
		}
		name = full
	case text == "":
		return "", fmt.Errorf("`text` or `path` is required")
	}
	linter, err := s.project()
	if err != nil {
		return "", err
	}
	linted, err := linter.LintStringAs(text, name)
	if err != nil {
		return "", fmt.Errorf("%s", cleanError(err))
	}
	alerts := []core.Alert{}
	for _, f := range linted {
		alerts = append(alerts, f.Alerts...)
	}
	return jsonString(obj{"alerts": alerts, "count": len(alerts)}), nil
}

// activeRules are the rules the project runs on the file at path.
func (s *Server) activeRules(path string) ([]lint.ActiveRule, error) {
	name := "input.md"
	if path != "" {
		full, err := s.resolve(path)
		if err != nil {
			return nil, err
		}
		name = full
	}
	linter, err := s.project()
	if err != nil {
		return nil, err
	}
	return linter.ActiveRules(name)
}

// explainRule is what a rule says of itself, and where it is written.
func (s *Server) explainRule(name, path string) (string, error) {
	linter, err := s.project()
	if err != nil {
		return "", err
	}
	name = linter.Manager.RuleForAlert(name)
	chk, ok := linter.Manager.Rules()[name]
	if !ok {
		return "", fmt.Errorf("no rule named %q is loaded by the project's configuration; list_rules names the ones that run", name)
	}
	def := chk.Fields()
	out := obj{
		"rule": name, "extends": def.Extends, "level": def.Level,
		"message": def.Message, "scope": def.Scope,
	}
	if def.Description != "" {
		out["description"] = def.Description
	}
	if def.Link != "" {
		out["link"] = def.Link
	}
	if def.Action.Name != "" {
		out["action"] = def.Action.Name
	}

	active, err := s.activeRules(path)
	if err != nil {
		return "", err
	}
	out["runs"] = false
	for _, r := range active {
		if r.Name == name {
			out["runs"], out["level"] = true, r.Level
		}
	}

	// The file, when the rule is one on the StylesPath.
	s.refresh()
	rel := strings.ReplaceAll(name, ".", "/")
	if i := strings.Index(name, "."); i > 0 {
		rel = name[:i] + "/" + strings.ReplaceAll(name[i+1:], ".", "/")
	}
	for _, ext := range []string{".yml", ".yaml"} {
		if src, found := s.assets[stylesRoot+"/"+rel+ext]; found {
			out["path"] = s.rel(filepath.Join(s.stylesPath(), filepath.FromSlash(rel+ext)))
			out["source"] = src
			break
		}
	}
	if _, found := out["path"]; !found {
		out["note"] = "the rule has no file on the StylesPath: it is built in, or made from a vocabulary"
	}
	return jsonString(out), nil
}

// projectINI is the project's .vale.ini as it reads in memory, where the
// StylesPath is stylesRoot.
func (s *Server) projectINI() string {
	cfg, err := s.config()
	if err != nil || len(cfg.ConfigFiles) == 0 {
		return ""
	}
	data, err := os.ReadFile(cfg.ConfigFiles[len(cfg.ConfigFiles)-1])
	if err != nil {
		return ""
	}
	return replaceOrAdd(string(data), "StylesPath", stylesRoot)
}

// optionalRule is a rule that may be left out, as one side of a diff is.
func (s *Server) optionalRule(inline, path string) (string, error) {
	if strings.TrimSpace(inline) == "" && path == "" {
		staged.style, staged.name = "", ""
		return "", nil
	}
	return s.rule(inline, path)
}

// partName is a style's or a rule's name: one part of a path.
var partName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)

// rulePathFor is where a rule of that style and name is saved, from the
// project's root.
func (s *Server) rulePathFor(style, name string) string {
	dir := s.stylesPath()
	if dir == "" {
		dir = filepath.Join(s.root, stylesRoot)
	}
	return s.rel(filepath.Join(dir, style, name+".yml"))
}

func checkNames() string {
	names := make([]string, len(checks))
	for i, c := range checks {
		names[i] = c.Name
	}
	return strings.Join(names, ", ")
}

// formatName is a format as a call may give it: a file extension.
var formatName = regexp.MustCompile(`^[A-Za-z0-9]+$`)

// xmlEntity is an XML entity that names a file or an address to read.
var xmlEntity = regexp.MustCompile(`(?i)<!ENTITY\s[^>]*\b(?:SYSTEM|PUBLIC)\b`)

// inputName is the name text is linted under, from the format a call
// gave. DITA is read from disk by its toolkit, so text can't be given as it.
func inputName(format string) (string, error) {
	ext := firstNonEmpty(strings.TrimPrefix(format, "."), "md")
	switch {
	case !formatName.MatchString(ext):
		return "", fmt.Errorf("format %q: a format is a file extension, such as md or rst", format)
	case strings.EqualFold(ext, "dita"):
		return "", fmt.Errorf("DITA is read from a file: pass its `path` to lint_text")
	}
	return "input." + ext, nil
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}

func capitalize(s string) string {
	for i, r := range s {
		return string(unicode.ToUpper(r)) + s[i+len(string(r)):]
	}
	return s
}

func replaceOrAdd(yaml, key, value string) string {
	re := regexp.MustCompile(`(?m)^` + key + `:.*$`)
	sep := ": "
	if key == "StylesPath" {
		re, sep = regexp.MustCompile(`(?m)^\s*StylesPath\s*=.*$`), " = "
	}
	line := key + sep + value
	if re.MatchString(yaml) {
		return re.ReplaceAllLiteralString(yaml, line)
	}
	return line + "\n" + yaml
}

func (s *Server) toolList() []obj {
	out := []obj{}
	for _, t := range toolDefs() {
		out = append(out, obj{"name": t.name, "description": t.description, "inputSchema": t.schema})
	}
	return out
}

func (s *Server) callTool(params json.RawMessage) (any, *Error) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &Error{Code: -32602, Message: "invalid params"}
	}
	if len(p.Arguments) == 0 {
		p.Arguments = json.RawMessage("{}")
	}
	s.cfg, s.cfgErr = nil, nil
	for _, t := range toolDefs() {
		if t.name != p.Name {
			continue
		}
		text, err := t.run(s, p.Arguments, system.NewMemFS())
		if err != nil {
			return obj{"content": []obj{{"type": "text", "text": err.Error()}}, "isError": true}, nil
		}
		return obj{"content": []obj{{"type": "text", "text": text}}}, nil
	}
	return nil, &Error{Code: -32602, Message: "unknown tool: " + p.Name}
}
