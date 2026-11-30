package check

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/d5/tengo/v2"
	"github.com/d5/tengo/v2/parser"
	"github.com/d5/tengo/v2/stdlib"

	"github.com/vale-cli/vale/v3/internal/core"
	"github.com/vale-cli/vale/v3/internal/nlp"
	rx "github.com/vale-cli/vale/v3/internal/regex"
)

var boilerplate = `math := import("math"); __res__ := (%s)`
var variables = []string{
	"pre", "list", "blockquote", "heading_h1", "heading_h2", "heading_h3",
	"heading_h4", "heading_h5", "heading_h6"}
var headings = regexp.MustCompile(`heading\.(h[1-6])`)

// Metric implements arbitrary, readability-like formulas.
type Metric struct {
	Definition `mapstructure:",squash"`
	// `metric` (`string`): the formula to be dynamically evaluated.
	//
	// Variables: # of words, # of sentences, etc.
	Formula   string
	Condition string
	// Max and Min bound the formula's result, as they bound a count in
	// `occurrence`: the rule reports a result over `max` or under `min`.
	// With a `condition` too, both must hold.
	Max *float64
	Min *float64
	// Exceptions are patterns for the lines a count taken per line passes
	// over: a row that holds a link, which nobody can break.
	Exceptions []string

	path string
	// layout is a formula that reads only how a block is laid out.
	layout bool
	// exceptRe matches a line Exceptions names.
	exceptRe *rx.Regexp
}

// NewMetric creates a new `metric`-based rule.
func NewMetric(_ *core.Config, generic baseCheck, path string) (Metric, error) {
	rule := Metric{}

	err := decodeRule(generic, &rule)
	if err != nil {
		return rule, readStructureError(err, path)
	}

	rule.path = path
	rule.Definition.Scope = measuredScope(rule.Definition.Scope)
	rule.Formula = headings.ReplaceAllString(rule.Formula, "heading_$1")

	rule.layout = layoutOnly(rule.Formula, rule.Condition)
	if rule.layout {
		// A count is a decimal, and the script holds a whole number and a
		// decimal unequal: `last == 0` is written as it reads.
		rule.Formula, rule.Condition = decimals(rule.Formula), decimals(rule.Condition)
	}
	if rule.Condition == "" && rule.Max == nil && rule.Min == nil && !reTest.MatchString(rule.Formula) {
		return rule, core.NewE201FromTarget(
			"a 'metric' needs a 'condition', a 'max' or a 'min', or a 'formula' that is a test, such as 'lines > 10'",
			"formula", path)
	}
	if len(rule.Exceptions) > 0 {
		re, cerr := rx.Compile("(?:" + strings.Join(rule.Exceptions, ")|(?:") + ")")
		if cerr != nil {
			return rule, patternError(cerr, path, rule.Exceptions...)
		}
		rule.exceptRe = re
	}
	return rule, nil
}

// measuredScope is the scope a measuring rule runs on.
//
// Unset, it measures the document. So does `text`: the document's prose is
// what the summary holds, and `text` was what an unset scope used to compile
// to, so a rule that declared it keeps measuring what it always measured.
// Any other scope measures the blocks it names.
func measuredScope(declared []string) []string {
	if len(declared) == 0 || (len(declared) == 1 && declared[0] == "text") {
		return []string{"summary"}
	}
	return declared
}

