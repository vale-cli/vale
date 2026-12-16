package mcp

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

// stylesRoot is what the project's StylesPath is called in memory.
const stylesRoot = "styles"

// maxCorpusFiles bounds how many documents one call reads.
const maxCorpusFiles = 2000

// docExts are the files a directory named as a corpus is read for.
var docExts = map[string]bool{
	".md": true, ".mdx": true, ".markdown": true, ".adoc": true, ".asciidoc": true,
	".rst": true, ".txt": true, ".html": true, ".org": true, ".myst": true, ".qmd": true,
}

// Server is a project on disk and the tools that read it: the directory it
// is started in and that project's StylesPath. Only Sync writes.
type Server struct {
	Version string

	// Sync runs `vale sync` for the project and returns what it printed.
	// It is the one tool that writes, and the one that uses the network.
	Sync func() (string, error)

	flags *core.CLIFlags
	root  string

	// The configuration, read once a call.
	cfg    *core.Config
	cfgErr error

	// The StylesPath as last read, kept while nothing in it has changed.
	stamp  string
	assets map[string]string
}

// NewServer is a server for the project in the working directory.
func NewServer(flags *core.CLIFlags, version string) (*Server, error) {
	root, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	if resolved, rerr := filepath.EvalSymlinks(root); rerr == nil {
		root = resolved
	}
	return &Server{Version: version, flags: flags, root: root}, nil
}

// config is the project's configuration, found as `vale` finds it.
func (s *Server) config() (*core.Config, error) {
	if s.cfg == nil && s.cfgErr == nil {
		// A copy: reading the configuration writes its sources back.
		flags := *s.flags
		cfg, err := core.ReadPipeline(&flags, false)
		if err != nil {
			s.cfgErr = fmt.Errorf("%s", cleanError(err))
		} else {
			s.cfg = cfg
		}
	}
	return s.cfg, s.cfgErr
}

// stylesPath is the project's StylesPath, or "" when it has none on disk.
func (s *Server) stylesPath() string {
	cfg, err := s.config()
	if err != nil {
		return ""
	}
	dir := cfg.StylesPath()
	if info, serr := os.Stat(dir); dir == "" || serr != nil || !info.IsDir() {
		return ""
	}
	if resolved, rerr := filepath.EvalSymlinks(dir); rerr == nil {
		dir = resolved
	}
	return dir
}

// refresh reads the StylesPath again if a file in it, or a configuration
// file, is newer than what is held.
func (s *Server) refresh() {
	dir := s.stylesPath()
	var b strings.Builder
	note := func(path string, info fs.FileInfo) {
		fmt.Fprintf(&b, "%s %d %d\n", path, info.Size(), info.ModTime().UnixNano())
	}
	if cfg, err := s.config(); err == nil {
		for _, f := range cfg.ConfigFiles {
			if info, serr := os.Stat(f); serr == nil {
				note(f, info)
			}
		}
	}
	var paths []string
	if dir != "" {
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return nil //nolint:nilerr // an unreadable entry is passed over
			}
			// The file a link leads to, and only a regular one.
			if info, ierr := os.Stat(path); ierr == nil && info.Mode().IsRegular() && info.Size() <= maxFileSize {
				note(path, info)
				paths = append(paths, path)
			}
			return nil
		})
	}
	if stamp := b.String(); stamp != s.stamp || s.assets == nil {
		s.stamp = stamp
		s.assets = map[string]string{}
		for _, path := range paths {
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				continue
			}
			if data, rerr := os.ReadFile(path); rerr == nil {
				s.assets[stylesRoot+"/"+filepath.ToSlash(rel)] = string(data)
			}
		}
	}
}

// project is the linter for the project's own configuration.
func (s *Server) project() (*lint.Linter, error) {
	cfg, err := s.config()
	if err != nil {
		return nil, err
	}
	if len(cfg.ConfigFiles) == 0 {
		return nil, fmt.Errorf("no .vale.ini found from %s: start `vale mcp` in the project, or pass --config", s.root)
	}
	linter, err := lint.NewLinter(cfg)
	if err != nil {
		return nil, fmt.Errorf("%s", cleanError(err))
	}
	return linter, nil
}

// resolve is a path the caller gave, as a file under the project or its
// StylesPath. Nothing else is read.
func (s *Server) resolve(path string) (string, error) {
	if strings.TrimSpace(path) == "" {
		return "", fmt.Errorf("an empty path")
	}
	full := path
	if !filepath.IsAbs(full) {
		full = filepath.Join(s.root, full)
	}
	full = filepath.Clean(full)
	if resolved, err := filepath.EvalSymlinks(full); err == nil {
		full = resolved
	}
	for _, dir := range []string{s.root, s.stylesPath()} {
		if dir == "" {
			continue
		}
		if rel, err := filepath.Rel(dir, full); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return full, nil
		}
	}
	return "", fmt.Errorf("%s is outside the project: this server reads the directory it was started in and its StylesPath", path)
}

// read is the contents of a file under the project.
func (s *Server) read(path string) (string, error) {
	full, err := s.resolve(path)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", fmt.Errorf("%s: no such file", path)
	}
	if info.IsDir() {
		return "", fmt.Errorf("%s is a directory", path)
	}
	if info.Size() > maxFileSize {
		return "", fmt.Errorf("%s is %.1fMB, over the %dMB per-file limit", path, float64(info.Size())/(1<<20), maxFileSize>>20)
	}
	data, err := os.ReadFile(full)
	return string(data), err
}

