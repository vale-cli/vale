package lint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/system"
)

func TestOwnDoctype(t *testing.T) {
	cases := []struct{ name, src, want string }{
		{"none", `<doc>&a;</doc>`, `<doc>&a;</doc>`},
		{"in a comment", `<!-- <!DOCTYPE a SYSTEM "f"> --><doc/>`, `<!-- <!DOCTYPE a SYSTEM "f"> --><doc/>`},
		{"own entities", `<!DOCTYPE d [<!ENTITY a "x > y">]><d>&a;</d>`, `<!DOCTYPE d [<!ENTITY a "x > y">]><d>&a;</d>`},
		{"external subset", `<!DOCTYPE d SYSTEM "f.dtd"><d/>`, `<!DOCTYPE d []><d/>`},
		{"public", `<!DOCTYPE d PUBLIC "-//X" 'f.dtd'><d>&mdash;&co;</d>`,
			`<!DOCTYPE d [<!ENTITY mdash "&#8212;"><!ENTITY co "">]><d>&mdash;&co;</d>`},
		{"external entity", `<!DOCTYPE d [<!ENTITY a SYSTEM "f">]><d>&a;</d>`, `<!DOCTYPE d [<!ENTITY a "">]><d>&a;</d>`},
		{"parameter entity", `<!DOCTYPE d [<!ENTITY % p SYSTEM "f"> %p;]><d/>`, `<!DOCTYPE d []><d/>`},
		{"escaped keyword", `<!DOCTYPE d [<!ENTITY % p "<!ENTITY a SYST&#69;M 'f'>"> %p;]><d>&a;</d>`,
			`<!DOCTYPE d [<!ENTITY a "">]><d>&a;</d>`},
		{"the first declaration counts", `<!DOCTYPE d [<!ENTITY a "x"><!ENTITY a SYSTEM "f">]><d/>`,
			`<!DOCTYPE d [<!ENTITY a "x">]><d/>`},
		{"attributes", `<!DOCTYPE d [<!ELEMENT d ANY><!ATTLIST d id ID #IMPLIED>]><d/>`,
			`<!DOCTYPE d [<!ATTLIST d id ID #IMPLIED>]><d/>`},
		{"undeclared stays undeclared", `<!DOCTYPE d []><d>&a;</d>`, `<!DOCTYPE d []><d>&a;</d>`},
		{"lines", "<?xml version=\"1.0\"?>\n<!DOCTYPE d SYSTEM\n \"f\" [\n]>\n<d/>", "<?xml version=\"1.0\"?>\n<!DOCTYPE d []\n\n>\n<d/>"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := ownDoctype(c.src)
			if err != nil || got != c.want {
				t.Errorf("got  %q, %v\nwant %q", got, err, c.want)
			}
		})
	}
}

func TestOwnDoctypeRefuses(t *testing.T) {
	for name, src := range map[string]string{
		"UTF-16":             "\xFF\xFE<\x00d\x00/\x00>\x00",
		"UTF-16, no mark":    "<\x00d\x00/\x00>\x00",
		"UTF-7":              `<?xml version="1.0" encoding="UTF-7"?><d/>`,
		"two encodings":      `<?xml version="1.0" x='encoding="UTF-8"' encoding="UTF-7"?><d/>`,
		"no tag":             "Lo\xA7\x94",
		"empty":              "",
		"unfinished doctype": `<!DOCTYPE d [`,
		"unfinished comment": `<!DOCTYPE d [<!-- `,
		"half a comment":     `<!DOCTYPE d [<!-`,
		"not a declaration":  `<!DOCTYPE d [x]><d/>`,
		"unfinished literal": `<!DOCTYPE d SYSTEM "f><d/>`,
	} {
		if got, err := ownDoctype(src); err == nil {
			t.Errorf("%s: read as %q", name, got)
		}
	}
}

// No file a document names is read, whichever way it names it.
func TestXMLReadsOnlyTheDocument(t *testing.T) {
	if system.Which([]string{"xsltproc", "xsltproc.exe"}) == "" {
		t.Skip("xsltproc not installed")
	}
	dir := t.TempDir()
	write := func(name, text string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return "file:///" + strings.TrimPrefix(filepath.ToSlash(path), "/")
	}
	const marker = "marker7731"
	other := write("other.txt", marker+"\n")
	dtd := write("own.dtd", `<!ENTITY % f SYSTEM "`+other+`"><!ENTITY % w "<!ENTITY a '%f;'>">%w;`)
	write("t.xsl", `<xsl:stylesheet version="1.0" xmlns:xsl="http://www.w3.org/1999/XSL/Transform">
<xsl:template match="/"><html><body><p><xsl:value-of select="."/></p></body></html></xsl:template>
</xsl:stylesheet>`)

	fs := system.NewMemFS()
	fs.AddFile("/styles/P/R.yml", []byte("extends: existence\nmessage: \"%s\"\ntokens: [marker7731, ownword]\n"))
	cfg, err := core.LoadConfigFromStringFS(fs, "StylesPath = /styles\nMinAlertLevel = suggestion\n\n[*.xml]\nTransform = "+
		filepath.ToSlash(filepath.Join(dir, "t.xsl"))+"\nP.R = YES\n")
	if err != nil {
		t.Fatal(err)
	}

	linter, err := NewLinter(cfg)
	if err != nil {
		t.Fatal(err)
	}

	for name, src := range map[string]string{
		"subset":    `<!DOCTYPE d SYSTEM "` + other + `"><d>ownword</d>`,
		"own dtd":   `<!DOCTYPE d SYSTEM "` + dtd + `"><d>ownword &a;</d>`,
		"entity":    `<!DOCTYPE d [<!ENTITY a SYSTEM "` + other + `">]><d>ownword &a;</d>`,
		"parameter": `<!DOCTYPE d [<!ENTITY % p SYSTEM "` + other + `"> %p;]><d>ownword</d>`,
		"escaped":   `<!DOCTYPE d [<!ENTITY % p "<!ENTITY a SYST&#69;M '` + other + `'>"> %p;]><d>ownword &a;</d>`,
	} {
		t.Run(name, func(t *testing.T) {
			files, lintErr := linter.LintStringAs(src, "t.xml")
			if lintErr != nil {
				t.Fatalf("not linted: %v", lintErr)
			}
			var got []string
			for _, a := range files[0].Alerts {
				got = append(got, a.Match)
			}
			if strings.Join(got, " ") != "ownword" {
				t.Errorf("found %q, want only the document's own word", got)
			}
		})
	}
}
