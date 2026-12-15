package spell

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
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
	got, err := ExpandEntry(aff, "deploy/SR")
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
	if got, err = ExpandEntry(aff, "deploy"); err != nil || len(got) != 1 || got[0] != "deploy" {
		t.Fatalf("bare entry: %v, %v", got, err)
	}
	if _, err = ExpandEntry(aff, "deploy/Q"); err == nil {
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
