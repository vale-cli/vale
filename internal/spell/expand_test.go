package spell

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

func TestExpand(t *testing.T) {
	cases := []struct {
		word, flags string
		want        []string
	}{
		{"failover", "S", []string{"failover", "failovers"}},
		{"rebase", "DG", []string{"rebase", "rebased", "rebasing"}},
		{"Grafana", "M", []string{"Grafana", "Grafana's"}},
		{"CI/CD", "M", []string{"CI/CD", "CI/CD's"}},
		{"kubeadm", "", []string{"kubeadm"}},
	}
	for _, c := range cases {
		got, err := Expand(c.word, c.flags)
		if err != nil {
			t.Fatalf("Expand(%q, %q): %v", c.word, c.flags, err)
		}
		sort.Strings(got)
		sort.Strings(c.want)
		if !reflect.DeepEqual(got, c.want) {
			t.Errorf("Expand(%q, %q) = %v, want %v", c.word, c.flags, got, c.want)
		}
	}
}

func TestExpandRejectsBadEntries(t *testing.T) {
	for _, c := range [][2]string{{"quxelate", "S9"}, {"", "S"}} {
		if _, err := Expand(c[0], c[1]); err == nil {
			t.Errorf("Expand(%q, %q) succeeded, want an error", c[0], c[1])
		}
	}
}

// A project's own `.aff` is read in the encoding its SET names.
func TestExpandWith(t *testing.T) {
	path := filepath.Join(t.TempDir(), "de_mini.aff")
	aff := "SET ISO8859-1\nSFX N Y 1\nSFX N 0 n e\nSFX U Y 1\nSFX U 0 \xfcr .\n"
	if err := os.WriteFile(path, []byte(aff), 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := ExpandWith(system.Default, path, "Schnittstelle", "NU")
	if err != nil {
		t.Fatal(err)
	}
	sort.Strings(got)
	if want := []string{"Schnittstelle", "Schnittstellen", "Schnittstelleür"}; !reflect.DeepEqual(got, want) {
		t.Errorf("ExpandWith = %v, want %v", got, want)
	}

	// S is a flag in the default file, not in this one.
	if _, err = ExpandWith(system.Default, path, "Schnittstelle", "S"); err == nil {
		t.Error("ExpandWith accepted a flag the file doesn't define")
	}
}

func TestExpandEntry(t *testing.T) {
	aff := "SET UTF-8\nSFX S Y 1\nSFX S   0     s      .\nSFX R Y 1\nSFX R   0     er/S   .\n"
	got, err := ExpandEntry(aff, "", "deploy/SR")
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"deploy": true, "deploys": true, "deployer": true, "deployers": true}
	for _, w := range got {
		delete(want, w)
	}
	if len(want) != 0 {
		t.Fatalf("missing %v in %v", want, got)
	}
	if got, err = ExpandEntry(aff, "", "deploy"); err != nil || len(got) != 1 || got[0] != "deploy" {
		t.Fatalf("bare entry: %v, %v", got, err)
	}
	if _, err = ExpandEntry(aff, "", "deploy/Q"); err == nil {
		t.Fatal("an unknown flag should be an error")
	}
}

func TestExpandFormsVia(t *testing.T) {
	forms, err := ExpandForms("utilize", "DG")
	if err != nil {
		t.Fatal(err)
	}
	flags := map[string]string{}
	for _, f := range forms {
		flags[f.Word] = f.Flags()
	}
	want := map[string]string{"utilize": "", "utilized": "\x00D", "utilizing": "\x00G"}
	for w, v := range want {
		if flags[w] != v {
			t.Errorf("%s: flags %q, want %q", w, flags[w], v)
		}
	}

	// Two rules of one flag tag their forms apart.
	tried, _ := ExpandForms("try", "D")
	used, _ := ExpandForms("use", "D")
	if tried[1].Via == used[1].Via || tried[1].Flags() != used[1].Flags() {
		t.Errorf("tried %q, used %q: want different rules of one flag", tried[1].Via, used[1].Via)
	}
}

// `*` is the endings the dictionary gives a word, and none of its prefixes.
func TestExpandDictFlags(t *testing.T) {
	if len(defaultDic) == 0 {
		t.Skip("no default dictionary in this build")
	}
	for word, want := range map[string][]string{
		"use":   {"use", "use's", "used", "uses", "using"},     // not `reuse`
		"happy": {"happier", "happiest", "happiness", "happy"}, // not `unhappy`
		"ran":   {"ran"},
		// Held only as `view/A` and `stall/I`.
		"review":  {"review", "review's", "reviewable", "reviewed", "reviewer", "reviewers", "reviewing", "reviews"},
		"install": {"install", "installed", "installing", "installs"},
	} {
		got, err := Expand(word, DictFlags)
		if err != nil {
			t.Fatal(err)
		}
		sort.Strings(got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("Expand(%q, *) = %q, want %q", word, got, want)
		}
	}
	if _, err := Expand("quxelate", DictFlags); err == nil {
		t.Error("a word outside the dictionary has no flags to take")
	}
}

// A project's own dictionary is the `.dic` beside its `.aff`, in the same
// encoding; a word's entries add up, and flags that aren't affixes don't count.
func TestExpandDictFlagsWith(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "de_mini.aff")
	aff := "SET ISO8859-1\nCOMPOUNDFLAG z\nPFX U Y 1\nPFX U 0 un .\nSFX A Y 1\nSFX A 0 e .\nSFX S Y 1\nSFX S 0 s .\n"
	if err := os.WriteFile(path, []byte(aff), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := ExpandWith(system.Default, path, "sch\u00f6n", DictFlags); err == nil {
		t.Error("read flags from a dictionary that isn't there")
	}

	dic := "4\nsch\xf6n/AU po:adj\nsch\xf6n/Sz\nsch\xf6ner/S\nand\\/or/S\n"
	if err := os.WriteFile(filepath.Join(dir, "de_mini.dic"), []byte(dic), 0o600); err != nil {
		t.Fatal(err)
	}
	for word, want := range map[string][]string{
		"sch\u00f6n": {"sch\u00f6n", "sch\u00f6ne", "sch\u00f6ns"},
		"and/or":     {"and/or", "and/ors"},
	} {
		got, err := ExpandWith(system.Default, path, word, DictFlags)
		if err != nil {
			t.Fatal(err)
		}
		sort.Strings(got)
		if !reflect.DeepEqual(got, want) {
			t.Errorf("ExpandWith(%q, *) = %q, want %q", word, got, want)
		}
	}
}

// The index finds every entry the dictionary lists, with the flags a plain
// read of its lines gives.
func TestDictIndex(t *testing.T) {
	if len(defaultDic) == 0 {
		t.Skip("no default dictionary in this build")
	}
	aff, err := defaultConfig()
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]string{}
	for _, line := range strings.Split(string(defaultDic), "\n")[1:] {
		if fields := strings.Fields(line); len(fields) > 0 {
			word, keys, _ := splitEntry(fields[0])
			want[word] = union(want[word], aff.parseFlags(keys))
		}
	}
	for word, flags := range want {
		got, ok := aff.entryFlags(defaultIndex(), word)
		if !ok || !slices.Equal(got, flags) {
			t.Fatalf("entryFlags(%q) = %q, %v, want %q", word, got, ok, flags)
		}
	}
}

func BenchmarkExpandDictFlags(b *testing.B) {
	for b.Loop() {
		if _, err := Expand("review", DictFlags); err != nil {
			b.Fatal(err)
		}
	}
}
