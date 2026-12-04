package main

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"sort"
	gosync "sync"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/core"
)

// PrintJSONAlerts prints Alerts in map[file.path][]Alert form.
func PrintJSONAlerts(linted []*core.File) bool {
	out, failed := alertsJSON(linted)
	os.Stdout.Write(append(out, '\n')) //nolint:errcheck // as fmt.Println was
	return failed
}

// alertsJSON is each file's alerts under its path, as
// json.MarshalIndent(map[string][]core.Alert, "", "  ") writes them, and
// whether any is an error. Each file is written on its own, several at a
// time: a large run's alerts took as long to write, one after another, as
// a tenth of its linting.
func alertsJSON(linted []*core.File) ([]byte, bool) {
	type entry struct {
		path  string
		key   []byte
		body  []byte
		err   error
		fails bool
	}
	// A path linted twice has its alerts joined, in the order given.
	at := map[string]int{}
	var alerts [][]core.Alert
	var entries []*entry
	for _, f := range linted {
		sorted := f.SortedAlerts()
		if len(sorted) == 0 {
			continue
		}
		i, ok := at[f.Path]
		if !ok {
			i = len(entries)
			at[f.Path] = i
			entries = append(entries, &entry{path: f.Path})
			alerts = append(alerts, nil)
		}
		if alerts[i] == nil {
			alerts[i] = sorted
		} else {
			alerts[i] = append(alerts[i][:len(alerts[i]):len(alerts[i])], sorted...)
		}
	}

	var wg gosync.WaitGroup
	next := make(chan int)
	for range min(runtime.GOMAXPROCS(0), len(entries)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range next {
				e := entries[i]
				for _, a := range alerts[i] {
					e.fails = e.fails || a.Severity == "error"
				}
				if e.key, e.err = json.Marshal(e.path); e.err == nil {
					e.body, e.err = json.MarshalIndent(alerts[i], "  ", "  ")
				}
			}
		}()
	}
	for i := range entries {
		next <- i
	}
	close(next)
	wg.Wait()

	sort.Slice(entries, func(i, j int) bool { return entries[i].path < entries[j].path })
	failed := false
	size := 4
	for _, e := range entries {
		if e.err != nil {
			return []byte(e.err.Error()), failed
		}
		failed = failed || e.fails
		size += len(e.key) + len(e.body) + 6
	}
	if len(entries) == 0 {
		return []byte("{}"), false
	}
	out := make([]byte, 0, size)
	out = append(out, '{', '\n')
	for i, e := range entries {
		if i > 0 {
			out = append(out, ',', '\n')
		}
		out = append(out, ' ', ' ')
		out = append(out, e.key...)
		out = append(out, ':', ' ')
		out = append(out, e.body...)
	}
	return append(out, '\n', '}'), failed
}

// countAlerts tallies this run's alerts per enabled check, seeding every
// check the manager loaded with zero. Runtime names (a consistency rule's
// per-pair entries) collapse onto the rule that produced them.
func countAlerts(mgr *check.Manager, linted []*core.File) map[string]int {
	counts := map[string]int{}
	for name := range mgr.Rules() {
		counts[name] = 0
	}
	for _, f := range linted {
		for _, a := range f.Alerts {
			name := a.Check
			if _, known := counts[name]; !known {
				name = mgr.RuleForAlert(name)
			}
			counts[name]++
		}
	}
	return counts
}

// jsonWithCounts is the opt-in `--counts` shape: the usual alert map under
// `files`, plus one entry per enabled check under `counts`. Zeros are the
// point -- an enabled check that never fires is otherwise invisible, and a
// dead rule is indistinguishable from a working one.
type jsonWithCounts struct {
	Files  map[string][]core.Alert `json:"files"`
	Counts map[string]int          `json:"counts"`
}

// PrintJSONAlertsWithCounts prints alerts alongside per-check counts. The
// counts reflect the alerts in this output: a check silenced by the alert
// level still reads 0, which keeps the two halves of the report consistent.
func PrintJSONAlertsWithCounts(linted []*core.File, counts map[string]int) bool {
	alertCount := 0
	out := jsonWithCounts{Files: map[string][]core.Alert{}, Counts: counts}
	for _, f := range linted {
		for _, a := range f.SortedAlerts() {
			if a.Severity == "error" {
				alertCount++
			}
			out.Files[f.Path] = append(out.Files[f.Path], a)
		}
	}
	fmt.Println(getJSON(out))
	return alertCount != 0
}
