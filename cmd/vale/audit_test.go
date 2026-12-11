package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/mcp"
)

func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, text := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestAuditTreeReadsAPackage(t *testing.T) {
	root := writeTree(t, map[string]string{
		"Pkg/meta.json":                         `{"vale_version": ">=3.30.0", "feed": "x"}`,
		"Pkg/styles/Acme/Lines.yml":             "extends: script\nscope: raw\nscript: Lines.tengo\n",
		"Pkg/styles/config/scripts/Lines.tengo": "text := import(\"text\")\nlines := text.split(scope, \"\\n\")\n",
		"Pkg/.github/workflows/ci.yml":          "on: push\njobs: {}\n",
		"Pkg/pnpm-lock.yaml":                    "lockfileVersion: 9\n",
		"Pkg/.git/config.yml":                   "extends: existence\n",
		"Pkg/README.md":                         "# Pkg\n",
	})
	files := map[string]string{}
	if err := auditTree(filepath.Join(root, "Pkg"), files); err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 {
		t.Fatalf("want the rule, its script, and meta.json; got %v", files)
	}

	out, _ := json.Marshal(mcp.AuditFiles(files, []string{"upgrade"}))
	var res audited
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatal(err)
	}
	report := auditReport(res)
	for _, want := range []string{
		"Upgrades\n\n  Acme.Lines  own-lines  Vale >= 3.30.0\n    splits the scope into lines itself\n",
		"    https://docs.vale.sh/checks/script#the-page-as-written\n",
		"  1 rule  no-tests  Vale >= 3.24.0\n    the rule has no test case",
		"1 rule, 2 findings: 2 upgrades.\n",
		"Vale 3.30.0: 1 fix for 1 rule.\nVale 3.24.0: 1 fix for 1 rule.\nThe package declares Vale >=3.30.0; the upgrades need Vale >= 3.30.0.\n",
	} {
		if !strings.Contains(report, want) {
			t.Errorf("the report lacks %q:\n%s", want, report)
		}
	}

	if err := auditTree(filepath.Join(root, "Nope"), files); err == nil {
		t.Error("a path that is no directory is an error")
	}
}
