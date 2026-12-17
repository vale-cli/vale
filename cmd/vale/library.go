package main

import "encoding/json"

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
	lookup, err := getLibrary(path)
	if err != nil {
		return "", err
	}

	for _, entry := range lookup {
		if name == entry.Name {
			return entry.URL, nil
		}
	}

	return "", nil
}
