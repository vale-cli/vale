package check

import (
	"reflect"
	"testing"
)

func TestSubjectTags(t *testing.T) {
	cases := map[string][]string{
		"h2":                                    {"h2"},
		"h1, h2":                                {"h1", "h2"},
		"section > ul > li":                     {"li"},
		":is(h1, h2)":                           nil,
		"li:has(> pre[data-x]:last-child) + li": {"li"},
		"pre:not(.fenced)":                      {"pre"},
		"a[href$=\".html\"]":                    {"a"},
		"table + *":                             nil,
		"body > :first-child:not(section)":      nil,
		"h1, .note":                             nil,
		"section:has(> h1) ~ section:has(> h1) > h1": {"h1"},
	}
	for sel, want := range cases {
		if got := SubjectTags(sel); !reflect.DeepEqual(got, want) {
			t.Errorf("SubjectTags(%q) = %v, want %v", sel, got, want)
		}
	}
}