// Run calculates the readability level of the given text.
func (o Metric) Run(blk nlp.Block, _ *core.File, _ *core.Config) ([]core.Alert, error) {
	alerts := []core.Alert{}

	// A formula is compiled and run as a Tengo program, so it needs the same
	// deadline a script rule gets; see tengoTimeout. Both evalMath calls share
	// it, which bounds the rule as a whole rather than each half of it.
	ctx, cancel := context.WithTimeout(context.Background(), tengoTimeout)
	defer cancel()

	_, laidOut := blk.Metrics["lines"]
	if laidOut && o.layout {
		// A count and a comparison, which is nearly every layout rule, is
		// answered from the block's counts as they are.
		if found, done := o.runLayout(blk); done {
			return found, nil
		}
	}

	var parameters map[string]interface{}
	if laidOut && o.layout {
		// A rule about how a block is laid out reads none of its prose.
		parameters = make(map[string]interface{}, len(blk.Metrics)+len(variables)+2)
		for k, v := range blk.Metrics {
			parameters[k] = float64(v)
		}
	} else {
		parameters = core.BlockMetrics(blk.Summarize(), blk.Metrics)
		if len(parameters) == 0 && laidOut {
			for k, v := range blk.Metrics {
				parameters[k] = float64(v)
			}
		}
	}
	if len(parameters) == 0 {
		// empty file.
		return alerts, nil
	}

	for _, k := range variables {
		if _, ok := parameters[k]; !ok {
			// If a variable wasn't found in the given file, we set its value
			// to 0.0.
			parameters[k] = 0.0
		}
	}

	// The actual result of our formula.
	//
	// We need this to allow showing the result in a rule's message.
	res, err := evalMath(ctx, o.Formula, parameters)
	if err != nil {
		return alerts, ruleError(
			o.Name, "formula", o.path, err, errors.Is(ctx.Err(), context.DeadlineExceeded))
	}

	if held, isTest := res.(bool); isTest && o.isTest() {
		// The formula is the test.
		if held {
			alerts = append(alerts, o.alert(blk, res))
		}
		return alerts, nil
	}

	bounded := o.Max != nil || o.Min != nil
	if bounded {
		v, isNum := number(res)
		if !isNum || !(o.Max != nil && v > *o.Max || o.Min != nil && v < *o.Min) {
			return alerts, nil
		}
	}

	if o.Condition != "" {
		// The binary result of our formula. The condition reads as a
		// comparison against the result -- `> 9` -- and the result is also
		// `result`, so a condition can bound it from both sides, or weigh it
		// against another count, without repeating the formula:
		// `>= 10 && result < 14`.
		parameters["result"] = res
		// The value goes in under a name: written into the text, no two
		// blocks' conditions are the same expression, and each is compiled.
		shown := fmt.Sprintf("%f", res)
		value, perr := strconv.ParseFloat(shown, 64)
		eqb := "__value__ " + o.Condition
		switch {
		case bounded:
			// The bounds say what the result is held to; the condition is
			// then a whole one of its own: `first == 0.0`.
			eqb = o.Condition
		case perr != nil:
			eqb = shown + " " + o.Condition
		default:
			parameters["__value__"] = value
		}

		match, merr := evalMath(ctx, eqb, parameters)
		if merr != nil {
			return alerts, ruleError(
				o.Name, "condition", o.path, merr, errors.Is(ctx.Err(), context.DeadlineExceeded))
		}
		if held, isBool := match.(bool); !isBool || !held {
			return alerts, nil
		}
	}

	alerts = append(alerts, o.alert(blk, res))

	return alerts, nil
}

// runLayout answers a rule whose formula and condition plainMath can read
// from a block's layout counts, and reports whether it could.
func (o Metric) runLayout(blk nlp.Block) ([]core.Alert, bool) {
	if found, done := o.runLines(blk); done {
		return found, true
	}
	value := func(name string) (float64, bool) {
		if n, ok := blk.Metrics[name]; ok {
			return float64(n), true
		}
		// A count the block doesn't have is none of them.
		return 0, slices.Contains(variables, name)
	}
	got, ok := plainMathOf(strings.TrimSpace(o.Formula), value)
	if held, isTest := got.(bool); ok && isTest && o.isTest() {
		if !held {
			return []core.Alert{}, true
		}
		return []core.Alert{o.alert(blk, held)}, true
	}
	res, isNum := got.(float64)
	if !ok || !isNum {
		return nil, false
	}

	bounded := o.Max != nil || o.Min != nil
	if bounded && !(o.Max != nil && res > *o.Max || o.Min != nil && res < *o.Min) {
		return []core.Alert{}, true
	}
	if o.Condition != "" {
		expr := o.Condition
		if !bounded {
			expr = "__value__ " + expr
		}
		shown, perr := strconv.ParseFloat(fmt.Sprintf("%f", res), 64)
		if perr != nil {
			return nil, false
		}
		held, plain := plainMathOf(strings.TrimSpace(expr), func(name string) (float64, bool) {
			switch name {
			case "__value__":
				return shown, true
			case "result":
				return res, true
			}
			return value(name)
		})
		match, isBool := held.(bool)
		if !plain || !isBool {
			return nil, false
		}
		if !match {
			return []core.Alert{}, true
		}
	}
	return []core.Alert{o.alert(blk, res)}, true
}

