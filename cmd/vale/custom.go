package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"text/template"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/system"
)

// ProcessedFile represents a file that Vale has linted.
type ProcessedFile struct {
	Alerts []core.Alert
	Path   string
}

// Data holds the information exposed to UI templates.
type Data struct {
	Files       []ProcessedFile
	LintedTotal int
	// Errors, Warnings and Suggestions count the run's alerts by level.
	Errors, Warnings, Suggestions int
}

// PrintCustomAlerts formats the given alerts using a user-defined template.
func PrintCustomAlerts(linted []*core.File, cfg *core.Config) (bool, error) {
	var alertCount int

	path := cfg.Flags.Output
	if !system.FileExists(path) {
		path = core.FindAsset(cfg, path)
	}
	if path == "" {
		return false, core.NewUsageError("--output", fmt.Errorf(
			"'%s' isn't %s, or a template file that exists",
			cfg.Flags.Output, strings.Join(outputs, ", ")))
	}

	b, err := os.ReadFile(path)
	if err != nil {
		return false, core.NewE100("template", err)
	}
	text := string(b)

	// Rendered whole before any of it is printed, so a template that fails
	// leaves no half of a report behind.
	var out bytes.Buffer
	t, err := template.New(filepath.Base(path)).
		Funcs(templateFuncs()).Funcs(funcs).Funcs(tableFuncs(&out)).Parse(text)
	if err != nil {
		return false, core.NewE100("template", err)
	}

	formatted := []ProcessedFile{}
	data := Data{LintedTotal: len(linted)}
	for _, f := range linted {
		if len(f.Alerts) == 0 {
			continue
		}
		failed := false
		for _, a := range f.SortedAlerts() {
			switch a.Severity {
			case "error":
				data.Errors++
				failed = true
			case "warning":
				data.Warnings++
			default:
				data.Suggestions++
			}
		}
		if failed {
			alertCount++
		}
		formatted = append(formatted, ProcessedFile{
			Path:   f.Path,
			Alerts: f.Alerts,
		})
	}

	data.Files = formatted
	if err = t.Execute(&out, data); err != nil {
		return false, core.NewE100("template", err)
	}
	return alertCount != 0, writeOut(out.Bytes())
}
