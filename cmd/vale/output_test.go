package main

import (
	"bytes"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"testing"
	"text/template"

	"github.com/vale-cli/vale/v3/internal/core"
)

// A table is drawn into the same buffer as the rest of the template, so it
// lands where the template renders it.
func TestTemplateTableKeepsItsPlace(t *testing.T) {
	var out bytes.Buffer
	text := `before{{$t := newTable false}}{{$t = addRow $t (splitList "|" "a|b")}}{{$_ := renderTable $t}}after`
	tm, err := template.New("t").Funcs(templateFuncs()).Funcs(funcs).Funcs(tableFuncs(&out)).Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	if err = tm.Execute(&out, nil); err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`\Abefore\s+a\s+b\s+after\z`).Match(out.Bytes()) {
		t.Errorf("table out of place: %q", out.String())
	}
}

// A write to stdout that fails is the run's error.
func TestWriteFailureIsAnError(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	r.Close()
	w.Close()

	stdout := os.Stdout
	os.Stdout = w
	defer func() { os.Stdout = stdout }()

	for name, write := range map[string]func() (bool, error){
		"JSON": func() (bool, error) { return PrintJSONAlerts(nil) },
		"line": func() (bool, error) {
			return PrintLineAlerts([]*core.File{{Path: "a.md", Alerts: []core.Alert{{Check: "S.R", Span: []int{1, 2}}}}}, false)
		},
		"CLI":    func() (bool, error) { return PrintVerboseAlerts(nil, false) },
		"counts": func() (bool, error) { return PrintJSONAlertsWithCounts(nil, nil) },
	} {
		_, err = write()
		if err == nil || !strings.Contains(err.Error(), "can't write the results") {
			t.Errorf("%s: a failed write was reported as %v", name, err)
		}
	}
}

func TestJSONErrorCarriesContext(t *testing.T) {
	var out bytes.Buffer
	ShowError(core.NewE100("--glob", os.ErrInvalid), "JSON", &out)

	var got struct{ Context, Code string }
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Context != "--glob" || got.Code != "E100" {
		t.Errorf("got %+v", got)
	}

	// An error with a position has no context to print.
	out.Reset()
	ShowError(&core.Error{Code: "E201", Path: "a.ini", Line: 2, Msg: "m"}, "JSON", &out)
	if strings.Contains(out.String(), "Context") {
		t.Errorf("empty context printed: %s", out.String())
	}
}
