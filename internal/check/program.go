package check

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/vale-cli/tengo/v2"
	"github.com/vale-cli/tengo/v2/parser"
	"github.com/vale-cli/tengo/v2/stdlib"
	"github.com/vale-cli/tengo/v2/token"

	rx "github.com/vale-cli/vale/v3/internal/regex"
)

// program is a Tengo script compiled once and run many times: a `script`
// rule's, or a `metric` formula's.
//
// tengo.Compiled builds a machine for every run, and a machine is its whole
// stack and every frame it could ever call into, some 90 KB to allocate and
// clear before the first instruction. A rule that runs on each block of a
// page pays that thousands of times over, and it was a quarter of the time
// the markdownlint style took. A machine can be run again once it has
// finished, so they are kept and handed out: a run costs its globals.
type program struct {
	bytecode *tengo.Bytecode
	// initial is what the script's globals hold before it runs: the
	// variables it was compiled with.
	initial []tengo.Object
	// index is where each global is.
	index map[string]int
	// given is the names declared for the script because it reads them.
	given []string
	// kept is the globals that hold a style's modules, which a machine sets
	// up on its first run and keeps for the rest.
	kept []int
	pool sync.Pool
	// idle is the modules set up by runs that are over, for the next to
	// take. A machine's stack holds on to what its last run made, so
	// machines are left to the collector and these are not.
	mu   sync.Mutex
	idle [][]tengo.Object
	// needs is what the script's first run said a text must hold, and
	// asked is whether that run is over.
	needs atomic.Pointer[needs]
	asked atomic.Bool
}

// machine is one run's state: a VM and the globals it reads and writes.
type machine struct {
	vm      *tengo.VM
	globals []tengo.Object
}

// errProgramTimeout is a run that did not finish in the time it was given.
var errProgramTimeout = errors.New("timed out")

// compileProgram compiles src, which may import the named modules and read
// the given variables. It is tengo.Script.Compile, keeping what that
// throws away: the bytecode, to make machines from.
//
// A name in offered that the script reads and never declares is declared
// for it, and is in the program's index for its runs to fill: a script
// that doesn't ask for one isn't given it, and one that has a variable of
// its own by that name keeps it.
func compileProgram(src []byte, modules []string, variables map[string]interface{}, offered ...string) (*program, error) {
	return compileProgramFrom(src, moduleMap(modules...), variables, offered...)
}

// compileProgramFrom is compileProgram for a caller with modules of its own.
func compileProgramFrom(src []byte, modules tengo.ModuleGetter, variables map[string]interface{}, offered ...string) (*program, error) {
	return compileProgramOnce(nil, src, modules, variables, offered...)
}

// compileProgramOnce is compileProgramFrom for a script with a setup: what
// a machine runs on its first block and keeps, names and all, for the rest.
func compileProgramOnce(setup, script []byte, modules tengo.ModuleGetter, variables map[string]interface{}, offered ...string) (*program, error) {
	src, once := script, 0
	if len(setup) > 0 {
		src = append(append(slices.Clone(setup), '\n'), script...)
		once = len(setup)
	}
	// Most scripts read a name or two, and each one found by failing is the
	// whole script and its modules compiled again: try them all first.
	if named := namedIn(src, variables, offered); len(named) > 0 {
		added := make(map[string]interface{}, len(variables)+len(named))
		for name, value := range variables {
			added[name] = value
		}
		for _, name := range named {
			added[name] = nil
		}
		if p, err := compileProgramWith(src, once, modules, added); err == nil {
			p.given = named
			return p, nil
		}
	}

	var given []string
	for {
		p, err := compileProgramWith(src, once, modules, variables)
		if err == nil {
			p.given = given
			return p, nil
		}
		m := reUnresolved.FindStringSubmatch(err.Error())
		if m == nil || !slices.Contains(offered, m[1]) {
			return nil, err
		}
		if _, given := variables[m[1]]; given {
			return nil, err
		}
		added := make(map[string]interface{}, len(variables)+1)
		for name, value := range variables {
			added[name] = value
		}
		added[m[1]] = nil
		variables = added
		given = append(given, m[1])
	}
}

// namePatterns is a pattern for each name namedIn has looked for.
var namePatterns sync.Map