// lineCounts are the counts taken on one line of a block: how wide it is,
// and how far along it its last word starts.
var lineCounts = map[string]func(line string) int{
	"width": utf8.RuneCountInString,
	"wrap": func(line string) int {
		sp := strings.LastIndexAny(line, " \t")
		if sp < 0 {
			return 0
		}
		if sp == len(line)-1 {
			// No word follows the last space: the line is as long as it is.
			return utf8.RuneCountInString(line)
		}
		return utf8.RuneCountInString(line[:sp]) + 2
	},
}

// runLines answers a rule that bounds a count taken on one line, and has
// no condition: every line of the block out of bounds is reported, not
// the block once.
func (o Metric) runLines(blk nlp.Block) ([]core.Alert, bool) {
	count, perLine := lineCounts[strings.TrimSpace(o.Formula)]
	if !perLine || o.Condition != "" || (o.Max == nil && o.Min == nil) || blk.Offset < 0 {
		return nil, false
	}
	alerts := []core.Alert{}
	at := 0
	for _, line := range strings.SplitAfter(blk.Text, "\n") {
		text := strings.TrimRight(line, "\r\n")
		v := float64(count(text))
		if (o.Max != nil && v > *o.Max || o.Min != nil && v < *o.Min) &&
			(o.exceptRe == nil || !o.exceptRe.MatchStringStd(text)) {
			a := core.Alert{Check: o.Name, Severity: o.Level, Link: o.Link}
			a.Message, a.Description = formatMessages(o.Message, o.Description, fmt.Sprintf("%.2f", v))
			a.Span = []int{at, at + 1}
			anchor(&a, blk)
			alerts = append(alerts, a)
		}
		at += utf8.RuneCountInString(line)
	}
	return alerts, true
}

// isTest reports whether the rule's formula is all there is to it: with no
// condition and no bounds, a formula that holds is what is reported.
func (o Metric) isTest() bool {
	return o.Condition == "" && o.Max == nil && o.Min == nil
}

// reTest is a comparison in a formula.
var reTest = regexp.MustCompile(`[<>]|[=!]=`)

// decimals writes each whole number in an expression as a decimal.
func decimals(expr string) string {
	var b strings.Builder
	for i := 0; i < len(expr); {
		c := expr[i]
		if c < '0' || c > '9' || (i > 0 && isNameByte(expr[i-1])) {
			b.WriteByte(c)
			i++
			continue
		}
		j := i
		for j < len(expr) && (expr[j] >= '0' && expr[j] <= '9' || expr[j] == '.') {
			j++
		}
		b.WriteString(expr[i:j])
		if !strings.Contains(expr[i:j], ".") && (j == len(expr) || !isNameByte(expr[j])) {
			b.WriteString(".0")
		}
		i = j
	}
	return b.String()
}

func isNameByte(c byte) bool {
	return c == '_' || c == '.' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z'
}

// alert is the rule's report of res on blk.
func (o Metric) alert(blk nlp.Block, res interface{}) core.Alert {
	a := core.Alert{Check: o.Name, Severity: o.Level, Span: []int{1, 1},
		Link: o.Link}
	shown := fmt.Sprintf("%.2f", res)
	if _, isTest := res.(bool); isTest {
		shown = fmt.Sprint(res)
	}
	a.Message, a.Description = formatMessages(o.Message, o.Description, shown)
	// A count taken on one line of the block is reported on that line:
	// the widest line, not the first of the paragraph it is in.
	if at, placed := blk.Metrics[reIdent.FindString(o.Formula)+"_line"]; placed && blk.Offset >= 0 {
		if from, inBlock := lineStart(blk.Text, at-blk.Metrics["line"]); inBlock {
			a.Span = []int{from, from + 1}
			anchor(&a, blk)
		}
	}
	return a
}

// number is a formula's result as a number.
func number(v interface{}) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int64:
		return float64(n), true
	case int:
		return float64(n), true
	}
	return 0, false
}

// lineStart is where line n of text (from 0) begins, in runes, and whether
// text has that line with something on it.
func lineStart(text string, n int) (int, bool) {
	at := 0
	for ; n > 0; n-- {
		i := strings.IndexByte(text[at:], '\n')
		if i < 0 {
			return 0, false
		}
		at += i + 1
	}
	if n < 0 || at >= len(text) {
		return 0, false
	}
	return utf8.RuneCountInString(text[:at]), true
}

// Fields provides access to the internal rule definition.
func (o Metric) Fields() Definition {
	return o.Definition
}

// Pattern is the internal regex pattern used by this rule.
func (o Metric) Pattern() string {
	return o.Formula
}

