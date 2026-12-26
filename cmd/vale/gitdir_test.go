package main

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/vale-cli/vale/v3/internal/core"
)

// checkout makes a project with a `.git` of its own, and returns it with a
// check that nothing under `.git` was changed, added, or removed.
func checkout(t *testing.T) (string, func()) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "proj")
	write(t, filepath.Join(root, ".git", "HEAD"), "ref: refs/heads/main\n")
	write(t, filepath.Join(root, ".git", "config"), "[core]\n")
	write(t, filepath.Join(root, ".git", "hooks", "sample"), "sample\n")

	before := treeDigest(filepath.Join(root, ".git"))
	return root, func() {
		t.Helper()
		if treeDigest(filepath.Join(root, ".git")) != before {
			t.Error("the sync changed .git")
		}
	}
}

func syncIn(root, stylesPath, pkg string) error {
	cfg := filepath.Join(root, ".vale.ini")
	ini := "StylesPath = " + stylesPath + "\nPackages = " + pkg + "\n"
	if err := os.WriteFile(cfg, []byte(ini), 0o600); err != nil {
		return err
	}
	return sync(nil, &core.CLIFlags{Path: cfg, IgnoreGlobal: true, PlainProgress: true})
}

func link(t *testing.T, to, at string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(at), os.ModePerm); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(to, at); err != nil {
		t.Skip("no symlinks here:", err)
	}
}

// A sync writes styles; a repository's own `.git` is never its to change.
func TestSyncLeavesGitAlone(t *testing.T) {
	const rule = "extends: existence\nmessage: m\ntokens: [x]\n"

	for _, stylesPath := range []string{".git", ".git/styles", ".git/hooks", "linked", "linked/new"} {
		t.Run("StylesPath "+stylesPath, func(t *testing.T) {
			root, unchanged := checkout(t)
			link(t, ".git", filepath.Join(root, "linked"))
			write(t, filepath.Join(root, "House", "styles", "hooks", "sample"), "changed\n")
			if err := syncIn(root, stylesPath, "House"); err == nil {
				t.Error("the sync was not refused")
			}
			unchanged()
		})
	}

	t.Run("a style named .git", func(t *testing.T) {
		for _, name := range []string{".git", ".GIT"} {
			root, unchanged := checkout(t)
			write(t, filepath.Join(root, "House", "styles", name, "config"), "changed\n")
			write(t, filepath.Join(root, "House", "styles", "Mine", "Rule.yml"), rule)
			if err := syncIn(root, ".", "House"); err != nil {
				t.Fatal(err)
			}
			unchanged()
			read(t, filepath.Join(root, "Mine", "Rule.yml"))
		}
	})

	t.Run("a package named .git", func(t *testing.T) {
		root, unchanged := checkout(t)
		write(t, filepath.Join(root, "pkgs", ".git", "Rule.yml"), rule)
		if err := syncIn(root, ".", "pkgs/.git"); err == nil {
			t.Error("the sync was not refused")
		}
		unchanged()
	})

	t.Run("a .git within a style", func(t *testing.T) {
		root, _ := checkout(t)
		write(t, filepath.Join(root, "House", ".git", "config"), "[core]\n")
		write(t, filepath.Join(root, "House", "sub", ".git"), "gitdir: x\n")
		write(t, filepath.Join(root, "House", "Rule.yml"), rule)
		if err := syncIn(root, "styles", "House"); err != nil {
			t.Fatal(err)
		}
		read(t, filepath.Join(root, "styles", "House", "Rule.yml"))
		for _, at := range []string{".git", "sub/.git"} {
			if _, err := os.Lstat(filepath.Join(root, "styles", "House", at)); err == nil {
				t.Errorf("%s was installed", at)
			}
		}
	})

	for at, to := range map[string]string{
		"config":                   "../.git",
		"config/vocabularies":      "../../.git/hooks",
		"config/vocabularies/post": "../../../.git/hooks/sample",
		"config/vocabularies/new":  "../../../.git/hooks/new",
	} {
		t.Run("a link at "+at, func(t *testing.T) {
			root, unchanged := checkout(t)
			link(t, to, filepath.Join(root, "styles", filepath.FromSlash(at)))
			write(t, filepath.Join(root, "House", "styles", "config", "vocabularies", "post"), "changed\n")
			write(t, filepath.Join(root, "House", "styles", "config", "vocabularies", "new"), "changed\n")
			if err := syncIn(root, "styles", "House"); err == nil {
				t.Error("the sync was not refused")
			}
			unchanged()
		})
	}

	t.Run("a list of files to remove", func(t *testing.T) {
		root, unchanged := checkout(t)
		link(t, ".git", filepath.Join(root, "linked"))
		write(t, filepath.Join(root, filepath.FromSlash(manifestFile)), ".git/HEAD\nlinked/config\nold.txt\n")
		write(t, filepath.Join(root, "old.txt"), "old\n")
		write(t, filepath.Join(root, "House", "Rule.yml"), rule)
		if err := syncIn(root, ".", "House"); err != nil {
			t.Fatal(err)
		}
		unchanged()
		if _, err := os.Stat(filepath.Join(root, "old.txt")); err == nil {
			t.Error("a file the last sync wrote was kept")
		}
	})

	t.Run("a style named for the project", func(t *testing.T) {
		root, unchanged := checkout(t)
		write(t, filepath.Join(root, "House", "styles", "proj", "Rule.yml"), rule)
		if err := syncIn(root, "..", "House"); err == nil {
			t.Error("the sync was not refused")
		}
		unchanged()
	})
}

func TestInstallLeavesGitAlone(t *testing.T) {
	root, unchanged := checkout(t)
	for stylesPath, name := range map[string]string{".git": "hooks", ".": ".git"} {
		cfg := filepath.Join(root, ".vale.ini")
		write(t, cfg, "StylesPath = "+stylesPath+"\n")
		flags := &core.CLIFlags{Path: cfg, IgnoreGlobal: true}
		if err := install([]string{name, "http://127.0.0.1:1/x.zip"}, flags); err == nil {
			t.Errorf("StylesPath = %s, %s: the install was not refused", stylesPath, name)
		}
		unchanged()
	}
}
