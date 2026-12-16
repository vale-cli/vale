package mcp

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const outsideText = "kept outside the project"

// outside writes a file beside the project, and returns its path.
func outside(t *testing.T, s *Server, name string) string {
	t.Helper()
	path := filepath.Join(filepath.Dir(s.root), name)
	if err := os.WriteFile(path, []byte(outsideText+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(path) })
	return path
}

func TestFormatIsAnExtension(t *testing.T) {
	s := project(t, map[string]string{"styles/Acme/Very.yml": veryRule})
	tests := []obj{{"input": "very", "expectMatch": true}}
	for _, format := range []string{"x/../../t.dita", "../md", "a.b", "dita", ".dita"} {
		if out, isErr := run(t, s, "test_rule", obj{"rule": veryRule, "format": format, "tests": tests}); !isErr {
			t.Errorf("test_rule took the format %q: %s", format, out)
		}
		if out, isErr := run(t, s, "lint_text", obj{"text": "very", "format": format}); !isErr {
			t.Errorf("lint_text took the format %q: %s", format, out)
		}
	}
	for _, format := range []string{"", "md", ".rst"} {
		if out, isErr := run(t, s, "test_rule", obj{"rule": veryRule, "format": format, "tests": tests}); isErr {
			t.Errorf("test_rule refused the format %q: %s", format, out)
		}
	}
}

func TestLintTextReadsNoExternalEntity(t *testing.T) {
	s := project(t, map[string]string{"styles/Acme/Very.yml": veryRule})
	xml := `<!DOCTYPE a [<!ENTITY x SYSTEM "file:///etc/hosts">]><a>&x;</a>`
	if out, isErr := run(t, s, "lint_text", obj{"text": xml, "format": "xml"}); !isErr {
		t.Errorf("got %s", out)
	}
}

func TestCorpusStaysInTheProject(t *testing.T) {
	s := project(t, map[string]string{
		"styles/Acme/Very.yml": veryRule,
		"docs/a.md":            "This is very good.\n",
	})
	if err := os.Symlink(outside(t, s, "kept.txt"), filepath.Join(s.root, "docs", "link.md")); err != nil {
		t.Skip("no symlinks here")
	}
	all := "extends: existence\nmessage: \"%s\"\nlevel: warning\nscope: raw\nnonword: true\ntokens:\n  - '.+'\n"

	// A directory's link is read only where naming its file would be.
	out, isErr := run(t, s, "diff_rule", obj{"new_rule": all, "corpus": []string{"docs"}})
	if isErr || strings.Contains(out, outsideText) || !strings.Contains(out, `"filesScanned": 1`) {
		t.Errorf("got %s", out)
	}

	// A pattern is matched inside the project, and says nothing of a
	// file outside it.
	for _, pattern := range []string{"../kept*", filepath.Join(filepath.Dir(s.root), "kept*")} {
		out, isErr = run(t, s, "diff_rule", obj{"new_rule": all, "corpus": []string{pattern}})
		if !isErr || strings.Contains(out, "kept.txt") {
			t.Errorf("%s: got %s", pattern, out)
		}
	}
}

func TestScaffoldRuleTakesPlainNames(t *testing.T) {
	s := project(t, map[string]string{})
	for _, args := range []obj{
		{"check_type": "existence", "style": "..", "name": "x"},
		{"check_type": "existence", "style": "Acme", "name": ".github/workflows/ci"},
		{"check_type": "existence", "style": "/tmp", "name": "x"},
		{"check_type": "existence", "level": "warning\non: push"},
	} {
		if out, isErr := run(t, s, "scaffold_rule", args); !isErr {
			t.Errorf("%v: got %s", args, out)
		}
	}
}

func TestARuleOutOfTimeIsNotAPass(t *testing.T) {
	s := project(t, map[string]string{})
	slow := "extends: script\nmessage: slow\ntimeout: 0.05\nscript: |\n  matches := []\n  for { }\n"
	tests := []obj{{"input": "very", "expectMatch": false}}
	out, isErr := run(t, s, "test_rule", obj{"rule": slow, "tests": tests})
	if isErr || !strings.Contains(out, "did not finish") || strings.Contains(out, `"pass": true`) {
		t.Errorf("got %s", out)
	}

	// The next rule of that name, on text of that name, still runs.
	tests = []obj{{"input": "very", "expectMatch": true}}
	out, isErr = run(t, s, "test_rule", obj{"rule": veryRule, "tests": tests})
	if isErr || !strings.Contains(out, `"pass": true`) {
		t.Errorf("got %s", out)
	}
}

func TestServeReadsPastALongRequest(t *testing.T) {
	limit := maxRequest
	maxRequest = 64
	defer func() { maxRequest = limit }()

	s := project(t, map[string]string{})
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping","params":"` +
		strings.Repeat("a", 3<<20) + `"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"ping"}` + "\n")
	var out bytes.Buffer
	if err := s.Serve(in, &out); err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("an answer for each request; got %d:\n%s", len(lines), out.String())
	}
	if !strings.Contains(lines[0], "request too large") {
		t.Errorf("the long request: %s", lines[0])
	}
	if !strings.Contains(lines[1], `"id":2`) || strings.Contains(lines[1], "error") {
		t.Errorf("the request after it: %s", lines[1])
	}
}
