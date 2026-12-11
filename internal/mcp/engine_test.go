package mcp

import (
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

// TestLoadFilesRejectsOversizedFile proves the per-file cap applies to MCP
// tool calls too, not just valed's HTTP handlers — a remote client's
// lint_text/check_config arguments go through the same loadFiles as a
// project's own asset files.
func TestLoadFilesRejectsOversizedFile(t *testing.T) {
	fs := system.NewMemFS()
	big := strings.Repeat("a", maxFileSize+1)

	err := loadFiles(fs, map[string]string{"styles/T/big.dic": big})
	if err == nil {
		t.Fatal("expected an error for a file over the per-file limit, got nil")
	}
	if !strings.Contains(err.Error(), "per-file limit") {
		t.Errorf("error = %v, want it to mention the per-file limit", err)
	}
}

// TestLoadFilesAcceptsFileUnderLimit is the passing counterpart: a file at
// exactly the limit must still load and lint normally.
func TestLoadFilesAcceptsFileUnderLimit(t *testing.T) {
	fs := system.NewMemFS()
	ok := strings.Repeat("a", maxFileSize)

	if err := loadFiles(fs, map[string]string{"styles/T/ok.dic": ok}); err != nil {
		t.Fatalf("loadFiles: %v", err)
	}
}
