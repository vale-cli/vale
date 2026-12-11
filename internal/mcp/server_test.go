package mcp

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/system"
)

const testINI = "StylesPath = styles\nMinAlertLevel = suggestion\n\n[*.md]\nBasedOnStyles = Acme\n"

const veryRule = "extends: existence\nmessage: \"Avoid '%s'.\"\nlevel: warning\ntokens:\n  - very\n"

// project is a server over a project on disk holding files.
func project(t *testing.T, files map[string]string) *Server {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := files[".vale.ini"]; !ok {
		files[".vale.ini"] = testINI
	}
	for path, src := range files {
		full := filepath.Join(root, filepath.FromSlash(path))
		if err = os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(full, []byte(src), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err = os.MkdirAll(filepath.Join(root, "styles"), 0o755); err != nil {
		t.Fatal(err)
	}
	flags := &core.CLIFlags{Path: filepath.Join(root, ".vale.ini"), IgnoreGlobal: true}
	return &Server{Version: "test", flags: flags, root: root}
}

// run calls a tool and returns its text and whether it was an error.
func run(t *testing.T, s *Server, name string, args obj) (string, bool) {
	t.Helper()
	argsJSON, _ := json.Marshal(args)
	params, _ := json.Marshal(obj{"name": name, "arguments": json.RawMessage(argsJSON)})
	res, rerr := s.callTool(params)
	if rerr != nil {
		t.Fatalf("%s: rpc error: %v", name, rerr)
	}
	m := res.(obj)
	isErr, _ := m["isError"].(bool)
	return m["content"].([]obj)[0]["text"].(string), isErr
}

// call runs a tool over files given in memory, by putting them in a project
// first: a style's `files`, or a `corpus` of documents.
func call(t *testing.T, _ *system.MemFS, name string, args obj) string {
	t.Helper()
	files := map[string]string{}
	if given, ok := args["files"].(map[string]string); ok {
		delete(args, "files")
		for path, src := range given {
			files[path] = src
			if parts := strings.Split(path, "/"); len(parts) == 3 {
				args["style"] = parts[1]
			}
		}
	}
	if given, ok := args["corpus"].(map[string]string); ok {
		var names []string
		for path, src := range given {
			files[path] = src
			names = append(names, path)
		}
		sort.Strings(names)
		args["corpus"] = names
	}
	text, isErr := run(t, project(t, files), name, args)
	if isErr {
		t.Fatalf("%s: tool error: %s", name, text)
	}
	return text
}

func TestServeAnswersALine(t *testing.T) {
	s := project(t, map[string]string{})
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize"}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n" +
		`not json` + "\n" +
		`{"jsonrpc":"2.0","id":3,"method":"nope"}`)
	var out bytes.Buffer
	if err := s.Serve(in, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 4 {
		t.Fatalf("four answers for four requests and no answer for the notification; got %d:\n%s", len(lines), out.String())
	}
	if !strings.Contains(lines[0], `"name":"vale"`) {
		t.Errorf("initialize: %s", lines[0])
	}
	for _, name := range []string{"lint_text", "scaffold_rule", "diagnose_rule", "test_rule", "stress_rule", "diff_rule", "audit_style", "list_rules", "explain_rule", "sync"} {
		if !strings.Contains(lines[1], `"name":"`+name+`"`) {
			t.Errorf("tools/list is missing %s", name)
		}
	}
	if !strings.Contains(lines[2], "-32700") || !strings.Contains(lines[3], "-32601") {
		t.Errorf("errors: %s\n%s", lines[2], lines[3])
	}
}

func TestLintTextUsesTheProject(t *testing.T) {
	s := project(t, map[string]string{
		"styles/Acme/Very.yml": veryRule,
		"docs/a.md":            "This is very good.\n",
		"notes.txt":            "This is very good.\n",
	})
	out, isErr := run(t, s, "lint_text", obj{"path": "docs/a.md"})
	if isErr || !strings.Contains(out, `"Check": "Acme.Very"`) {
		t.Errorf("a file is linted with the project's styles; got %s", out)
	}
	// The configuration's sections apply by path.
	if out, _ = run(t, s, "lint_text", obj{"path": "notes.txt"}); !strings.Contains(out, `"count": 0`) {
		t.Errorf("no section covers a .txt file; got %s", out)
	}
	if out, _ = run(t, s, "lint_text", obj{"text": "A very odd one.\n"}); !strings.Contains(out, `"count": 1`) {
		t.Errorf("text is linted as Markdown by default; got %s", out)
	}
	if out, _ = run(t, s, "lint_text", obj{"text": "A very odd one.\n", "path": "new.txt"}); !strings.Contains(out, `"count": 0`) {
		t.Errorf("text is linted as the file it will be; got %s", out)
	}
}

func TestRuleByPathResolvesItsStyle(t *testing.T) {
	s := project(t, map[string]string{
		"styles/Acme/Very.yml": veryRule,
		// A script rule that names a file beside it.
		"styles/Acme/Long.yml":             "extends: script\nmessage: \"Too long.\"\nscope: raw\nscript: long.tengo\n",
		"styles/config/scripts/long.tengo": "text := import(\"text\")\nmatches := []\nif len(scope) > 5 {\n  matches = append(matches, {begin: 0, end: 1})\n}\n",
	})
	out, isErr := run(t, s, "test_rule", obj{"path": "styles/Acme/Very.yml",
		"tests": []obj{{"input": "very", "expectMatch": true}, {"input": "fine", "expectMatch": false}}})
	if isErr || strings.Contains(out, `"pass": false`) {
		t.Errorf("a rule on disk is tested where it is; got %s", out)
	}
	if out, isErr = run(t, s, "diagnose_rule", obj{"path": "styles/Acme/Long.yml"}); isErr || !strings.Contains(out, "compiles") {
		t.Errorf("a script on the StylesPath resolves; got %s", out)
	}
	if out, isErr = run(t, s, "diagnose_rule", obj{"rule": veryRule, "path": "styles/Acme/Very.yml"}); !isErr {
		t.Errorf("`rule` and `path` together are refused; got %s", out)
	}
	if out, isErr = run(t, s, "diagnose_rule", obj{}); !isErr {
		t.Errorf("no rule is refused; got %s", out)
	}
}

func TestPathsStayInTheProject(t *testing.T) {
	s := project(t, map[string]string{"styles/Acme/Very.yml": veryRule})
	outside := filepath.Join(filepath.Dir(s.root), "outside.md")
	if err := os.WriteFile(outside, []byte("very\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(outside) })

	for _, path := range []string{"../outside.md", outside} {
		if out, isErr := run(t, s, "lint_text", obj{"path": path}); !isErr || !strings.Contains(out, "outside the project") {
			t.Errorf("%s is not read; got %s", path, out)
		}
	}
	// A link out of the project is followed before it is judged.
	if err := os.Symlink(outside, filepath.Join(s.root, "link.md")); err == nil {
		if out, isErr := run(t, s, "lint_text", obj{"path": "link.md"}); !isErr {
			t.Errorf("a link leaving the project is not read; got %s", out)
		}
	}
	if out, isErr := run(t, s, "diff_rule", obj{"new_rule": veryRule, "corpus": []string{".."}}); !isErr {
		t.Errorf("a corpus outside the project is not read; got %s", out)
	}
}

func TestDiffRuleReadsTheCorpusFromDisk(t *testing.T) {
	s := project(t, map[string]string{
		"styles/Acme/Very.yml":   veryRule,
		"docs/a.md":              "This is very good.\n",
		"docs/deep/b.md":         "Also very good.\n",
		"docs/node_modules/c.md": "very\n",
		"docs/data.json":         "\"very\"\n",
	})
	wider := veryRule + "  - good\n"
	out, isErr := run(t, s, "diff_rule", obj{"old_path": "styles/Acme/Very.yml", "new_rule": wider, "corpus": []string{"docs"}})
	if isErr {
		t.Fatal(out)
	}
	var d ruleDiff
	if err := json.Unmarshal([]byte(out), &d); err != nil {
		t.Fatal(err)
	}
	if d.FilesScanned != 2 || d.Added != 2 || d.Removed != 0 {
		t.Errorf("a directory is read for its documents, below it too; got %+v", d)
	}
	if out, _ = run(t, s, "diff_rule", obj{"old_path": "styles/Acme/Very.yml", "new_rule": wider, "corpus": []string{"docs/*.md"}}); !strings.Contains(out, `"filesScanned": 1`) {
		t.Errorf("a glob names its matches; got %s", out)
	}
	if out, isErr = run(t, s, "diff_rule", obj{"new_rule": wider, "corpus": []string{"missing"}}); !isErr {
		t.Errorf("a corpus that is not there is an error; got %s", out)
	}
}

func TestScaffoldRuleNamesWhereToSave(t *testing.T) {
	s := project(t, map[string]string{})
	out, isErr := run(t, s, "scaffold_rule", obj{"check_type": "substitution", "style": "Acme", "name": "terms", "level": "error"})
	if isErr {
		t.Fatal(out)
	}
	var r struct {
		Path, Rule string
		Valid      bool
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if r.Path != "styles/Acme/Terms.yml" || !r.Valid || !strings.Contains(r.Rule, "level: error") {
		t.Errorf("got %+v", r)
	}
	if _, err := os.Stat(filepath.Join(s.root, "styles", "Acme")); err == nil {
		t.Error("the server writes nothing")
	}
	for _, c := range checks {
		if out, isErr = run(t, s, "scaffold_rule", obj{"check_type": c.Name}); isErr || !strings.Contains(out, `"valid": true`) {
			t.Errorf("the %s starter does not compile: %s", c.Name, out)
		}
	}
}

func TestAuditStyleByName(t *testing.T) {
	s := project(t, map[string]string{
		"styles/Acme/Range.yml": "extends: existence\nmessage: x\nlevel: error\nnonword: true\ntokens:\n  - '[A-z]+ing'\n",
		"styles/Other/Fine.yml": veryRule,
		"docs/a.md":             "Testing very much.\n",
	})
	out, isErr := run(t, s, "audit_style", obj{"style": "Acme", "sample": obj{"path": "docs/a.md"}})
	if isErr || !strings.Contains(out, "Acme.Range") || strings.Contains(out, "Other.Fine") || !strings.Contains(out, "compileFloorMs") {
		t.Errorf("one style is audited, and measured over a file; got %s", out)
	}
	if out, isErr = run(t, s, "audit_style", obj{"style": "Nope"}); !isErr || !strings.Contains(out, "`Acme`, `Other`") {
		t.Errorf("an unknown style names the ones there are; got %s", out)
	}
}

func TestStylesPathIsReadAgainWhenItChanges(t *testing.T) {
	s := project(t, map[string]string{"styles/Acme/Very.yml": veryRule})
	tests := []obj{{"input": "really", "expectMatch": true}}
	if out, _ := run(t, s, "test_rule", obj{"path": "styles/Acme/Very.yml", "tests": tests}); !strings.Contains(out, `"pass": false`) {
		t.Fatalf("got %s", out)
	}
	edited := strings.Replace(veryRule, "- very", "- really!?", 1)
	if err := os.WriteFile(filepath.Join(s.root, "styles", "Acme", "Very.yml"), []byte(edited), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, _ := run(t, s, "test_rule", obj{"path": "styles/Acme/Very.yml", "tests": tests}); !strings.Contains(out, `"pass": true`) {
		t.Errorf("an edit on disk is seen by the next call; got %s", out)
	}
}

func TestListRulesFollowsTheSections(t *testing.T) {
	s := project(t, map[string]string{
		".vale.ini":             "StylesPath = styles\nMinAlertLevel = suggestion\n\n[*.md]\nBasedOnStyles = Acme\nAcme.Loud = NO\nAcme.Very = error\n",
		"styles/Acme/Very.yml":  veryRule,
		"styles/Acme/Loud.yml":  strings.Replace(veryRule, "- very", "- loud", 1),
		"styles/Other/Fine.yml": veryRule,
	})
	out, isErr := run(t, s, "list_rules", obj{"path": "docs/new.md"})
	if isErr || !strings.Contains(out, `"rule": "Acme.Very"`) || !strings.Contains(out, `"level": "error"`) {
		t.Errorf("a rule its section runs is listed at the level the section gives it; got %s", out)
	}
	if strings.Contains(out, "Acme.Loud") || strings.Contains(out, "Other.Fine") {
		t.Errorf("a rule switched off, or of a style not in use, is not listed; got %s", out)
	}
	if out, _ = run(t, s, "list_rules", obj{"path": "notes.txt"}); strings.Contains(out, "Acme.") {
		t.Errorf("no section covers a .txt file; got %s", out)
	}
}

func TestExplainRule(t *testing.T) {
	s := project(t, map[string]string{
		".vale.ini":            "StylesPath = styles\nMinAlertLevel = suggestion\n\n[*.md]\nBasedOnStyles = Acme\nAcme.Very = error\n",
		"styles/Acme/Very.yml": veryRule + "link: https://example.com/very\n",
	})
	out, isErr := run(t, s, "explain_rule", obj{"rule": "Acme.Very", "path": "a.md"})
	if isErr {
		t.Fatal(out)
	}
	var r struct {
		Extends, Level, Link, Path, Source string
		Runs                               bool
	}
	if err := json.Unmarshal([]byte(out), &r); err != nil {
		t.Fatal(err)
	}
	if r.Extends != "existence" || r.Level != "error" || !r.Runs || r.Link == "" ||
		r.Path != "styles/Acme/Very.yml" || !strings.Contains(r.Source, "- very") {
		t.Errorf("got %+v", r)
	}
	if out, _ = run(t, s, "explain_rule", obj{"rule": "Acme.Very", "path": "a.txt"}); !strings.Contains(out, `"runs": false`) {
		t.Errorf("a rule is explained where it does not run, and said not to; got %s", out)
	}
	if out, isErr = run(t, s, "explain_rule", obj{"rule": "Acme.Nope"}); !isErr {
		t.Errorf("an unknown rule is an error; got %s", out)
	}
}

func TestSyncRunsWhatItIsGiven(t *testing.T) {
	s := project(t, map[string]string{})
	if out, isErr := run(t, s, "sync", obj{}); !isErr {
		t.Errorf("a server with no sync says so; got %s", out)
	}
	s.Sync = func() (string, error) { return "Synced Acme\n", nil }
	if out, isErr := run(t, s, "sync", obj{}); isErr || out != "Synced Acme" {
		t.Errorf("got %q", out)
	}
	s.Sync = func() (string, error) { return "E100 no such package\n", os.ErrNotExist }
	if out, isErr := run(t, s, "sync", obj{}); !isErr || !strings.Contains(out, "no such package") {
		t.Errorf("a failed sync reports what it printed; got %q", out)
	}
}
