package lint

import (
	"strings"
	"testing"
)

// What a converter adds that no one wrote is taken out of its HTML, and
// what it sets out as something else is set out as what it is.
func TestAsWritten(t *testing.T) {
	for _, tt := range []struct {
		name, got, want, gone string
	}{
		{"adoc admonition", adocAsWritten(`<div class="admonitionblock note">
<table>
<tr>
<td class="icon">
<div class="title">Note</div>
</td>
<td data-vale-line="1" class="content">
Mind this.
</td>
</tr>
</table>
</div>`), `<div data-vale-line="1" class="content">`, "Note"},
		{"adoc checklist", adocAsWritten("<ul class=\"checklist\">\n<li>\n<p>&#10003; done</p>"), "<p>done</p>", "&#10003;"},
		{"adoc footnote", adocAsWritten(`<p>A.<sup class="footnote">[<a id="_footnoteref_1" class="footnote" href="#_footnotedef_1">1</a>]</sup></p>
<div class="footnote" id="_footnotedef_1">
<a href="#_footnoteref_1">1</a>. The source.
</div>`), "The source.", "1</a>"},
		{"adoc image title", adocAsWritten(`<div class="imageblock">
<div class="content">
<img src="a.png" alt="A">
</div>
<div class="title">The <em>plot</em></div>
</div>`), "<figcaption>The <em>plot</em></figcaption>", `<div class="title">`},
		{"rst footnote", rstAsWritten(`<table class="docutils footnote" id="footnote-1">
<colgroup><col class="label" /><col /></colgroup>
<tbody valign="top">
<tr><td class="label">[1]</td><td>The source.</td></tr>
</tbody>
</table>`), `<div class="footnote" id="footnote-1">The source.</div>`, "[1]"},
		{"rst caption", rstAsWritten(`<p class="caption" data-vale-line="3">The plot</p>`), `<figcaption data-vale-line="3">The plot</figcaption>`, "<p"},
	} {
		if !strings.Contains(tt.got, tt.want) || strings.Contains(tt.got, tt.gone) {
			t.Errorf("%s: want %q and no %q in:\n%s", tt.name, tt.want, tt.gone, tt.got)
		}
	}
}
