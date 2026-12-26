package main

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/pterm/pterm"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/system"
)

// syncWarn prints a warning from a sync that goes on.
var syncWarn = func(format string, a ...any) { pterm.Warning.Printfln(format, a...) }

// syncing holds the packages being installed right now, outermost first.
var syncing = map[string]bool{}

func initPath(cfg *core.Config) error {
	// The first entry is always the default `StylesPath`.
	stylesPath := cfg.StylesPath()
	if err := outsideGit(stylesPath); err != nil {
		return core.NewSyncError("sync", fmt.Errorf("StylesPath = '%s': %w", stylesPath, err))
	}

	if !system.IsDir(stylesPath) {
		if err := os.MkdirAll(stylesPath, os.ModePerm); err != nil {
			e := fmt.Errorf("unable to initialize StylesPath (value = '%s')", stylesPath)
			return core.NewSyncError("sync", e)
		}
	}

	// Remove any existing .vale-config directory.
	err := os.RemoveAll(filepath.Join(stylesPath, core.PipeDir))
	if err != nil {
		return core.NewSyncError("sync", err)
	}

	return nil
}

func readPkg(pkg, path string) error {
	_, err := syncPkg(pkg, path)
	return err
}

// fragments counts the configuration fragments a sync has written. A
// fragment is numbered as it is written, which is after the ones its own
// `Packages` brought: a package's settings follow its dependencies' and
// every earlier package's.
var fragments int

// resolvePkg reads a relative path in `Packages` against base, the
// directory of the configuration that names it. One found only against
// the working directory is still read from there.
func resolvePkg(pkg, base string) string {
	bare, want, err := splitDigest(pkg)
	if err != nil || base == "" || filepath.IsAbs(bare) || strings.Contains(bare, "://") {
		return pkg
	}
	at := filepath.Join(base, bare)
	if _, err = os.Stat(at); err != nil {
		return pkg
	}
	if want != "" {
		at += digestMark + want
	}
	return at
}

// pkgName is the name a package installs under: a directory's own name,
// or a file's or URL's without its extension.
func pkgName(pkg string) string {
	if system.IsDir(pkg) {
		return filepath.Base(filepath.Clean(pkg))
	}
	return system.FileNameWithoutExt(pkg)
}

// syncPkg installs one entry of `Packages` and returns the SHA-256 digest
// of its archive, "" for a directory.
func syncPkg(pkg, path string) (string, error) {
	pkg, want, err := splitDigest(pkg)
	if err != nil {
		return "", err
	}
	if system.IsDir(pkg) {
		pkg = filepath.Clean(pkg)
	}

	// A package being installed that turns up again in its own `Packages`,
	// directly or through another's, is already on its way in.
	key := pkg
	if _, serr := os.Stat(pkg); serr == nil {
		if abs, aerr := filepath.Abs(pkg); aerr == nil {
			key = abs
		}
	}
	if syncing[key] {
		return "", nil
	}
	if len(syncing) >= maxPkgDepth {
		return "", core.NewSyncError("sync", fmt.Errorf(
			"'%s': packages are nested more than %d deep", pkg, maxPkgDepth))
	}
	syncing[key] = true
	defer delete(syncing, key)

	if core.IsPhrase(pkg) && !system.IsDir(pkg) {
		entry, lerr := libraryEntry(pkg, path)
		if entry.URL != "" {
			if entry.Deprecated != nil && entry.Deprecated.By != "" {
				syncWarn("'%s' is deprecated: list '%s' under Packages in its place.",
					pkg, entry.Deprecated.By)
			}
			return download(pkg, entry.URL, path, want)
		}
		if !system.FileExists(pkg) {
			// Without the library a name can't be told from a typo, so the
			// failure to read it is the error.
			if lerr != nil {
				return "", core.NewSyncError("sync", fmt.Errorf(
					"could not look up '%s' in the package library: %w", pkg, lerr))
			}
			msg := fmt.Sprintf("'%s' is not in the package library, and no file or directory has that name", pkg)
			if near := nearestInLibrary(pkg, path); near != "" {
				msg += fmt.Sprintf("; did you mean '%s'?", near)
			}
			return "", core.NewSyncError("sync", errors.New(msg))
		}
	}
	return loadPkg(pkgName(pkg), pkg, path, want)
}