// rel is a path as the project writes it: from its root, with slashes.
func (s *Server) rel(full string) string {
	if r, err := filepath.Rel(s.root, full); err == nil && !strings.HasPrefix(r, "..") {
		return filepath.ToSlash(r)
	}
	return filepath.ToSlash(full)
}

// rule is the rule a call is about: its YAML given inline, or read from a
// file. A rule from the StylesPath is tested where it is, as `Style.Rule`,
// so what it imports from its own style resolves.
func (s *Server) rule(inline, path string) (string, error) {
	s.refresh()
	staged.assets, staged.style, staged.name = s.assets, "", ""
	switch {
	case strings.TrimSpace(inline) != "" && path != "":
		return "", fmt.Errorf("pass `rule` or `path`, not both")
	case strings.TrimSpace(inline) != "":
		return inline, nil
	case path == "":
		return "", fmt.Errorf("pass the rule's YAML as `rule`, or the file it is in as `path`")
	}
	src, err := s.read(path)
	if err != nil {
		return "", err
	}
	full, _ := s.resolve(path)
	if dir := s.stylesPath(); dir != "" {
		if rel, rerr := filepath.Rel(dir, full); rerr == nil && !strings.HasPrefix(rel, "..") {
			parts := strings.Split(filepath.ToSlash(rel), "/")
			if len(parts) == 2 {
				staged.style = parts[0]
				staged.name = strings.TrimSuffix(strings.TrimSuffix(parts[1], ".yml"), ".yaml")
			}
		}
	}
	return src, nil
}

// corpus reads the documents a call names: files, directories (read for
// the formats Vale lints as prose) and globs, by their path in the project.
func (s *Server) corpus(names []string) (map[string]string, error) {
	out := map[string]string{}
	add := func(full string) error {
		if len(out) >= maxCorpusFiles {
			return fmt.Errorf("more than %d documents: name fewer", maxCorpusFiles)
		}
		// A link is read only where naming its file would be.
		full, err := s.resolve(full)
		if err != nil {
			return nil //nolint:nilerr // a file outside the project is passed over
		}
		info, err := os.Stat(full)
		if err != nil || !info.Mode().IsRegular() || info.Size() > maxFileSize {
			return nil //nolint:nilerr // a file that can't be read is passed over
		}
		data, err := os.ReadFile(full)
		if err == nil {
			out[s.rel(full)] = string(data)
		}
		return nil
	}
	for _, name := range names {
		matches := []string{name}
		if strings.ContainsAny(name, "*?[") {
			pattern := name
			if !filepath.IsLocal(pattern) {
				return nil, fmt.Errorf("%s: a pattern is matched inside the project", name)
			}
			pattern = filepath.Join(s.root, pattern)
			found, err := filepath.Glob(pattern)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			matches = found
		}
		sort.Strings(matches)
		for _, m := range matches {
			full, err := s.resolve(m)
			if err != nil {
				return nil, err
			}
			info, err := os.Stat(full)
			if err != nil {
				return nil, fmt.Errorf("%s: no such file or directory", name)
			}
			if !info.IsDir() {
				if err = add(full); err != nil {
					return nil, err
				}
				continue
			}
			err = filepath.WalkDir(full, func(path string, d fs.DirEntry, werr error) error {
				if werr != nil {
					return nil //nolint:nilerr // an unreadable entry is passed over
				}
				if d.IsDir() {
					if base := d.Name(); path != full && (strings.HasPrefix(base, ".") || base == "node_modules") {
						return filepath.SkipDir
					}
					return nil
				}
				if docExts[strings.ToLower(filepath.Ext(path))] {
					return add(path)
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("no documents found in %s", listPhrase(names))
	}
	return out, nil
}

// style is the files of one style on the StylesPath, by their path in
// memory.
func (s *Server) style(name string) (map[string]string, error) {
	s.refresh()
	staged.assets, staged.style, staged.name = s.assets, "", ""
	if s.stylesPath() == "" {
		return nil, fmt.Errorf("the project has no StylesPath on disk")
	}
	var names []string
	seen := map[string]bool{}
	files := map[string]string{}
	for path, src := range s.assets {
		parts := strings.Split(path, "/")
		// The project's vocabularies go with any style: they say which
		// unknown words are meant.
		if strings.HasSuffix(path, "/accept.txt") && strings.Contains(path, "/vocabularies/") {
			files[path] = src
			continue
		}
		if len(parts) < 3 || parts[1] == "config" || strings.HasPrefix(parts[1], ".") {
			continue
		}
		if !seen[parts[1]] {
			seen[parts[1]] = true
			names = append(names, parts[1])
		}
		if parts[1] == name {
			files[path] = src
		}
	}
	if len(ruleFiles(files)) == 0 {
		sort.Strings(names)
		return nil, fmt.Errorf("no style named %q on the StylesPath; it has %s", name, listPhrase(names))
	}
	return files, nil
}

// shared returns the scripts and output templates under the StylesPath's
// config directory, which belong to every style.
func (s *Server) shared() map[string]string {
	out := map[string]string{}
	for path, src := range s.assets {
		if strings.HasPrefix(path, stylesRoot+"/config/scripts/") || strings.HasPrefix(path, stylesRoot+"/config/templates/") {
			out[path] = src
		}
	}
	return out
}
