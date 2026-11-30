package lint

import (
	"golang.org/x/net/html"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/docscheck"
)

// collectLinks lists f's links, images and anchors from tree, the parsed
// HTML its converter made.
func collectLinks(f *core.File, tree *html.Node) *core.LinkSet {
	return docscheck.CollectTree(tree, f.Lines, f.NormedExt)
}
