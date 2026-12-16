package core

import (
	"testing"
	"time"
)

func TestParseFrontMatter(t *testing.T) {
	for name, c := range map[string]struct {
		page, body string
		found      bool
		key        string
		want       any
	}{
		"YAML":             {"---\ntitle: A\n---\nbody\n", "body\n", true, "title", "A"},
		"YAML, named":      {"---yaml\ntitle: A\n---\n", "", true, "title", "A"},
		"blank lines":      {"\n\n---\ndraft: yes\n---\n\nbody", "\nbody", true, "draft", true},
		"CRLF":             {"---\r\ntitle: A\r\n---\r\nbody\r\n", "body\r\n", true, "title", "A"},
		"TOML":             {"+++\ntitle = \"A\"\n+++\nbody\n", "body\n", true, "title", "A"},
		"TOML, named":      {"---toml\nn = 1\n---\nb", "b", true, "n", int64(1)},
		"TOML, local date": {"+++\nd = 2024-01-02\n+++\n", "", true, "d", time.Date(2024, 1, 2, 0, 0, 0, 0, time.Local)},
		"JSON":             {";;;\n{\"a\": 1}\n;;;\nb", "b", true, "a", float64(1)},
		"JSON, named":      {"---json\n{\"a\": 1}\n---\nb", "b", true, "a", float64(1)},
		"JSON, bare":       {"{\n\"a\": 1\n}\n\nbody\n", "body\n", true, "a", float64(1)},
		"no blank line":    {"{\n\"a\": 1\n}\nbody\n", "{\n\"a\": 1\n}\nbody\n", false, "", nil},
		"never closed":     {"---\ntitle: A\n", "---\ntitle: A\n", false, "", nil},
		"not first":        {"text\n---\na: 1\n---\n", "text\n---\na: 1\n---\n", false, "", nil},
		"none":             {"body only\n", "body only\n", false, "", nil},
		"empty":            {"", "", false, "", nil},
	} {
		var meta map[string]any
		body, found, err := ParseFrontMatter(c.page, &meta)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		if body != c.body || found != c.found {
			t.Errorf("%s: body %q, found %v", name, body, found)
		}
		if c.key != "" && meta[c.key] != c.want {
			t.Errorf("%s: %s = %#v, want %#v", name, c.key, meta[c.key], c.want)
		}
	}

	if _, _, err := ParseFrontMatter("---\n: bad: [\n---\n", &map[string]any{}); err == nil {
		t.Error("front matter that does not parse is an error")
	}
}
