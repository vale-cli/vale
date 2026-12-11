package lint

import (
	"sort"

	"github.com/vale-cli/vale/v3/internal/check"
	"github.com/vale-cli/vale/v3/internal/core"
)

// An ActiveRule is a rule the configuration runs on a document.
type ActiveRule struct {
	Name string
	// Level is the level this document gives the rule.
	Level string
	check.Definition
}

// ActiveRules are the rules the configuration runs on the document named
// path, by name. Comments in a document's text are not considered.
func (l *Linter) ActiveRules(path string) ([]ActiveRule, error) {
	f, err := core.NewFileFromContent("", path, l.Manager.Config)
	if err != nil {
		return nil, err
	}
	out := []ActiveRule{}
	for name, chk := range l.Manager.Rules() {
		if rule, ok := l.configured(name, f, chk); ok {
			def := chk.Fields()
			out = append(out, ActiveRule{Name: rule, Level: f.Level(rule, def.Level), Definition: def})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}
