package main

import (
	"fmt"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
)

// The alerts written a file at a time are what one call wrote.
func TestAlertsJSONIsMarshalIndent(t *testing.T) {
	var linted []*core.File
	want := map[string][]core.Alert{}
	for i, path := range []string{"b.md", "a/<x>&.md", "é \"q\".md", "none.md", "b.md", "z\\w.md"} {
		f := &core.File{Path: path}
		if path != "none.md" {
			for k := range 1 + i {
				f.Alerts = append(f.Alerts, core.Alert{
					Check: fmt.Sprintf("S.R%d", k), Line: 9 - k, Span: []int{k + 1, k + 3},
					Message: "a <b> & \"c\"\n", Severity: []string{"warning", "error"}[k%2],
					Action: core.Action{Name: "replace", Params: []string{"x"}},
				})
			}
		}
		linted = append(linted, f)
		for _, a := range f.SortedAlerts() {
			want[path] = append(want[path], a)
		}
	}
	got, failed := alertsJSON(linted)
	if string(got) != getJSON(want) {
		t.Errorf("got\n%s\nwant\n%s", got, getJSON(want))
	}
	if !failed {
		t.Error("an error went unsaid")
	}
	if empty, bad := alertsJSON(linted[3:4]); string(empty) != getJSON(map[string][]core.Alert{}) || bad {
		t.Errorf("no alerts: got %s, %v", empty, bad)
	}
}
