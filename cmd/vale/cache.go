package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/lint"
)

// openCache opens the results kept for this configuration: `--cache`.
//
// The results are named by a digest of everything they depend on but the
// linted file: this program, the flags that decide what is found, the
// VALE_* environment, each configuration file, and every file under each
// styles folder and VALE_GRAMMARS_PATH.
//
// A styles folder's files are named by what they hold and not by when
// they were written, so a fresh checkout, or `vale sync` fetching what it
// fetched before, keeps the results: it is what lets a CI job restore
// them. How the alerts are printed is no part of it.
func openCache(cfg *core.Config) *lint.ResultCache {
	flags := *cfg.Flags
	flags.Output, flags.NoExit, flags.NoColor, flags.PlainProgress = "", false, false, false
	flags.Relative, flags.Sorted, flags.Wrap = false, false, false
	parts := []string{fmt.Sprintf("%+v", flags)}

	if exe, err := os.Executable(); err == nil {
		parts = append(parts, stamp(exe))
	}
	for _, env := range os.Environ() {
		if strings.HasPrefix(env, "VALE_") && !strings.HasPrefix(env, "VALE_CACHE_DIR=") &&
			!strings.HasPrefix(env, "VALE_CPUPROFILE=") && !strings.HasPrefix(env, "VALE_MEMPROFILE=") {
			parts = append(parts, env)
		}
	}
	for _, name := range cfg.ConfigFiles {
		if text, err := os.ReadFile(name); err == nil {
			parts = append(parts, name, string(text))
		}
	}
	for _, root := range cfg.Paths {
		parts = append(parts, tree(root, held)...)
	}
	// Grammars are large and built, not written: by their stamps.
	if dir := os.Getenv("VALE_GRAMMARS_PATH"); dir != "" {
		parts = append(parts, tree(dir, stamp)...)
	}

	dir := os.Getenv("VALE_CACHE_DIR")
	if dir == "" {
		base, err := os.UserCacheDir()
		if err != nil {
			return nil
		}
		dir = filepath.Join(base, "vale")
	}
	return lint.OpenCache(dir, lint.Digest(parts...))
}

// stamp is a file's name, size and the time it was written.
func stamp(path string) string {
	info, err := os.Stat(path)
	if err != nil {
		return path
	}
	return fmt.Sprintf("%s %d %d", path, info.Size(), info.ModTime().UnixNano())
}

// held is a file's name and a digest of what it holds.
func held(path string) string {
	text, err := os.ReadFile(path)
	if err != nil {
		return path
	}
	return path + " " + lint.Digest(string(text))
}

// tree names every file under root, in order, each as name gives it.
func tree(root string, name func(string) string) []string {
	var files []string
	//nolint:gosec // the configuration's own folders
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			files = append(files, name(p))
		}
		return nil
	})
	sort.Strings(files)
	return files
}