// namedIn is the offered names a script reads and does not declare, as far
// as its text says.
func namedIn(src []byte, variables map[string]interface{}, offered []string) []string {
	var named []string
	for _, name := range offered {
		if _, given := variables[name]; given {
			continue
		}
		if !bytes.Contains(src, []byte(name)) {
			continue
		}
		var re *regexp.Regexp
		if v, found := namePatterns.Load(name); found {
			re, _ = v.(*regexp.Regexp)
		} else {
			re = regexp.MustCompile(`(?:^|[^\w.])` + regexp.QuoteMeta(name) + `(\s*:=)?(?:$|[^\w])`)
			namePatterns.Store(name, re)
		}
		m := re.FindSubmatchIndex(src)
		if m == nil {
			continue
		}
		if m[2] >= 0 {
			return nil
		}
		named = append(named, name)
	}
	return named
}

// reUnresolved is the compiler's error for a name nothing declares.
var reUnresolved = regexp.MustCompile(`unresolved reference '([^']+)'`)

func compileProgramWith(src []byte, once int, modules tengo.ModuleGetter, variables map[string]interface{}) (*program, error) {
	symbols := tengo.NewSymbolTable()
	for idx, fn := range tengo.GetAllBuiltinFunctions() {
		symbols.DefineBuiltin(idx, fn.Name)
	}

	initial := make([]tengo.Object, tengo.GlobalsSize)
	for name, value := range variables {
		obj, err := tengo.FromInterface(value)
		if err != nil {
			return nil, fmt.Errorf("script add: %w", err)
		}
		initial[symbols.Define(name).Index] = obj
	}

	if err := scriptShape(src); err != nil {
		return nil, err
	}
	fileSet := parser.NewFileSet()
	srcFile := fileSet.AddFile("(main)", -1, len(src))
	file, err := parser.NewParser(srcFile, src, nil).ParseFile()
	if err != nil {
		return nil, err
	}

	var kept []int
	var constants []tengo.Object
	if style, ok := modules.(*styleModules); ok {
		// A module compiled for the style is what this script is compiled
		// onto: its constants first, and its files, so a position in it
		// still reads as one.
		shared, compiled := style.sharedIn(file)
		if compiled != nil {
			fileSet = &parser.SourceFileSet{Base: compiled.files.Base, Files: slices.Clone(compiled.files.Files)}
			srcFile = fileSet.AddFile("(main)", -1, len(src))
			if file, err = parser.NewParser(srcFile, src, nil).ParseFile(); err != nil {
				return nil, err
			}
			constants = slices.Clone(compiled.constants)
			initial[symbols.Define(moduleFunc+shared).Index] = compiled.fn
		}
		for _, name := range style.importOnce(file, shared) {
			idx := symbols.Define(name).Index
			initial[idx] = tengo.UndefinedValue
			kept = append(kept, idx)
		}
	}

	if once > 0 {
		for _, name := range setUpOnce(file, srcFile, once) {
			if _, _, taken := symbols.Resolve(name, false); taken {
				// As the compiler says it of a name declared twice.
				return nil, fmt.Errorf("'%s' redeclared in this block", name)
			}
			idx := symbols.Define(name).Index
			initial[idx] = tengo.UndefinedValue
			kept = append(kept, idx)
		}
	}

	c := tengo.NewCompiler(srcFile, symbols, constants, modules, nil)
	if err = c.Compile(file); err != nil {
		return nil, err
	}

	p := &program{bytecode: c.Bytecode(), index: map[string]int{}, kept: kept}
	if constants == nil {
		// Not over constants other programs read.
		p.bytecode.RemoveDuplicates()
	}
	p.initial = initial[:symbols.MaxSymbols()+1]
	for _, name := range symbols.Names() {
		if symbol, _, ok := symbols.Resolve(name, false); ok && symbol.Scope == tengo.ScopeGlobal {
			p.index[name] = symbol.Index
		}
	}
	return p, nil
}

// setUpDone names the global that says a machine has run its setup: no
// script can name one so.
const setUpDone = "set up"

// setUpOnce makes the statements in the first `once` bytes of a script run
// on a machine's first run alone, and returns the globals to keep for the
// rest: the names those statements declare, and the one that says it ran.
func setUpOnce(file *parser.File, src *parser.SourceFile, once int) []string {
	names := []string{setUpDone}
	var first, rest []parser.Stmt
	for _, stmt := range file.Stmts {
		if src.Offset(stmt.Pos()) >= once {
			rest = append(rest, stmt)
			continue
		}
		// What it declares is declared for the whole script.
		if assign, ok := stmt.(*parser.AssignStmt); ok && assign.Token == token.Define {
			assign.Token = token.Assign
			for _, lhs := range assign.LHS {
				if id, isName := lhs.(*parser.Ident); isName && !slices.Contains(names, id.Name) {
					names = append(names, id.Name)
				}
			}
		}
		first = append(first, stmt)
	}
	if len(first) == 0 {
		return nil
	}
	at := first[0].Pos()
	done := &parser.Ident{Name: setUpDone, NamePos: at}
	first = append(first, &parser.AssignStmt{
		LHS: []parser.Expr{done}, RHS: []parser.Expr{&parser.BoolLit{Value: true, ValuePos: at, Literal: "true"}},
		Token: token.Assign, TokenPos: at,
	})
	file.Stmts = append([]parser.Stmt{&parser.IfStmt{
		IfPos: at,
		Cond: &parser.BinaryExpr{
			LHS: done, Token: token.Equal, TokenPos: at,
			RHS: &parser.UndefinedLit{TokenPos: at},
		},
		Body: &parser.BlockStmt{LBrace: at, RBrace: at, Stmts: first},
	}}, rest...)
	return names
}

