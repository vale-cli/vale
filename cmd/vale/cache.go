package main

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/lint"
)

// openCache opens the results kept for this configuration: `--cache`.
//
// The results are named by a digest of everything they depend on but the
// linted file: this program, its flags, the VALE_* environment, each
// configuration file, and the name, size and modified time of every file
// under each styles folder and VALE_GRAMMARS_PATH.
func openCache(cfg *core.Config) *lint.ResultCache {
	parts := []string{fmt.Sprintf("%+v", *cfg.Flags)}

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
	roots := cfg.Paths
	if dir := os.Getenv("VALE_GRAMMARS_PATH"); dir != "" {
		roots = append(slices.Clone(roots), dir)
	}
	for _, root := range roots {
		var files []string
		//nolint:gosec // the configuration's own folders
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err == nil && !d.IsDir() {
				files = append(files, stamp(p))
			}
			return nil
		})
		sort.Strings(files)
		parts = append(parts, files...)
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
