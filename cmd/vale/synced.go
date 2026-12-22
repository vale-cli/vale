package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/vale-cli/vale/v3/internal/core"
)

// packagesFile lists what `Packages` named at the last sync, one per line.
const packagesFile = ".vale-config/sync/packages"

func writePackages(stylesPath string, pkgs []string) error {
	path := filepath.Join(stylesPath, packagesFile)
	if err := os.MkdirAll(filepath.Dir(path), os.ModePerm); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(strings.Join(pkgs, "\n")+"\n"), 0o600)
}

// checkSynced is an error for each package the configuration names that
// `vale sync` hasn't installed.
func checkSynced(cfg *core.Config) error {
	rootINI, err := cfg.Root()
	if err != nil {
		return nil //nolint:nilerr // no project configuration names no packages
	}
	pkgs, err := core.GetPackages(rootINI)
	if err != nil {
		return err
	}

	var missing []error
	for _, pkg := range pkgs {
		if !isSynced(cfg.StylesPath(), pkg) {
			missing = append(missing, core.NewE201FromKey(cfg, "Packages",
				func(v string) bool { return v == pkg },
				fmt.Sprintf("The package '%s' isn't installed; run 'vale sync'.", pkg)))
		}
	}
	return core.Join(missing)
}

// isSynced reports whether the last sync installed pkg. A StylesPath with no
// record of one, as when it's committed, counts unless it holds no style and
// no package's configuration: a package can install under any name.
func isSynced(stylesPath, pkg string) bool {
	b, err := os.ReadFile(filepath.Join(stylesPath, packagesFile))
	if err == nil {
		return slices.Contains(strings.Split(strings.TrimSpace(string(b)), "\n"), pkg)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return true
	}

	// An older Vale's sync left its stamp and no list.
	if _, err = os.Stat(filepath.Join(stylesPath, stampFile)); err == nil {
		return true
	}
	found, _ := os.ReadDir(stylesPath)
	for _, entry := range found {
		if entry.IsDir() && entry.Name() != "config" && entry.Name() != core.PipeDir {
			return true
		}
	}
	configs, _ := filepath.Glob(filepath.Join(stylesPath, core.PipeDir, "*.ini"))
	return len(configs) > 0
}