// reads reports whether the program was given this name: it reads one it
// never declares. A name the script declares is its own to set.
func (p *program) reads(name string) bool {
	return slices.Contains(p.given, name)
}

// has reports whether the program has a global by this name.
func (p *program) has(name string) bool {
	_, ok := p.index[name]
	return ok
}

// run runs the program with the given variables set, for at most timeout,
// and returns its globals by name. A run that outlasts its time is
// errProgramTimeout.
func (p *program) run(timeout time.Duration, set map[string]tengo.Object, want ...string) (out []interface{}, err error) { //nolint:nonamedreturns // set by the recover
	m, _ := p.pool.Get().(*machine)
	if m == nil {
		m = &machine{globals: make([]tengo.Object, len(p.initial))}
		m.vm = tengo.NewVM(p.bytecode, m.globals, -1)
	}
	copy(m.globals, p.initial)
	modules := p.modules()
	for i, idx := range p.kept {
		if modules[i] != nil {
			m.globals[idx] = modules[i]
		}
	}
	for name, value := range set {
		idx, ok := p.index[name]
		if !ok {
			return nil, fmt.Errorf("'%s' is not defined", name)
		}
		m.globals[idx] = value
	}

	// A machine stopped part-way, or by a panic, is not run again.
	timer := time.AfterFunc(timeout, m.vm.Abort)
	func() {
		defer func() {
			if r := recover(); r != nil {
				if e, isErr := r.(error); isErr {
					err = e
				} else {
					err = fmt.Errorf("%v", r)
				}
			}
		}()
		err = m.vm.Run()
	}()
	if !timer.Stop() {
		return nil, errProgramTimeout
	}
	// A search out of time is the run out of time.
	if failed := (*rx.MatchError)(nil); errors.As(err, &failed) && failed.TimedOut() {
		return nil, errProgramTimeout
	}
	if err != nil {
		return nil, err
	}

	out = make([]interface{}, len(want))
	for i, name := range want {
		if idx, ok := p.index[name]; ok && m.globals[idx] != nil {
			out[i] = tengo.ToInterface(m.globals[idx])
		}
	}
	if len(p.kept) > 0 {
		for i, idx := range p.kept {
			modules[i] = m.globals[idx]
		}
		p.mu.Lock()
		p.idle = append(p.idle, modules)
		p.mu.Unlock()
	}
	// Nothing else the run made is kept alive by a machine waiting its turn.
	clear(m.globals)
	p.pool.Put(m)
	return out, nil
}

