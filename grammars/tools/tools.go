//go:build tools

// The grammars are compiled from the C sources the go-tree-sitter bindings
// carry. This module pins those sources for build.sh to find, apart from
// Vale's own go.mod: Vale links none of them.
package tools

import (
	_ "github.com/jdkato/go-tree-sitter-julia/julia"
	_ "github.com/smacker/go-tree-sitter"
)
