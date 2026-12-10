package check

import (
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sync"
	"time"

	"github.com/d5/tengo/v2"
	"github.com/d5/tengo/v2/parser"
	"github.com/d5/tengo/v2/stdlib"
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
	pool  sync.Pool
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
	var given []string
	for {
		p, err := compileProgramWith(src, modules, variables)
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

// reUnresolved is the compiler's error for a name nothing declares.
var reUnresolved = regexp.MustCompile(`unresolved reference '([^']+)'`)

func compileProgramWith(src []byte, modules tengo.ModuleGetter, variables map[string]interface{}) (*program, error) {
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

	fileSet := parser.NewFileSet()
	srcFile := fileSet.AddFile("(main)", -1, len(src))
	file, err := parser.NewParser(srcFile, src, nil).ParseFile()
	if err != nil {
		return nil, err
	}

	c := tengo.NewCompiler(srcFile, symbols, nil, modules, nil)
	if err = c.Compile(file); err != nil {
		return nil, err
	}

	p := &program{bytecode: c.Bytecode(), index: map[string]int{}}
	p.bytecode.RemoveDuplicates()
	p.initial = initial[:symbols.MaxSymbols()+1]
	for _, name := range symbols.Names() {
		if symbol, _, ok := symbols.Resolve(name, false); ok && symbol.Scope == tengo.ScopeGlobal {
			p.index[name] = symbol.Index
		}
	}
	return p, nil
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
	if err != nil {
		return nil, err
	}

	out = make([]interface{}, len(want))
	for i, name := range want {
		if idx, ok := p.index[name]; ok && m.globals[idx] != nil {
			out[i] = tengo.ToInterface(m.globals[idx])
		}
	}
	// Nothing the run made is kept alive by a machine waiting its turn.
	clear(m.globals)
	p.pool.Put(m)
	return out, nil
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
	attrs["re_compile"] = &tengo.UserFunction{
		Name: "re_compile",
		Value: func(args ...tengo.Object) (tengo.Object, error) {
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
			re, err := compile.Value(args...)
			// What it returns is the pattern's methods, which hold no state
			// of a run: safe to hand to every run, on any goroutine.
			if _, immutable := re.(*tengo.ImmutableMap); err == nil && immutable {
				compiledPatterns.Store(pattern.Value, re)
			}
			return re, err
		},
	}
	modules.AddBuiltinModule("text", attrs)
	return modules
}

// compiledPatterns is each pattern `text.re_compile` has been given.
var compiledPatterns sync.Map