// modules is a set of the style's modules for a run: one a run before it
// set up, or one for it to.
func (p *program) modules() []tengo.Object {
	if len(p.kept) == 0 {
		return nil
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if n := len(p.idle); n > 0 {
		set := p.idle[n-1]
		p.idle = p.idle[:n-1]
		return set
	}
	return make([]tengo.Object, len(p.kept))
}

// moduleMap is the standard modules named, with `text.re_compile` keeping
// each pattern it has compiled: a script compiles its patterns every time
// it runs, and it runs on every block.
func moduleMap(names ...string) *tengo.ModuleMap {
	modules := stdlib.GetModuleMap(names...)
	if slices.Contains(names, "vale") {
		modules.AddBuiltinModule("vale", valeModule)
	}
	text, ok := stdlib.BuiltinModules["text"]
	if !ok || modules.GetBuiltinModule("text") == nil {
		return modules
	}
	compile, ok := text["re_compile"].(*tengo.UserFunction)
	if !ok {
		return modules
	}

	attrs := make(map[string]tengo.Object, len(text))
	for name, obj := range text {
		attrs[name] = obj
	}
	cached := func(args ...tengo.Object) (tengo.Object, error) {
		if len(args) != 1 {
			return compile.Value(args...)
		}
		pattern, isString := args[0].(*tengo.String)
		if !isString {
			return compile.Value(args...)
		}
		if re, found := compiledPatterns.Load(pattern.Value); found {
			return re.(tengo.Object), nil //nolint:errcheck // only objects are stored
		}
		size := rx.States(pattern.Value)
		if size > rx.MaxStates {
			return nil, errors.New("re_compile: the pattern is too large")
		}
		re, err := compile.Value(args...)
		if methods, isMap := re.(*tengo.ImmutableMap); err == nil && isMap {
			re = withinLimit(methods, size)
		}
		// What it returns is the pattern's methods, which hold no state
		// of a run: safe to hand to every run, on any goroutine.
		if _, immutable := re.(*tengo.ImmutableMap); err == nil && immutable && patternCount.Add(1) <= maxPatterns {
			compiledPatterns.Store(pattern.Value, re)
		}
		return re, err
	}
	attrs["re_compile"] = &tengo.UserFunction{Name: "re_compile", Value: cached}

	// `re_find(pattern, ...)` is `re_compile(pattern).find(...)`, with the
	// pattern kept: a script calls these on every block too.
	for name, method := range map[string]string{
		"re_match": "match", "re_find": "find", "re_replace": "replace", "re_split": "split",
	} {
		direct, isFunc := text[name].(*tengo.UserFunction)
		if !isFunc {
			continue
		}
		attrs[name] = &tengo.UserFunction{
			Name: name,
			Value: func(args ...tengo.Object) (tengo.Object, error) {
				if len(args) < 2 {
					return direct.Value(args...)
				}
				re, err := cached(args[0])
				if err != nil {
					return nil, err
				}
				methods, isMap := re.(*tengo.ImmutableMap)
				if !isMap {
					return direct.Value(args...)
				}
				fn, callable := methods.Value[method].(*tengo.UserFunction)
				if !callable {
					return direct.Value(args...)
				}
				return fn.Value(args[1:]...)
			},
		}
	}
	modules.AddBuiltinModule("text", attrs)
	return modules
}

// withinLimit is a compiled pattern's methods, each giving up on a search
// that outlasts a pattern's time limit: the standard library's cannot be
// stopped part-way.
func withinLimit(methods *tengo.ImmutableMap, size int) *tengo.ImmutableMap {
	out := make(map[string]tengo.Object, len(methods.Value))
	for name, obj := range methods.Value {
		fn, isFunc := obj.(*tengo.UserFunction)
		if !isFunc {
			out[name] = obj
			continue
		}
		out[name] = &tengo.UserFunction{Name: name, Value: func(args ...tengo.Object) (tengo.Object, error) {
			n := 0
			for _, arg := range args {
				if s, isString := arg.(*tengo.String); isString {
					n += len(s.Value)
				}
			}
			type result struct {
				obj tengo.Object
				err error
			}
			got, err := rx.Aside(size, n, searchLimit, func() result {
				out, ferr := fn.Value(args...)
				return result{out, ferr}
			})
			if err != nil {
				return nil, err
			}
			return got.obj, got.err
		}}
	}
	return &tengo.ImmutableMap{Value: out}
}

const (
	// maxScript is the largest script read, and maxScriptNesting how deep
	// its brackets, or a run of its operators, may go: the parser takes
	// stack for each level, and running out of it ends the process. A
	// module can be a table of words: Harper's largest is over 3 MiB.
	maxScript        = 16 << 20
	maxScriptNesting = 1000
)

// scriptShape refuses a script too large or too deeply nested to parse.
func scriptShape(src []byte) error {
	if len(src) > maxScript {
		return fmt.Errorf("the script is larger than %d bytes", maxScript)
	}
	depth, run := 0, 0
	for _, c := range src {
		switch c {
		case '(', '[', '{':
			depth++
		case ')', ']', '}':
			depth--
		}
		switch c {
		case '!', '-', '+', '^', '(', '[', '{', ' ':
			run++
		default:
			run = 0
		}
		if depth > maxScriptNesting || run > maxScriptNesting {
			return errors.New("the script is nested too deeply")
		}
	}
	return nil
}

// searchLimit is how long one search by the text module may take.
var searchLimit = rx.MatchLimit

// A script's strings are held to maxScriptString bytes each, and its
// arrays to maxScriptArray items.
const (
	maxScriptString = 64 << 20
	maxScriptArray  = 8 << 20
)

func init() { //nolint:gochecknoinits // the limits are the library's globals
	tengo.MaxStringLen = maxScriptString
	tengo.MaxBytesLen = maxScriptString
	tengo.MaxArrayLen = maxScriptArray
}

// compiledPatterns is each pattern a script has given the text module, up
// to maxPatterns: a script can build its patterns from what it reads.
var (
	compiledPatterns sync.Map
	patternCount     atomic.Int64
)

const maxPatterns = 4096