// maxPkgDepth is how far one package's `Packages` may lead into another's.
const maxPkgDepth = 10

// checkPkgName refuses a name that is a path. A package installs under its
// name, so `..` would put it beside the StylesPath, in place of what's there.
func checkPkgName(name string) error {
	if name == "" || name == "." || name == ".." || system.IsGitDir(name) || strings.ContainsAny(name, `/\`) {
		return core.NewSyncError("sync", fmt.Errorf("'%s' is not a package name", name))
	}
	return nil
}

func loadPkg(name, urlOrPath, styles, want string) (string, error) {
	if err := checkPkgName(name); err != nil {
		return "", err
	}
	if fileInfo, err := os.Stat(urlOrPath); err == nil {
		if fileInfo.IsDir() {
			if want != "" {
				return "", core.NewSyncError("sync", fmt.Errorf(
					"'%s' is a directory: only an archive can be pinned to a digest", urlOrPath))
			}
			return "", loadLocalPkg(name, urlOrPath, styles)
		}
		got, derr := fileDigest(urlOrPath)
		if derr != nil {
			return "", derr
		}
		if derr = checkDigest(urlOrPath, want, got); derr != nil {
			return got, derr
		}
		return got, loadLocalZipPkg(name, urlOrPath, styles)
	}
	return download(name, urlOrPath, styles, want)
}

func loadLocalPkg(name, pkgPath, styles string) error {
	return installPkg(filepath.Dir(filepath.Clean(pkgPath)), name, styles)
}

func loadLocalZipPkg(name, pkgPath, styles string) error {
	dir, err := os.MkdirTemp("", name)
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir) // installPkg copies out of it

	if err = system.Unarchive(pkgPath, dir); err != nil {
		return core.NewSyncError("sync", fmt.Errorf("'%s': %w", pkgPath, err))
	}

	return installPkg(dir, name, styles)
}

func download(name, url, styles, want string) (string, error) {
	dir, err := os.MkdirTemp("", name)
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(dir) // installPkg copies out of it

	if want == "" && unprotected(url) {
		syncWarn("'%s' is fetched over plain HTTP, where what arrives can't be checked: use https://, or pin it to a digest.", url)
	}

	got, err := fetchPinned(url, dir, want)
	if err != nil {
		if strings.Contains(err.Error(), "unsupported protocol scheme") {
			err = fmt.Errorf("'%s' is not a valid URL or the directory doesn't exist", url)
		}
		// A digest mismatch is already Vale's own error, and passes through.
		if !strings.Contains(err.Error(), url) {
			err = fmt.Errorf("'%s': %w", url, err)
		}
		return got, core.NewSyncError("download", err)
	}

	if want != "" {
		// A pinned archive is the one installed: another release would be
		// other bytes than the ones pinned.
		if meta := pkgMeta(dir, name); !supportsVale(meta.Vale) {
			return got, core.NewSyncError("sync", fmt.Errorf(
				"'%s' needs Vale %s; this is %s, and it's pinned to a digest, so no other release is installed",
				name, meta.Vale, version))
		}
		return got, installPkg(dir, name, styles)
	}

	// The release that landed may need a newer Vale than this one; see
	// pkgver.go for the one that gets installed instead.
	rel, err := supportedRelease(name, url, dir)
	if err != nil {
		return got, err
	}
	if rel != dir {
		defer os.RemoveAll(rel)
	}

	return got, installPkg(rel, name, styles)
}

// unprotected reports whether raw is an http:// URL of another machine.
func unprotected(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || !strings.EqualFold(u.Scheme, "http") {
		return false
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		return !ip.IsLoopback()
	}
	return !strings.EqualFold(host, "localhost")
}

// pkgRoot returns the entry in dir that holds the package named name: an
// exact match, one that differs only in case, or the archive's only
// top-level directory.
//
// A package is named after its URL, file, or library entry, none of which
// has to match the directory inside the archive. See #1181.
func pkgRoot(dir, name string) string {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return name
	}

	for _, entry := range entries {
		if entry.Name() == name {
			return name
		}
	}

	for _, entry := range entries {
		if strings.EqualFold(entry.Name(), name) {
			return entry.Name()
		}
	}

	if len(entries) == 1 && entries[0].IsDir() {
		return entries[0].Name()
	}

	return name
}

func installPkg(dir, name, styles string) error {
	name = pkgRoot(dir, name)
	if err := checkPkgName(name); err != nil {
		return err
	}

	root := filepath.Join(dir, name)
	path := filepath.Join(root, "styles")
	pipe := filepath.Join(styles, core.PipeDir)
	cfg := filepath.Join(root, ".vale.ini")

	if !system.IsDir(path) && !system.FileExists(cfg) {
		// A style may not take the name of a directory sync keeps.
		if name == "config" || name == core.PipeDir {
			return core.NewSyncError("sync", fmt.Errorf("'%s' is not a style's name", name))
		}
		installedStyles[name] = true
		claimStyle(name, name, root)
		return moveAsset(name, dir, styles) // style-only
	}

	// StylesPath
	if system.IsDir(path) {
		if entries, err := os.ReadDir(path); err == nil {
			for _, e := range entries {
				if e.IsDir() && e.Name() != "config" && !system.IsGitDir(e.Name()) {
					installedStyles[e.Name()] = true
					claimStyle(name, e.Name(), filepath.Join(path, e.Name()))
				}
			}
		}
		if err := moveDir(path, styles); err != nil {
			return err
		}
		// $StylesPath/config
		//
		// NOTE: We treat this directory differently than the rest of the
		// entries on the path: we merge its contents with the existing
		// $StylesPath/config directory.
		for _, dir := range core.ConfigDirs {
			loc1 := filepath.Join(path, dir)
			if system.IsDir(loc1) {
				loc2 := filepath.Join(styles, dir)
				// Merged file by file: two packages may add to one
				// vocabulary.
				if err := mergeTree(loc1, loc2, "", "", nil); err != nil {
					return err
				}
			}
		}
	}

	// .vale.ini
	if system.FileExists(cfg) {
		pkgs, err := core.GetPackages(cfg)
		if err != nil {
			return err
		}

		for _, pkg := range pkgs {
			if err = readPkg(resolvePkg(pkg, root), styles); err != nil {
				return err
			}
		}
		// Copy the package's .vale.ini into the pipeline directory under its
		// indexed name. We must not rename it in place: for a local directory
		// package, `root` is the user's actual source directory, so renaming
		// would clobber their original .vale.ini. See #991 (and #583).
		dst := filepath.Join(pipe, fmt.Sprintf("%d-%s.ini", fragments, name))
		fragments++
		if system.FileExists(dst) {
			if err = os.RemoveAll(dst); err != nil {
				return err
			}
		}
		if err = os.MkdirAll(pipe, os.ModePerm); err != nil {
			return err
		}
		if err = copyAsset(cfg, dst); err != nil {
			return err
		}
	}

	return nil
}

// A claim is the package a style came from in this sync, and a digest of
// the style's files.
type claim struct{ pkg, digest string }

// claims holds each style the running sync has installed.
var claims = map[string]claim{}

// claimStyle notes that pkg installs the style at dir, and warns when
// another package already installed a different style of that name: the
// later one replaces it.
func claimStyle(pkg, style, dir string) {
	digest := treeDigest(dir)
	if prior, ok := claims[style]; ok && prior.pkg != pkg && prior.digest != digest {
		syncWarn(
			"'%s' and '%s' each install a style named '%s', and they differ: the one from '%s' is installed.",
			prior.pkg, pkg, style, pkg)
	}
	claims[style] = claim{pkg: pkg, digest: digest}
}

// treeDigest is a digest of every file under dir, by path and content.
func treeDigest(dir string) string {
	h := sha256.New()
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil //nolint:nilerr // what can't be read is left out
		}
		rel, _ := filepath.Rel(dir, path)
		data, _ := os.ReadFile(path) //nolint:gosec // a file of the package being installed
		fmt.Fprintf(h, "%s\x00%d\x00", filepath.ToSlash(rel), len(data))
		h.Write(data)
		return nil
	})
	return hex.EncodeToString(h.Sum(nil))
}

func moveDir(oldPath, newPath string) error {
	files, err := os.ReadDir(oldPath)
	if err != nil {
		return err
	}

	for _, file := range files {
		// `config` is merged by the caller, and the pipeline is sync's own.
		// A style is a directory: a file beside the styles, a README or a
		// `.gitignore`, is the package's own and stays with it.
		if !file.IsDir() || file.Name() == "config" || file.Name() == core.PipeDir || system.IsGitDir(file.Name()) {
			continue
		}
		if err = moveAsset(file.Name(), oldPath, newPath); err != nil {
			return err
		}
	}

	return nil
}

func moveAsset(name, oldPath, newPath string) error {
	src := filepath.Join(oldPath, name)
	dst := filepath.Join(newPath, name)

	if system.FileExists(dst) || system.IsDir(dst) {
		if err := os.RemoveAll(dst); err != nil {
			return err
		}
	}

	err := os.MkdirAll(newPath, os.ModePerm)
	if err != nil {
		return err
	}

	return copyAsset(src, dst)
}

// copyAsset copies a file, or a directory and all it holds, to a place
// where nothing is yet.
func copyAsset(src, dst string) error {
	info, err := os.Stat(src)
	if err != nil {
		return err
	}
	if info.IsDir() {
		return os.CopyFS(dst, os.DirFS(src))
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, info.Mode().Perm()) //nolint:gosec // dst is under the StylesPath that sync writes to
}

// mergeTree copies every file under src to the same place under dst, over
// what is there and beside what else is. rel is where dst is under the
// StylesPath, and each file written is noted in written by that path. A
// `.git` in src, such as a package's own, is left out, and so is a file
// that a link would put outside root.
func mergeTree(src, dst, rel, root string, written map[string]bool) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		sub, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		to := filepath.Join(dst, sub)
		if path != src && system.IsGitDir(d.Name()) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if err = outsideGit(to); err != nil {
			return fmt.Errorf("'%s': %w", to, err)
		}
		if root != "" && !within(root, to) {
			return fmt.Errorf("'%s' is a link out of the StylesPath", to)
		}
		if d.IsDir() {
			return os.MkdirAll(to, os.ModePerm)
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() {
			return err // a link to a directory is not followed
		}
		data, err := os.ReadFile(path) //nolint:gosec // a file of the package being installed
		if err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Dir(to), os.ModePerm); err != nil {
			return err
		}
		if written != nil {
			written[filepath.ToSlash(filepath.Join(rel, sub))] = true
		}
		return os.WriteFile(to, data, info.Mode().Perm()) //nolint:gosec // to is under the StylesPath that sync writes to
	})
}

// applyStage installs what a sync staged into the StylesPath. A style
// replaces the one of its name; `config` and the fragments are merged in.
//
// project is the directory being synced, which no style may replace.
func applyStage(stage, styles, project string, written map[string]bool) error {
	entries, err := os.ReadDir(stage)
	if err != nil {
		return err
	}
	for _, e := range entries {
		name := e.Name()
		src, dst := filepath.Join(stage, name), filepath.Join(styles, name)
		switch {
		case name == core.PipeDir:
			err = mergeTree(src, dst, name, styles, written)
		case name == "config" || !e.IsDir():
			err = mergeTree(src, dst, name, styles, written)
		case holds(dst, project):
			err = fmt.Errorf("the style '%s' would replace '%s', which holds the project", name, dst)
		default:
			if err = os.RemoveAll(dst); err == nil {
				err = mergeTree(src, dst, name, styles, written)
			}
		}
		if err != nil {
			return core.NewSyncError("sync", err)
		}
	}
	return nil
}
