//go:build !vale_noexpr

package check

import (
	"fmt"
	"strings"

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

// filterError is err about the expression as the user wrote it, without
// the call Vale wraps it in.
func filterError(filter string, err error) error {
	msg, _, _ := strings.Cut(err.Error(), "\n")
	if at := strings.LastIndex(msg, " ("); at > 0 && strings.HasSuffix(msg, ")") {
		msg = msg[:at]
	}
	if strings.Contains(msg, `Bracket("}")`) {
		msg = "the expression is incomplete"
	}
	return core.NewUsageError("--filter", fmt.Errorf("'%s' isn't a valid filter: %s", strings.TrimSpace(filter), msg))
}
