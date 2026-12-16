//go:build !windows

package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/vale-cli/vale/v3/internal/core"
)

// A transform that does not come back is an error for its file.
func TestXSLTRunsOutOfTime(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "xsltproc"), []byte("#!/bin/sh\nexec /bin/sleep 30\n"), 0o700); err != nil { //nolint:gosec // run below
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	xsltLimit = 100 * time.Millisecond
	t.Cleanup(func() { xsltLimit = time.Minute })

	start := time.Now()
	err := (&Linter{}).lintXML(&core.File{Path: "t.xml", Content: "<a/>", Transform: "t.xsl"})
	if err == nil || !strings.Contains(err.Error(), "did not finish within 100ms") {
		t.Fatalf("got %v, want the transform out of time", err)
	}
	if took := time.Since(start); took > 10*time.Second {
		t.Errorf("waited %v", took)
	}
}
