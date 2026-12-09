package main

import (
	"cmp"
	"go/ast"
	"go/types"
	"slices"

	"golang.org/x/tools/go/analysis"
)

var modulePath = "github.com/getjump/arena"

var pointerFree = map[string]bool{
	"Alloc":     true,
	"MakeSlice": true,
	"Grow":      true,
	"Append":    true,
	"Clone":     true,
}

type needsPointerFree struct{ Params []int }

func (*needsPointerFree) AFact() {}

func (f *needsPointerFree) String() string { return "needsPointerFree" }

// Analyzer reports pointer-containing type arguments passed to arena functions
// whose backing memory is not scanned by the garbage collector.
var Analyzer = &analysis.Analyzer{
	Name:      "allocvet",
	Doc:       "reports types with Go pointers passed to arena functions whose memory is not scanned by the garbage collector",
	Run:       run,
	FactTypes: []analysis.Fact{new(needsPointerFree)},
}

func init() {
	Analyzer.Flags.StringVar(&modulePath, "module", modulePath, "import path of the arena module (for forks or renames)")
}

func origin(obj types.Object) types.Object {
	if fn, ok := obj.(*types.Func); ok {
		return fn.Origin()
	}
	return obj
}

type checker struct {
	pass  *analysis.Pass
	local map[types.Object][]int
}

func (c *checker) required(obj types.Object) []int {
	obj = origin(obj)
	if obj == nil || obj.Pkg() == nil {
		return nil
	}
	if obj.Pkg().Path() == modulePath {
		if pointerFree[obj.Name()] {
			return []int{0}
		}
	}
	if obj.Pkg() == c.pass.Pkg {
		return c.local[obj]
	}
	var f needsPointerFree
	if c.pass.ImportObjectFact(obj, &f) {
		return f.Params
	}
	return nil
}

type genericDecl struct {
	owner  types.Object
	params *types.TypeParamList
	body   *ast.BlockStmt
}

func (c *checker) decls() []genericDecl {
	var out []genericDecl
	for _, file := range c.pass.Files {
		for _, d := range file.Decls {
			fd, ok := d.(*ast.FuncDecl)
			if !ok || fd.Body == nil {
				continue
			}
			fn, ok := c.pass.TypesInfo.Defs[fd.Name].(*types.Func)
			if !ok {
				continue
			}
			sig := fn.Type().(*types.Signature)
			switch {
			case sig.TypeParams().Len() > 0:
				out = append(out, genericDecl{fn, sig.TypeParams(), fd.Body})
			case sig.RecvTypeParams().Len() > 0:
				recv := sig.Recv().Type()
				if p, ok := recv.(*types.Pointer); ok {
					recv = p.Elem()
				}
				if named, ok := recv.(*types.Named); ok {
					out = append(out, genericDecl{named.Origin().Obj(), sig.RecvTypeParams(), fd.Body})
				}
			}
		}
	}
	return out
}

func (c *checker) propagate() {
	decls := c.decls()
	for changed := true; changed; {
		changed = false
		for _, d := range decls {
			ast.Inspect(d.body, func(n ast.Node) bool {
				id, ok := n.(*ast.Ident)
				if !ok {
					return true
				}
				inst, ok := c.pass.TypesInfo.Instances[id]
				if !ok {
					return true
				}
				for _, i := range c.required(c.pass.TypesInfo.Uses[id]) {
					if i >= inst.TypeArgs.Len() {
						continue
					}
					for _, p := range byValueParams(inst.TypeArgs.At(i), map[types.Type]bool{}) {
						for k := range d.params.Len() {
							if d.params.At(k) == p && !slices.Contains(c.local[d.owner], k) {
								c.local[d.owner] = append(c.local[d.owner], k)
								changed = true
							}
						}
					}
				}
				return true
			})
		}
	}
	for obj, params := range c.local {
		slices.Sort(params)
		c.pass.ExportObjectFact(obj, &needsPointerFree{Params: params})
	}
}

