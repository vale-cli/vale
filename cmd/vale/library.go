package main

import (
	"encoding/json"

	"github.com/adrg/strutil/metrics"
)

var library = "https://raw.githubusercontent.com/vale-cli/packages/master/library.json"

// libraries holds each library read in this run, by its URL: a sync asks
// once for all its packages.
var libraries = map[string][]Style{}

func getLibrary(_ string) ([]Style, error) {
	if styles, read := libraries[library]; read {
		return styles, nil
	}
	styles := []Style{}

	resp, err := fetchJSON(library)
	if err != nil {
		return styles, err
	} else if err = json.Unmarshal(resp, &styles); err != nil {
		return styles, err
	}

	libraries[library] = styles
	return styles, nil
}

// inLibrary returns the URL the library lists for name, or "" when it
// lists none. An error means the library itself couldn't be read.
func inLibrary(name, path string) (string, error) {
	entry, err := libraryEntry(name, path)
	return entry.URL, err
}

// libraryEntry returns the library's entry for name, or an empty one when
// it lists none.
func libraryEntry(name, path string) (Style, error) {
	lookup, err := getLibrary(path)
	if err != nil {
		return Style{}, err
	}

	for _, entry := range lookup {
		if name == entry.Name {
			return entry, nil
		}
	}

	return Style{}, nil
}

// maxNameDistance is how far a name may be from a library entry's and
// still be taken for a misspelling of it.
const maxNameDistance = 2

// nearestInLibrary returns the entry name was probably meant to be: one
// that differs only in case, or the closest within maxNameDistance.
func nearestInLibrary(name, path string) string {
	lookup, err := getLibrary(path)
	if err != nil {
		return ""
	}

	metric := metrics.NewLevenshtein()
	metric.CaseSensitive = false

	best, distance := "", maxNameDistance+1
	for _, entry := range lookup {
		// A tie goes to the name that sorts first.
		if d := metric.Distance(name, entry.Name); d < distance ||
			(d == distance && entry.Name < best) {
			best, distance = entry.Name, d
		}
	}
	return best
}
