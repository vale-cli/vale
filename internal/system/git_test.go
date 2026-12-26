package system

import (
	"os"
	"path/filepath"
	"testing"
)

func TestIsGitDir(t *testing.T) {
	for name, want := range map[string]bool{
		".git": true, ".Git": true, ".git.": true, ".git\x20": true, "git~1": true,
		".g\u200cit": true, ".git::$INDEX_ALLOCATION": true,
		"git": false, ".github": false, ".gitignore": false, "Git": false, "": false,
	} {
		if got := IsGitDir(name); got != want {
			t.Errorf("IsGitDir(%q) = %v, want %v", name, got, want)
		}
	}
}

func TestUnarchiveLeavesOutGit(t *testing.T) {
	src := zipWith(t, map[string]string{
		"Pkg/styles/.git/config": "x",
		"Pkg/.GIT/hooks/post":    "x",
		"Pkg/Rule.yml":           "kept",
	})
	dest := t.TempDir()
	if err := Unarchive(src, dest); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "Pkg", "Rule.yml")); err != nil {
		t.Error(err)
	}
	for _, name := range []string{"Pkg/styles/.git", "Pkg/.GIT"} {
		if _, err := os.Lstat(filepath.Join(dest, filepath.FromSlash(name))); err == nil {
			t.Errorf("%s was unpacked", name)
		}
	}
}
