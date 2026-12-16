package check

import (
	"fmt"
	"slices"
	"sync"

	"github.com/vale-cli/tengo/v2"
	"github.com/vale-cli/tengo/v2/parser"
	"github.com/vale-cli/tengo/v2/token"
)

// styleModule is one file of a style's, read once for every rule that
// imports it.
//
// A module that is only data, literals and the names it gives them, is
// also run once: its value is made immutable and handed to each rule as
// it is. A rule would otherwise compile the text and build the value
// again on every block, and a style's word list is most of what its
// rules are.
type styleModule struct {
	once sync.Once
	src  []byte
	// data is the module's value, for a module of data.
	data *tengo.ImmutableMap
	err  error

	compileOnce sync.Once
	compiled    *compiledModule
}

// Import implements tengo.Importable.
func (s *styleModule) Import(string) (interface{}, error) {
	return s.data, nil
}

// load reads the module and, when it is data, its value.
func (s *styleModule) load(m *styleModules, name, file string) {
	src, err := m.cfg.FS.ReadFile(file)
	if err != nil {
		s.err = fmt.Errorf("import '%s': %w", name, err)
		return
	}
	if err = scriptShape(src); err != nil {
		s.err = fmt.Errorf("import '%s': %w", name, err)
		return
	}
	s.src = src
	if data, ok := moduleData(src); ok {
		s.data = data
	}
}

// moduleData is the value of a module made of data alone.
func moduleData(src []byte) (*tengo.ImmutableMap, bool) {
	fileSet := parser.NewFileSet()
	srcFile := fileSet.AddFile("(module)", -1, len(src))
	file, err := parser.NewParser(srcFile, src, nil).ParseFile()
	if err != nil {
		return nil, false
	}
	exports := false
	for _, stmt := range file.Stmts {
		switch stmt := stmt.(type) {
		case *parser.AssignStmt:
			for _, e := range append(stmt.LHS[:len(stmt.LHS):len(stmt.LHS)], stmt.RHS...) {
				if !isData(e) {
					return nil, false
				}
			}
		case *parser.ExportStmt:
			if !isData(stmt.Result) {
				return nil, false
			}
			exports = true
		case *parser.EmptyStmt:
		default:
			return nil, false
		}
	}
	if !exports {
		return nil, false
	}

	const name = "m"
	modules := tengo.NewModuleMap()
	modules.AddSourceModule(name, src)
	p, err := compileProgramFrom([]byte(`out := import("`+name+`")`), modules, nil)
	if err != nil {
		return nil, false
	}
	m := &machine{globals: make([]tengo.Object, len(p.initial))}
	if err = tengo.NewVM(p.bytecode, m.globals, -1).Run(); err != nil {
		return nil, false
	}
	data, ok := frozen(m.globals[p.index["out"]]).(*tengo.ImmutableMap)
	return data, ok
}

// isData reports whether an expression is a literal, or a name for one.
func isData(e parser.Expr) bool {
	switch e := e.(type) {
	case *parser.StringLit, *parser.IntLit, *parser.FloatLit, *parser.BoolLit,
		*parser.CharLit, *parser.UndefinedLit, *parser.Ident:
		return true
	case *parser.ParenExpr:
		return isData(e.Expr)
	case *parser.UnaryExpr:
		return isData(e.Expr)
	case *parser.ArrayLit:
		for _, el := range e.Elements {
			if !isData(el) {
				return false
			}
		}
		return true
	case *parser.MapLit:
		for _, el := range e.Elements {
			if !isData(el.Value) {
				return false
			}
		}
		return true
	}
	return false
}

// frozen is a value no script can change, all the way down: it is read by
// every rule at once.
func frozen(o tengo.Object) tengo.Object {
	switch o := o.(type) {
	case *tengo.Map:
		for k, v := range o.Value {
			o.Value[k] = frozen(v)
		}
		return &tengo.ImmutableMap{Value: o.Value}
	case *tengo.ImmutableMap:
		for k, v := range o.Value {
			o.Value[k] = frozen(v)
		}
		return o
	case *tengo.Array:
		for i, v := range o.Value {
			o.Value[i] = frozen(v)
		}
		return &tengo.ImmutableArray{Value: o.Value}
	case *tengo.ImmutableArray:
		for i, v := range o.Value {
			o.Value[i] = frozen(v)
		}
		return o
	}
	return o
}

// moduleFunc begins the name of the global a shared module's function is in.
const moduleFunc = "module "

// compiledModule is a module of functions compiled once for a style.
type compiledModule struct {
	fn        *tengo.CompiledFunction
	constants []tengo.Object
	files     *parser.SourceFileSet
}

