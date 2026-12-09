package nlp

import "testing"

func TestUnmasked(t *testing.T) {
	for text, want := range map[string]string{
		"A claim. *\n\nThe source. **\n": "A claim.  \n\nThe source.   \n",
		"5 * 3 is *this*.":               "5   3 is *this*.",
		"No masks.":                      "No masks.",
		"The source.\u00a0**":            "The source.\u00a0  ",
	} {
		if got := unmasked(text); got != want {
			t.Errorf("unmasked(%q) = %q, want %q", text, got, want)
		}
	}
}
