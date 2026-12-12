package check

import (
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/vale-cli/tengo/v2"

	"github.com/vale-cli/vale/v3/internal/core"
)

// styleModules is what a script may import: Tengo's modules and `vale`,
// and a file of its own style's, by its place under the styles path.
// `import("House/lib/lists")` is `<StylesPath>/House/lib/lists.tengo`.
// One under `config/scripts` belongs to no style, and any rule imports it.
//
// A module is another script: it has the same modules and none of the
// rule's variables, so a function takes what it reads as arguments. One
// imported at the top of a rule is set up once and kept from block to
// block, and one of data alone is shared by every rule and cannot be
// written to.
type styleModules struct {
	builtin *tengo.ModuleMap
	cfg     *core.Config
	// root and style are the styles path the rule is under and the style
	// it belongs to there.
	root, style string
	// onPath is whether the rule is under a styles path.
	onPath bool
	// err is why the last import was refused.
	err error
}

// newStyleModules returns the modules for the rule at rulePath.
func newStyleModules(cfg *core.Config, rulePath string) *styleModules {
	m := &styleModules{builtin: moduleMap(scriptModules...), cfg: cfg}
	if cfg == nil || rulePath == "" {
		return m
	}
	for _, root := range cfg.SearchPaths() {
		rel, err := filepath.Rel(root, rulePath)
		if root == "" || err != nil || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		if style, _, nested := strings.Cut(filepath.ToSlash(rel), "/"); nested {
			m.root, m.style, m.onPath = root, style, true
			return m
		}
	}
	// A rule read from outside the styles path: its folder is its style.
	dir := filepath.Dir(rulePath)
	m.root, m.style = filepath.Dir(dir), filepath.Base(dir)
	return m
}

// ScriptResult runs src as a rule beside path would, with that style's
// imports, and returns its `result` as text: a string as it is, a list or
// a map as JSON. It is how a style's module is tested.
func ScriptResult(cfg *core.Config, path, src string) (string, error) {
	modules := newStyleModules(cfg, path)
	for _, m := range reStyleImport.FindAllStringSubmatch(src, -1) {
		if modules.onPath || m[1] == core.ConfigDir {
			continue
		}
		// Off the styles path, the style is the folder above by its name.
		for dir := filepath.Dir(path); dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
			if filepath.Base(dir) == m[1] {
				modules.root, modules.style = filepath.Dir(dir), m[1]
				break
			}
		}
		break
	}
	p, err := compileProgramFrom([]byte(src), modules, nil)
	if err != nil {
		if modules.err != nil {
			return "", modules.err
		}
		return "", err
	}
	if !p.has("result") {
		return "", errors.New("the script sets no `result`")
	}
	out, err := p.run(tengoTimeout, nil, "result")
	if err != nil {
		return "", err
	}
	switch v := out[0].(type) {
	case string:
		return v, nil
	case nil:
		return "undefined", nil
	case int64, float64, bool:
		return fmt.Sprint(v), nil
	}
	text, err := json.Marshal(out[0])
	return string(text), err
}

// reStyleImport is an import of a style's module, with the style's name.
var reStyleImport = regexp.MustCompile(`import\("([^"/]+)/`)

// Get implements tengo.ModuleGetter.
func (m *styleModules) Get(name string) tengo.Importable {
	if mod := m.builtin.Get(name); mod != nil {
		return mod
	}
	file, err := m.locate(name)
	if err != nil {
		m.err = err
		return nil
	}
	if m.cfg == nil {
		return nil
	}
	mod := m.module(name, file)
	if mod.err != nil {
		m.err = mod.err
		return nil
	}
	if mod.data != nil {
		return mod
	}
	return &tengo.SourceModule{Src: mod.src}
}

// sharedModules is where the modules of no one style are named from.
var sharedModules = filepath.ToSlash(core.ScriptDir) + "/"

// locate returns the file a module is, or why it is not to be had.
func (m *styleModules) locate(name string) (string, error) {
	clean := path.Clean(name)
	named := clean == name && !path.IsAbs(name) && !strings.HasPrefix(clean, "..") && !strings.ContainsAny(name, `\:`)
	if rest, shared := strings.CutPrefix(clean, sharedModules); shared && named && m.cfg != nil {
		file := core.FindConfigAsset(m.cfg, filepath.FromSlash(rest)+".tengo", core.ScriptDir)
		if file == "" {
			return "", fmt.Errorf("import '%s': no '%s.tengo' in '%s'", name, rest, core.ScriptDir)
		}
		return file, nil
	}
	if m.style == "" {
		return "", fmt.Errorf("module '%s' not found", name)
	}
	if !named {
		return "", fmt.Errorf("import '%s': a module is named by its place under the styles path", name)
	}
	if style, _, _ := strings.Cut(clean, "/"); style != m.style {
		return "", fmt.Errorf("import '%s': a rule in '%s' imports from '%s' only", name, m.style, m.style)
	}

	file, err := m.resolve(filepath.FromSlash(clean) + ".tengo")
	if err != nil {
		return "", fmt.Errorf("import '%s': %w", name, err)
	}
	if !m.cfg.FS.Exists(file) {
		return "", fmt.Errorf("import '%s': no '%s' in '%s'", name, clean+".tengo", m.root)
	}
	return file, nil
}

// module is the style's module in file, as it is now: one a config has
// outlived is read again.
func (m *styleModules) module(name, file string) *styleModule {
	key := "module:" + file
	if info, err := m.cfg.FS.Stat(file); err == nil {
		key = fmt.Sprintf("%s:%d:%d", key, info.Size(), info.ModTime().UnixNano())
	}
	mod, _ := m.cfg.Cached(key, func() any { return &styleModule{} }).(*styleModule)
	mod.once.Do(func() { mod.load(m, name, file) })
	return mod
}

// resolve follows any link on the way to rel, under the styles path, and
// refuses one that leads out of it.
func (m *styleModules) resolve(rel string) (string, error) {
	const maxLinks = 16
	for links := 0; ; {
		parts := strings.Split(rel, string(filepath.Separator))
		followed := false
		for i := range parts {
			at := filepath.Join(parts[:i+1]...)
			target, err := m.cfg.FS.Readlink(filepath.Join(m.root, at))
			if err != nil {
				continue // not a link
			}
			if links++; links > maxLinks {
				return "", fmt.Errorf("too many links")
			}
			if filepath.IsAbs(target) {
				if target, err = filepath.Rel(m.root, target); err != nil {
					return "", fmt.Errorf("it links out of the styles path")
				}
			} else {
				target = filepath.Join(filepath.Dir(at), target)
			}
			rel = filepath.Join(append([]string{target}, parts[i+1:]...)...)
			if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
				return "", fmt.Errorf("it links out of the styles path")
			}
			followed = true
			break
		}
		if !followed {
			return filepath.Join(m.root, rel), nil
		}
	}
}