// compile compiles the module on its own, for the scripts that import it to
// be compiled onto. It is nil for a module that does not compile, which is
// then compiled where it is imported, to say why.
func (s *styleModule) compile(m *styleModules, name string) *compiledModule {
	s.compileOnce.Do(func() {
		inner := *m
		inner.err = nil

		symbols := tengo.NewSymbolTable()
		for idx, fn := range tengo.GetAllBuiltinFunctions() {
			symbols.DefineBuiltin(idx, fn.Name)
		}
		src := []byte(`import("` + name + `")`)
		fileSet := parser.NewFileSet()
		srcFile := fileSet.AddFile("(import)", -1, len(src))
		file, err := parser.NewParser(srcFile, src, nil).ParseFile()
		if err != nil {
			return
		}
		c := tengo.NewCompiler(srcFile, symbols, nil, &inner, nil)
		if err = c.Compile(file); err != nil {
			return
		}
		code := c.Bytecode()
		code.RemoveDuplicates()

		// The script is the module, called: its first constant read.
		main := code.MainFunction.Instructions
		if len(main) < 3 || main[0] != parser.OpConstant {
			return
		}
		at, _ := parser.ReadOperands(parser.OpcodeOperands[parser.OpConstant], main[1:])
		if len(at) != 1 || at[0] >= len(code.Constants) {
			return
		}
		fn, ok := code.Constants[at[0]].(*tengo.CompiledFunction)
		if !ok {
			return
		}
		s.compiled = &compiledModule{fn: fn, constants: code.Constants, files: fileSet}
	})
	return s.compiled
}

// sharedIn is the first of a style's modules of functions a script imports
// at its top, by name and compiled.
func (m *styleModules) sharedIn(file *parser.File) (string, *compiledModule) {
	if m.cfg == nil {
		return "", nil
	}
	for _, stmt := range file.Stmts {
		assign, ok := stmt.(*parser.AssignStmt)
		if !ok || len(assign.LHS) != len(assign.RHS) {
			continue
		}
		for _, rhs := range assign.RHS {
			imp, isImport := rhs.(*parser.ImportExpr)
			if !isImport || m.builtin.Get(imp.ModuleName) != nil {
				continue
			}
			file, err := m.locate(imp.ModuleName)
			if err != nil {
				return "", nil
			}
			mod := m.module(imp.ModuleName, file)
			if mod.err != nil || mod.data != nil {
				continue
			}
			if compiled := mod.compile(m, imp.ModuleName); compiled != nil {
				return imp.ModuleName, compiled
			}
			return "", nil
		}
	}
	return "", nil
}

// importOnce rewrites `name := import("Style/lib/x")` at the top of a script
// to read a global the script sets on its first run, and returns those
// globals' names. A module of functions is closures to build, and a rule
// runs on every block: a machine builds them once and keeps them.
//
// shared is the module that is compiled already, whose function is in a
// global of its own. A global is named as no script can name one, so it is
// no variable of the script's.
func (m *styleModules) importOnce(file *parser.File, shared string) []string {
	var names []string
	var setup []parser.Stmt
	for _, stmt := range file.Stmts {
		assign, ok := stmt.(*parser.AssignStmt)
		if !ok || len(assign.LHS) != len(assign.RHS) {
			continue
		}
		for i, rhs := range assign.RHS {
			imp, isImport := rhs.(*parser.ImportExpr)
			if !isImport || m.builtin.Get(imp.ModuleName) != nil {
				continue
			}
			name := "import " + imp.ModuleName
			slot := &parser.Ident{Name: name, NamePos: imp.TokenPos}
			if !slices.Contains(names, name) {
				var value parser.Expr = imp
				if imp.ModuleName == shared {
					value = &parser.CallExpr{
						Func:   &parser.Ident{Name: moduleFunc + shared, NamePos: imp.TokenPos},
						LParen: imp.TokenPos, RParen: imp.TokenPos,
					}
				}
				names = append(names, name)
				setup = append(setup, &parser.IfStmt{
					IfPos: imp.TokenPos,
					Cond: &parser.BinaryExpr{
						LHS: slot, Token: token.Equal, TokenPos: imp.TokenPos,
						RHS: &parser.UndefinedLit{TokenPos: imp.TokenPos},
					},
					Body: &parser.BlockStmt{LBrace: imp.TokenPos, RBrace: imp.TokenPos, Stmts: []parser.Stmt{
						&parser.AssignStmt{
							LHS: []parser.Expr{slot}, RHS: []parser.Expr{value},
							Token: token.Assign, TokenPos: imp.TokenPos,
						},
					}},
				})
			}
			assign.RHS[i] = slot
		}
	}
	file.Stmts = append(setup, file.Stmts...)
	return names
}