// checkExpression rejects anything that is not a single expression.
//
// A formula is placed into the boilerplate above by substitution, so a value
// carrying its own parentheses could parse as several statements rather than
// the one it is meant to be. `condition` is substituted the same way, after the
// computed value, and needs the same check.
//
// Parsing the value on its own settles what it is while it is still a string:
// anything that is not exactly one expression is a formula this rule cannot
// evaluate, and saying so here gives a better error than compiling it would.
func checkExpression(expr string) error {
	fileSet := parser.NewFileSet()
	srcFile := fileSet.AddFile("expression", -1, len(expr))

	parsed, err := parser.NewParser(srcFile, []byte(expr), nil).ParseFile()
	if err != nil {
		return fmt.Errorf("invalid expression %q: %w", expr, err)
	}

	if len(parsed.Stmts) != 1 {
		return fmt.Errorf(
			"expected a single expression, found %d statements in %q",
			len(parsed.Stmts), expr)
	}
	if _, ok := parsed.Stmts[0].(*parser.ExprStmt); !ok {
		return fmt.Errorf(
			"expected an expression, found %T in %q", parsed.Stmts[0], expr)
	}

	return nil
}

func evalMath(
	ctx context.Context,
	expr string,
	params map[string]interface{},
) (interface{}, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return nil, fmt.Errorf("empty expression")
	}

	// A name, or names compared with numbers, needs no script.
	if v, ok := plainMath(expr, params); ok {
		return v, nil
	}

	// An expression is compiled once for each set of names it is given,
	// and run on a copy with the block's values.
	names := make([]string, 0, len(params))
	for name := range params {
		names = append(names, name)
	}
	sort.Strings(names)
	key := expr + "\x00" + strings.Join(names, "\x00")

	cached, ok := mathCache.Load(key)
	if !ok {
		if err := checkExpression(expr); err != nil {
			return nil, err
		}
		script := tengo.NewScript([]byte(fmt.Sprintf(boilerplate, expr)))
		script.SetImports(stdlib.GetModuleMap("math"))
		for pk, pv := range params {
			if err := script.Add(pk, pv); err != nil {
				return nil, fmt.Errorf("script add: %w", err)
			}
		}
		if err := script.Add("round", &tengo.UserFunction{Name: "round", Value: round}); err != nil {
			return nil, fmt.Errorf("script add: %w", err)
		}
		compiled, err := script.Compile()
		if err != nil {
			return nil, fmt.Errorf("script run: %w", err)
		}
		cached, _ = mathCache.LoadOrStore(key, compiled)
	}

	run := cached.(*tengo.Compiled).Clone() //nolint:errcheck // only *tengo.Compiled is stored
	for pk, pv := range params {
		if err := run.Set(pk, pv); err != nil {
			return nil, fmt.Errorf("script add: %w", err)
		}
	}
	if err := run.RunContext(ctx); err != nil {
		return nil, fmt.Errorf("script run: %w", err)
	}
	return run.Get("__res__").Value(), nil
}

// mathCache holds each expression compiled, by its text and the names it
// was given.
var mathCache sync.Map

// reIdent is a name in a formula.
var reIdent = regexp.MustCompile(`[A-Za-z_][A-Za-z0-9_]*`)

// layoutNames are what a block as written is measured by, and what a
// formula may hold besides: none of them needs the block's prose read.
var layoutNames = map[string]bool{
	"line": true, "lines": true, "width": true, "indent": true,
	"blank_before": true, "blank_after": true, "first": true, "last": true,
	"comment_before": true, "wrap": true, "width_line": true, "wrap_line": true,
	"blank_after_line": true,
	"item":             true, "number": true,
	"list_indent": true, "list_start": true, "list_second": true,
	"list_depth": true, "list_begin": true, "list_end": true,
	"heading_level": true, "heading_prev": true,
	"heading_seen": true, "heading_seen_beside": true, "fence_closed": true,
	"result": true, "math": true, "round": true, "abs": true, "sqrt": true,
	"true": true, "false": true,
}

// layoutOnly reports whether a formula and its condition read nothing but
// how a block is laid out.
func layoutOnly(exprs ...string) bool {
	for _, expr := range exprs {
		for _, name := range reIdent.FindAllString(expr, -1) {
			if !layoutNames[name] {
				return false
			}
		}
	}
	return true
}

