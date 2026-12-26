package main

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/vale-cli/vale/v3/internal/system"
)

// Git takes no path named `.git` into a repository, and a sync writes none:
// what is in there is the project's own.

var errInGit = errors.New("a sync doesn't write to a .git directory")

// realPath is path with its links followed, as far as it exists.
func realPath(path string) (string, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		return resolved, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if to, lerr := os.Readlink(path); lerr == nil {
		// A link to what isn't there yet, which a write would create.
		if !filepath.IsAbs(to) {
			to = filepath.Join(filepath.Dir(path), to)
		}
		return realPath(to)
	}
	parent := filepath.Dir(path)
	if parent == path {
		return path, nil
	}
	if parent, err = realPath(parent); err != nil {
		return "", err
	}
	return filepath.Join(parent, filepath.Base(path)), nil
}

// outsideGit returns an error when path is in a `.git` directory, by its
// name or by where its links lead.
func outsideGit(path string) error {
	resolved, err := realPath(path)
	if err != nil {
		return err
	}
	for dir := resolved; ; dir = filepath.Dir(dir) {
		if system.IsGitDir(filepath.Base(dir)) {
			return errInGit
		}
		if dir == filepath.Dir(dir) {
			return nil
		}
	}
}

// within reports whether path, with its links followed, is under root.
func within(root, path string) bool {
	root, rerr := realPath(root)
	path, perr := realPath(path)
	if rerr != nil || perr != nil {
		return false
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && filepath.IsLocal(rel)
}

// holds reports whether path is dir, or is somewhere under it.
func holds(dir, path string) bool {
	dir, derr := realPath(dir)
	path, perr := realPath(path)
	if derr != nil || perr != nil {
		return false
	}
	// Compared as files, since a name may differ from another in case alone.
	want, err := os.Stat(dir)
	if err != nil {
		return false
	}
	for {
		if info, serr := os.Stat(path); serr == nil && os.SameFile(want, info) {
			return true
		}
		if path == filepath.Dir(path) {
			return false
		}
		path = filepath.Dir(path)
	}
}
