package compiler

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/ir"
	"github.com/MongooseMoo/barn/parser"
)

func TestDirectIRScatterBindingCount(t *testing.T) {
	pos := ir.Position{Line: 2, Column: 3, Offset: 13}
	for _, withRest := range []bool{false, true} {
		t.Run(fmt.Sprintf("rest=%t", withRest), func(t *testing.T) {
			for _, count := range []int{255, 256} {
				bindings := make([]ir.Binding, count)
				sourceTargets := make([]string, count)
				for i := range bindings {
					name := fmt.Sprintf("target%d", i)
					bindings[i] = &ir.RequiredBinding{Name: name}
					sourceTargets[i] = name
				}
				if withRest {
					bindings[count-1] = &ir.RestBinding{Name: "tail"}
					sourceTargets[count-1] = "@tail"
				}
				parsed, parseErr := parser.NewParser("{" + strings.Join(sourceTargets, ", ") + "} = args;").ParseProgram()
				program := &ir.Program{Statements: []ir.Stmt{&ir.ExprStmt{Expr: &ir.AssignExpr{
					Target: &ir.DestructuringTarget{Pos: pos, Bindings: bindings},
					Value:  &ir.IdentifierExpr{Name: "args"},
				}}}}
				if count == 255 {
					if parseErr != nil || parsed == nil {
						t.Fatalf("valid scatter failed to parse: %v", parseErr)
					}
					if compiled, err := newLowerer(nil).compileProgram(program); err != nil || compiled == nil {
						t.Fatalf("valid scatter failed to compile: %v", err)
					}
					continue
				}
				if parseErr == nil || parsed != nil || !strings.Contains(parseErr.Error(), "Too many targets in scattering assignment.") {
					t.Fatalf("oversized source scatter = %v, %v", parsed, parseErr)
				}
				var detail *ir.ValidationError
				if err := ir.Validate(program); !errors.As(err, &detail) || detail.Field != "Bindings" || detail.Position != pos {
					t.Fatalf("oversized scatter validation = %v, want Bindings error at %v", err, pos)
				}
				if compiled, err := newLowerer(nil).compileProgram(program); compiled != nil || !errors.Is(err, ir.ErrInvalidProgram) {
					t.Fatalf("oversized scatter compilation = %v, %v", compiled, err)
				}
			}
		})
	}
}