// round is the `round(x)` a formula can call, with an optional number of
// decimal places: `round(x, 1)`. Tengo's math module has floor, ceil, and
// trunc, but not this, and a grade is reported rounded.
func round(args ...tengo.Object) (tengo.Object, error) {
	if len(args) < 1 || len(args) > 2 {
		return nil, tengo.ErrWrongNumArguments
	}

	x, ok := tengo.ToFloat64(args[0])
	if !ok {
		return nil, tengo.ErrInvalidArgumentType{Name: "x", Expected: "number", Found: args[0].TypeName()}
	}

	places := 0
	if len(args) == 2 {
		if places, ok = tengo.ToInt(args[1]); !ok {
			return nil, tengo.ErrInvalidArgumentType{Name: "places", Expected: "int", Found: args[1].TypeName()}
		}
	}

	scale := math.Pow(10, float64(places))
	return &tengo.Float{Value: math.Round(x*scale) / scale}, nil
}

// A plain expression is one name, or names and decimal numbers compared
// and joined:
// `__value__ < 1.0 && first == 0.0`.
var (
	rePlainTerm = `(?:[A-Za-z_][A-Za-z0-9_]*|[0-9]+\.[0-9]+)`
	rePlainCmp  = regexp.MustCompile(`^\s*(` + rePlainTerm + `)\s*(<=|>=|==|!=|<|>)\s*(` + rePlainTerm + `)\s*$`)
	rePlainName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

// plainMath evaluates the simplest expressions as the script would: a name
// is its value, and a comparison of two decimal numbers is a boolean. Only
// decimals are read, since the script holds an integer and a decimal
// unequal, and anything else is left to it.
func plainMath(expr string, params map[string]interface{}) (interface{}, bool) {
	return plainMathOf(expr, func(name string) (float64, bool) {
		v, ok := params[name].(float64)
		return v, ok
	})
}

// plainMathOf is plainMath with the values looked up as they are asked
// for, for a caller that has them somewhere other than a map of its own.
func plainMathOf(expr string, value func(string) (float64, bool)) (interface{}, bool) {
	var plan *plainPlan
	if cached, ok := plainPlans.Load(expr); ok {
		plan = cached.(*plainPlan)
	} else {
		plan = planPlain(expr)
		plainPlans.Store(expr, plan)
	}

	if plan.name != "" {
		v, ok := value(plan.name)
		return v, ok
	}
	if !plan.plain {
		return nil, false
	}
	operand := func(o plainOperand) (float64, bool) {
		if o.name != "" {
			return value(o.name)
		}
		return o.value, o.ok
	}
	// `||` binds looser than `&&`.
	for _, all := range plan.any {
		holds := true
		for _, cmp := range all {
			a, okA := operand(cmp.a)
			b, okB := operand(cmp.b)
			if !okA || !okB {
				return nil, false
			}
			switch cmp.op {
			case "<":
				holds = holds && a < b
			case ">":
				holds = holds && a > b
			case "<=":
				holds = holds && a <= b
			case ">=":
				holds = holds && a >= b
			case "==":
				holds = holds && a == b
			case "!=":
				holds = holds && a != b
			}
		}
		if holds {
			return true, true
		}
	}
	return false, true
}

// A plainPlan is an expression plainMath can answer, read once: the same
// few are asked of every block.
type plainPlan struct {
	name  string           // the expression is this name
	plain bool             // or these comparisons
	any   [][]plainCompare // joined by `||`, each joined by `&&`
}

type plainCompare struct {
	a, b plainOperand
	op   string
}

// A plainOperand is a name, or a number and whether it read as one.
type plainOperand struct {
	name  string
	value float64
	ok    bool
}

var plainPlans sync.Map

func planPlain(expr string) *plainPlan {
	if rePlainName.MatchString(expr) {
		return &plainPlan{name: expr}
	}
	if strings.ContainsAny(expr, "()") {
		return &plainPlan{}
	}
	operand := func(s string) plainOperand {
		if rePlainName.MatchString(s) {
			return plainOperand{name: s}
		}
		v, err := strconv.ParseFloat(s, 64)
		return plainOperand{value: v, ok: err == nil}
	}
	plan := &plainPlan{plain: true}
	// An expression is plain or not whatever its values are: every
	// comparison has the shape, or none is answered here.
	for _, either := range strings.Split(expr, "||") {
		var all []plainCompare
		for _, cmp := range strings.Split(either, "&&") {
			m := rePlainCmp.FindStringSubmatch(cmp)
			if m == nil {
				return &plainPlan{}
			}
			all = append(all, plainCompare{a: operand(m[1]), op: m[2], b: operand(m[3])})
		}
		plan.any = append(plan.any, all)
	}
	return plan
}
