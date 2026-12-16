//go:build !vale_noexpr

package check

import (
	"github.com/expr-lang/expr"

	"github.com/vale-cli/vale/v3/internal/core"
)

// runFilter evaluates a compiled `--filter` expression over the rules.
func runFilter(code string, env FilterEnv) ([]any, error) {
	if err := core.CheckExpr(code); err != nil {
		return nil, err
	}
	program, err := expr.Compile(code, expr.Env(env))
	if err != nil {
		return nil, err
	}
	output, err := expr.Run(program, env)
	if err != nil {
		return nil, err
	}
	return output.([]any), nil
}
