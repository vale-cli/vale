package main

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/system"
)

// stampFile records what the last sync installed, so `vale sync --if-needed`
// can skip one that would install the same thing.
const stampFile = core.SyncFile

// installedStyles collects the styles the running sync installs, for the
// stamp: a rule from one of them that won't compile is skipped, not fatal.
var installedStyles = map[string]bool{}

// syncStamp identifies a sync by what it would install and the Vale doing it,
// since a different Vale can pick a different release of the same package.
//
// base is the directory the packages' relative paths are read against. A
// local package is identified by its files too, so an edit to one is a
// reason to sync.
func syncStamp(cfg *core.Config, pkgs []string, base string) string {
	grammars, _ := grammarsToSync(cfg)

	var local []string
	for _, pkg := range pkgs {
		if bare, _, err := splitDigest(resolvePkg(pkg, base)); err == nil {
			local = append(local, localFiles(bare)...)
		}
	}

	h := sha256.New()
	for _, part := range [][]string{{version}, pkgs, cfg.Languages(), grammars, local} {
		h.Write([]byte(strings.Join(part, "\n")))
		h.Write([]byte{0})
	}
	return hex.EncodeToString(h.Sum(nil))
}

func stampMatches(stylesPath, stamp string) bool {
	b, err := os.ReadFile(filepath.Join(stylesPath, stampFile))
	if err != nil {
		return false
	}
	first, rest, _ := strings.Cut(string(b), "\n")
	if strings.TrimSpace(first) != stamp {
		return false
	}
	// A style the last sync installed and that is gone is one to sync.
	for _, name := range strings.Fields(rest) {
		if filepath.IsLocal(name) && !system.IsDir(filepath.Join(stylesPath, name)) {
			return false
		}
	}
	// So is a file it wrote, a package's settings among them.
	for name := range readManifest(stylesPath) {
		if !system.FileExists(filepath.Join(stylesPath, filepath.FromSlash(name))) {
			return false
		}
	}
	return true
}

// localFiles lists a local package's files, each with its size and the
// time it changed. A URL or a library name has none.
func localFiles(pkg string) []string {
	var out []string
	_ = filepath.WalkDir(pkg, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil //nolint:nilerr // what can't be read is left out
		}
		if info, ierr := d.Info(); ierr == nil {
			out = append(out, fmt.Sprintf("%s %d %d", path, info.Size(), info.ModTime().UnixNano()))
		}
		return nil
	})
	return out
}

// manifestFile lists every file the last sync wrote, one path per line,
// so that the next can remove what it no longer installs.
const manifestFile = ".vale-config/sync/files"

func readManifest(stylesPath string) map[string]bool {
	files := map[string]bool{}
	b, err := os.ReadFile(filepath.Join(stylesPath, manifestFile))
	if err != nil {
		return files
	}
	for _, line := range strings.Split(string(b), "\n") {
		if line = strings.TrimSpace(line); line != "" && filepath.IsLocal(line) {
			files[line] = true
		}
	}
	return files
}

func writeManifest(stylesPath string, files map[string]bool) error {
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)

	path := filepath.Join(stylesPath, manifestFile)
	if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strings.Join(names, "\n")+"\n"), 0o600)
}

// prune removes the files the last sync wrote and this one did not, and
// the directories that leaves empty. A file sync never wrote is not in
// either list, and stays.
func prune(stylesPath string, before, now map[string]bool) {
	for name := range before {
		if now[name] {
			continue
		}
		path := filepath.Join(stylesPath, filepath.FromSlash(name))
		if !within(stylesPath, filepath.Dir(path)) || outsideGit(filepath.Dir(path)) != nil ||
			system.IsGitDir(filepath.Base(path)) || os.Remove(path) != nil {
			continue
		}
		for dir := filepath.Dir(path); dir != stylesPath && len(dir) > len(stylesPath); dir = filepath.Dir(dir) {
			if os.Remove(dir) != nil {
				break // not empty
			}
		}
	}
}

func writeStamp(stylesPath, stamp string) error {
	names := make([]string, 0, len(installedStyles))
	for name := range installedStyles {
		names = append(names, name)
	}
	sort.Strings(names)

	body := strings.Join(append([]string{stamp}, names...), "\n") + "\n"
	path := filepath.Join(stylesPath, stampFile)
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, os.ModePerm); err != nil {
		return err
	}
	// Ignored by its own .gitignore, as tool caches are, so the record never
	// shows up as a change in a project that tracks part of its StylesPath.
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte("*\n"), 0o600); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(body), 0o600)
}
