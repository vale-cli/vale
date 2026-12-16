package core

import (
	"encoding/json"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
	"gopkg.in/yaml.v2"
)

// A page's front matter opens on its first line that is not blank, with
// one of these, and runs to the line that closes it.
var frontMatterForms = []struct {
	open, shut string
	decode     func([]byte, any) error
	// braces are part of the data: JSON written as a bare object, which
	// also needs a blank line after it.
	braces bool
}{
	{"---", "---", yaml.Unmarshal, false},
	{"---yaml", "---", yaml.Unmarshal, false},
	{"+++", "+++", decodeTOML, false},
	{"---toml", "---", decodeTOML, false},
	{";;;", ";;;", json.Unmarshal, false},
	{"---json", "---", json.Unmarshal, false},
	{"{", "}", json.Unmarshal, true},
}

// ParseFrontMatter decodes a page's front matter into v and returns what
// follows it. A page with none is all body, and found is false.
func ParseFrontMatter(content string, v any) (body string, found bool, err error) { //nolint:nonamedreturns // three results read better named
	at := 0
	line := func() (string, int, bool) { // the line, where it starts, and whether it is the last
		start := at
		end := strings.IndexByte(content[at:], '\n')
		if end < 0 {
			at = len(content)
			return strings.TrimSpace(content[start:]), start, true
		}
		at += end + 1
		return strings.TrimSpace(content[start:at]), start, false
	}

	form := -1
	begin := 0
	for form < 0 {
		text, start, last := line()
		if text == "" {
			if last {
				return content, false, nil
			}
			continue
		}
		for i, f := range frontMatterForms {
			if f.open == text {
				form, begin = i, at
				if f.braces {
					begin = start
				}
				break
			}
		}
		if form < 0 {
			return content, false, nil
		}
	}

	f := frontMatterForms[form]
	for {
		text, start, last := line()
	check:
		if text != f.shut {
			if last {
				return content, false, nil
			}
			continue
		}
		stop := start
		if f.braces {
			stop = at
			if text, start, last = line(); text != "" {
				goto check
			}
		}
		if err = f.decode([]byte(content[begin:stop]), v); err != nil {
			return "", false, err
		}
		return content[at:], true, nil
	}
}

// decodeTOML reads TOML with its dates as times: one that names no zone
// is in the local one.
func decodeTOML(data []byte, v any) error {
	if err := toml.Unmarshal(data, v); err != nil {
		return err
	}
	switch m := v.(type) {
	case *map[string]any:
		plainDates(*m)
	case map[string]any:
		plainDates(m)
	}
	return nil
}

func plainDates(v any) any {
	switch x := v.(type) {
	case map[string]any:
		for k, e := range x {
			x[k] = plainDates(e)
		}
	case []any:
		for i, e := range x {
			x[i] = plainDates(e)
		}
	case toml.LocalDate:
		return x.AsTime(time.Local)
	case toml.LocalDateTime:
		return x.AsTime(time.Local)
	}
	return v
}