func run(pass *analysis.Pass) (any, error) {
	c := &checker{pass: pass, local: map[types.Object][]int{}}
	c.propagate()
	ids := make([]*ast.Ident, 0, len(pass.TypesInfo.Instances))
	for id := range pass.TypesInfo.Instances {
		ids = append(ids, id)
	}
	slices.SortFunc(ids, func(a, b *ast.Ident) int { return cmp.Compare(a.Pos(), b.Pos()) })
	for _, id := range ids {
		inst := pass.TypesInfo.Instances[id]
		obj := origin(pass.TypesInfo.Uses[id])
		for _, i := range c.required(obj) {
			if i >= inst.TypeArgs.Len() {
				continue
			}
			t := inst.TypeArgs.At(i)
			why := pointerPath(t, map[types.Type]bool{})
			if why == "" {
				why = constraintPath(t)
			}
			if why == "" {
				continue
			}
			name := obj.Pkg().Name() + "." + obj.Name()
			via := ""
			if obj.Pkg().Path() != modulePath {
				via = " (its type parameter reaches arena's unscanned memory)"
			}
			pass.Report(analysis.Diagnostic{
				Pos:     id.Pos(),
				Message: name + " with " + types.TypeString(t, types.RelativeTo(pass.Pkg)) + ": " + why + via + "; this memory is invisible to the GC",
			})
		}
	}
	return nil, nil
}

func byValueParams(t types.Type, seen map[types.Type]bool) []*types.TypeParam {
	if seen[t] {
		return nil
	}
	seen[t] = true
	if p, ok := t.(*types.TypeParam); ok {
		return []*types.TypeParam{p}
	}
	var out []*types.TypeParam
	switch u := t.Underlying().(type) {
	case *types.Array:
		out = byValueParams(u.Elem(), seen)
	case *types.Struct:
		for i := range u.NumFields() {
			out = append(out, byValueParams(u.Field(i).Type(), seen)...)
		}
	}
	return out
}

func constraintPath(t types.Type) string {
	p, ok := t.(*types.TypeParam)
	if !ok {
		return ""
	}
	iface, ok := p.Constraint().Underlying().(*types.Interface)
	if !ok {
		return ""
	}
	for i := range iface.NumEmbeddeds() {
		var terms []types.Type
		switch e := iface.EmbeddedType(i).(type) {
		case *types.Union:
			for j := range e.Len() {
				terms = append(terms, e.Term(j).Type())
			}
		case *types.TypeParam:
			continue
		default:
			terms = []types.Type{e}
		}
		why := ""
		for _, term := range terms {
			w := pointerPath(term, map[types.Type]bool{})
			if w == "" {
				why = ""
				break
			}
			if why == "" {
				why = w
			}
		}
		if why != "" {
			return "every type allowed by its constraint " + why
		}
	}
	return ""
}

func pointerPath(t types.Type, seen map[types.Type]bool) string {
	if seen[t] {
		return ""
	}
	seen[t] = true
	if _, isParam := t.(*types.TypeParam); isParam {
		return ""
	}
	switch u := t.Underlying().(type) {
	case *types.Basic:
		switch u.Kind() {
		case types.String, types.UntypedString:
			return "contains a string"
		case types.UnsafePointer:
			return "contains an unsafe.Pointer"
		}
	case *types.Pointer:
		return "contains a pointer"
	case *types.Slice:
		return "contains a slice"
	case *types.Map:
		return "contains a map"
	case *types.Chan:
		return "contains a channel"
	case *types.Signature:
		return "contains a func"
	case *types.Interface:
		return "contains an interface"
	case *types.Array:
		if u.Len() == 0 {
			return ""
		}
		return pointerPath(u.Elem(), seen)
	case *types.Struct:
		for i := range u.NumFields() {
			f := u.Field(i)
			if why := pointerPath(f.Type(), seen); why != "" {
				return "field " + f.Name() + " " + why
			}
		}
	}
	return ""
}
