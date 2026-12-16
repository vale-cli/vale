package core

import (
	"fmt"
	"strings"
	"testing"

	"github.com/vale-cli/vale/v3/internal/system"
)

func TestCheckExpr(t *testing.T) {
	for _, src := range []string{
		`.Path matches "docs/\\d{3}/{a}"`,
		`any(.Meta.tags, {# == "x"}) and all(.Meta.tags, {len(#) > 1})`,
		`any(.Meta.a, {any(#.b, {# == "}{{{"})})`,
		".Path matches `{{{{`",
	} {
		if err := CheckExpr(src); err != nil {
			t.Errorf("%s: %v", src, err)
		}
	}
	for _, src := range []string{
		`all(A, {all(A, {all(A, {true})})})`,
		strings.Repeat("(", 3000000),
	} {
		if err := CheckExpr(src); err == nil {
			t.Errorf("%.40s: not refused", src)
		}
	}
}

// A value that names another twice doubles at each step of the chain; the
// configuration is refused, not filled in.
func TestInterpolationHasALimit(t *testing.T) {
	var chain strings.Builder
	chain.WriteString("MinAlertLevel = %(k1)s\n")
	for i := 1; i < 27; i++ {
		fmt.Fprintf(&chain, "k%d = %%(k%d)s%%(k%d)s\n", i, i+1, i+1)
	}
	chain.WriteString("k27 = x\n")

	for _, src := range []string{chain.String(), "StylesPath = %(StylesPath)s%(StylesPath)s\n"} {
		_, err := LoadConfigFromStringFS(system.NewMemFS(), src)
		if err == nil || !strings.Contains(err.Error(), "fills in to more than") {
			t.Errorf("%.30q: got %v, want the value refused", src, err)
		}
	}
	if _, err := LoadConfigFromStringFS(system.NewMemFS(), "a = warning\nMinAlertLevel = %(a)s\n"); err != nil {
		t.Errorf("an ordinary reference: %v", err)
	}
}
