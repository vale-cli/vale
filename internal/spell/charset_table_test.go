//go:build !vale_nodict

package spell

import "testing"

func TestLookupCharset(t *testing.T) {
	for name, c := range map[string]struct {
		in   []byte
		want string
	}{
		"ISO8859-2":    {[]byte{0xB3}, "ł"},
		"iso-8859-15":  {[]byte{0xA4}, "€"},
		"KOI8-R":       {[]byte{0xC1}, "а"},
		"windows-1251": {[]byte{0xE0}, "а"},
		"Windows-1252": {[]byte{0x80}, "€"},
		"latin1":       {[]byte{0xE9}, "é"},
		"US-ASCII":     {[]byte("a"), "a"},
	} {
		decode, err := lookupCharset(name)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		got, err := decode(c.in)
		if err != nil || string(got) != c.want {
			t.Errorf("%s: got %q, %v; want %q", name, got, err, c.want)
		}
	}
	for _, name := range []string{"EUC-KR", "Shift_JIS", "GBK", "nope"} {
		if _, err := lookupCharset(name); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}
