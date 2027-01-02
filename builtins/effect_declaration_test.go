package builtins

import (
	"go/ast"
	"go/parser"
	"go/token"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/config"
)

// crossing names one boundary primitive and the builtin label passed to it.
type crossing struct{ primitive, builtin string }

// boundaryCrossings reads this package's source for every builtin label that
// reaches a boundary primitive, directly or through a function that passes its
// own parameter on. publishOnCommit is left out: it crosses only for a call
// that has no transaction to publish after.
func boundaryCrossings(t *testing.T) map[crossing]token.Position {
	t.Helper()
	fset := token.NewFileSet()
	paths, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var files []*ast.File
	for _, path := range paths {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fset, path, nil, parser.SkipObjectResolution)
		if err != nil {
			t.Fatal(err)
		}
		files = append(files, file)
	}
	type carrier struct {
		primitive string
		argument  int
	}
	carriers := map[string][]carrier{
		"beginIrreversible": {{"beginIrreversible", 1}},
		"beforeCoarse":      {{"enterGate", 1}},
		"enterGate":         {{"enterGate", 1}},
	}
	found := map[crossing]token.Position{}
	for grown := true; grown; {
		grown = false
		for _, file := range files {
			for _, decl := range file.Decls {
				fn, ok := decl.(*ast.FuncDecl)
				if !ok || fn.Body == nil || fn.Name.Name == "publishOnCommit" || isPrimitive(fn.Name.Name) {
					continue
				}
				var params []string
				for _, field := range fn.Type.Params.List {
					for _, id := range field.Names {
						params = append(params, id.Name)
					}
				}
				ast.Inspect(fn.Body, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					callee, ok := call.Fun.(*ast.Ident)
					if !ok {
						return true
					}
					for _, c := range carriers[callee.Name] {
						switch arg := call.Args[c.argument].(type) {
						case *ast.BasicLit:
							label, err := strconv.Unquote(arg.Value)
							if err != nil {
								t.Fatal(err)
							}
							found[crossing{c.primitive, label}] = fset.Position(call.Pos())
						case *ast.Ident:
							if fn.Name.Name == "install" {
								continue // dispatch, for Irreversible descriptors
							}
							index := slices.Index(params, arg.Name)
							if index < 0 {
								t.Errorf("%s: cannot tell which builtin crosses the boundary here", fset.Position(call.Pos()))
								continue
							}
							next := carrier{c.primitive, index}
							if !slices.Contains(carriers[fn.Name.Name], next) {
								carriers[fn.Name.Name] = append(carriers[fn.Name.Name], next)
								grown = true
							}
						default:
							t.Errorf("%s: cannot tell which builtin crosses the boundary here", fset.Position(call.Pos()))
						}
					}
					return true
				})
			}
		}
	}
	return found
}

func isPrimitive(name string) bool {
	return name == "beginIrreversible" || name == "beforeCoarse" || name == "enterGate"
}

// A builtin that crosses the irreversible-effect boundary must declare it, and
// one declared to take the commit gate must do so somewhere.
func TestEveryBoundaryCrossingIsDeclared(t *testing.T) {
	effects := map[string]EffectPolicy{}
	for _, d := range Descriptors() {
		effects[d.Name] = d.Effect
	}
	crossings := boundaryCrossings(t)
	gates := map[string]bool{}
	for c, at := range crossings {
		effect, known := effects[c.builtin]
		switch {
		case !known:
			t.Errorf("%s: %q crosses the boundary but names no builtin", at, c.builtin)
		case c.primitive == "enterGate":
			gates[c.builtin] = true
			if effect != Gated {
				t.Errorf("%s: %s takes the commit gate but is not declared Gated", at, c.builtin)
			}
		case effect != ImplementationOwned && effect != Gated:
			t.Errorf("%s: %s crosses the boundary itself but is not declared ImplementationOwned", at, c.builtin)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(effects)) {
		if effects[name] == Gated && !gates[name] {
			t.Errorf("%s is declared Gated but never takes the commit gate", name)
		}
	}
}

// An effect outside the store cannot be registered without saying whether it
// splits the slice or holds the gate.
func TestExternalEffectNamesItsBoundary(t *testing.T) {
	for _, tc := range []struct {
		effect   EffectPolicy
		boundary Boundary
		valid    bool
	}{
		{Transactional, 0, true}, {Gated, 0, true},
		{Transactional, HoldGate, false}, {Gated, SplitSlice, false},
		{Irreversible, 0, false}, {ImplementationOwned, 0, false},
		{Irreversible, SplitSlice, true}, {ImplementationOwned, HoldGate, true},
		{Irreversible, HoldGate + 1, false},
	} {
		d := testDescriptor("effect_probe")
		d.Determinism = Ambient
		d.Effect, d.Boundary = tc.effect, tc.boundary
		if _, err := NewRegistryFromDescriptors(config.DefaultCapabilities(), []Descriptor{d}); (err == nil) != tc.valid {
			t.Errorf("effect %d with boundary %d: err = %v, want valid = %t", tc.effect, tc.boundary, err, tc.valid)
		}
	}
}
