package ir

import (
	"errors"
	"testing"
)

func TestValidationTraversesContainerChildrenInFieldOrder(t *testing.T) {
	bad := func(line int) Expr { return &IdentifierExpr{Pos: Position{Line: line}} }
	badBody := func(line int) []Stmt { return []Stmt{&ExprStmt{Expr: bad(line)}} }
	condition := &LiteralExpr{Kind: LiteralInt}
	for _, node := range []Node{
		&MapExpr{Pairs: []MapPair{{Key: bad(1), Value: bad(2)}, {Key: bad(3), Value: bad(4)}}},
		&TryStmt{Handlers: []ExceptionHandler{
			{Codes: []Expr{bad(1)}, Body: []Stmt{&ReturnStmt{Value: bad(2)}}},
			{Codes: []Expr{bad(3)}},
		}, Finalizer: &Finalizer{Body: []Stmt{&ReturnStmt{Value: bad(4)}}}},
		&IfStmt{
			Condition: condition,
			Body:      badBody(1),
			ElseIf:    []*IfStmt{{Condition: bad(2)}},
			Else:      badBody(3),
		},
		&IfStmt{
			Condition: condition,
			ElseIf:    []*IfStmt{{Condition: bad(1), Body: badBody(2)}, {Condition: bad(3)}},
			Else:      badBody(4),
		},
	} {
		var diagnostic *ValidationError
		if err := ValidateNode(node); !errors.As(err, &diagnostic) || diagnostic.Field != "Name" || diagnostic.Position.Line != 1 {
			t.Fatalf("%T validation returned %v at %+v, want first invalid name on line 1", node, err, diagnostic)
		}
	}
}

func TestElseIfSharesNestingDepthWithFirstArm(t *testing.T) {
	condition := &LiteralExpr{Kind: LiteralInt}
	body := []Stmt{&EmptyStmt{}}
	arm := &IfStmt{Condition: condition, Body: body}
	for _, full := range []bool{true, false} {
		statement := &IfStmt{Condition: condition, Body: body, ElseIf: []*IfStmt{arm}}
		if err := validateGraph([]validationItem{{statement, MaxNestingDepth - 1}}, full); err != nil {
			t.Fatalf("sibling branch (full=%t): %v", full, err)
		}
		statement.ElseIf = nil
		statement.Else = []Stmt{arm}
		if err := validateGraph([]validationItem{{statement, MaxNestingDepth - 1}}, full); !errors.Is(err, ErrMaxNestingDepth) {
			t.Fatalf("nested branch (full=%t) = %v, want ErrMaxNestingDepth", full, err)
		}
	}
}

func TestValidateVisitsElseIfChildren(t *testing.T) {
	condition := &LiteralExpr{Kind: LiteralInt}
	bad := &IdentifierExpr{Pos: Position{Line: 4, Column: 8, Offset: 30}}
	for _, tc := range []struct {
		name string
		arm  *IfStmt
	}{
		{"condition", &IfStmt{Condition: bad}},
		{"body", &IfStmt{Condition: condition, Body: []Stmt{&ReturnStmt{Value: bad}}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			program := &Program{Statements: []Stmt{&IfStmt{Condition: condition, ElseIf: []*IfStmt{tc.arm}}}}
			err := Validate(program)
			var diagnostic *ValidationError
			if !errors.As(err, &diagnostic) || diagnostic.Field != "Name" || diagnostic.Position != bad.Pos {
				t.Fatalf("Validate returned %v at %+v, want missing name at %+v", err, diagnostic, bad.Pos)
			}
		})
	}

	var expression Expr = condition
	for range MaxNestingDepth + 1 {
		expression = &UnaryExpr{Operator: UnaryNot, Operand: expression}
	}
	program := &Program{Statements: []Stmt{&IfStmt{Condition: condition, ElseIf: []*IfStmt{{Condition: expression}}}}}
	for _, validate := range []func(*Program) error{Validate, ValidateNesting} {
		if err := validate(program); !errors.Is(err, ErrMaxNestingDepth) {
			t.Fatalf("deep elseif condition returned %v, want ErrMaxNestingDepth", err)
		}
	}
}

func TestValidateEverySemanticFamily(t *testing.T) {
	lit := &LiteralExpr{Kind: LiteralInt}
	variable := &VariableTarget{Name: "a"}
	nodes := []Node{
		lit, &LiteralExpr{Kind: LiteralFloat}, &LiteralExpr{Kind: LiteralString},
		&LiteralExpr{Kind: LiteralBool}, &LiteralExpr{Kind: LiteralObj}, &LiteralExpr{Kind: LiteralErr, ErrorName: "E_TYPE"},
		&IdentifierExpr{Name: "a"}, &UnaryExpr{Operand: lit}, &BinaryExpr{Left: lit, Right: lit},
		&TernaryExpr{Condition: lit, ThenExpr: lit, ElseExpr: lit}, &IndexBoundaryExpr{Boundary: IndexFirst},
		&IndexBoundaryExpr{Boundary: IndexLast}, &IndexExpr{Expr: lit, Index: lit},
		&RangeExpr{Expr: lit, Start: lit, End: lit}, &PropertyExpr{Expr: lit, Property: "p"},
		&PropertyExpr{Expr: lit, PropertyExpr: lit}, &VerbCallExpr{Expr: lit, Verb: "v", Args: []Expr{lit}},
		&VerbCallExpr{Expr: lit, VerbExpr: lit}, &BuiltinCallExpr{Name: "f", Args: []Expr{lit}},
		&SpliceExpr{Expr: lit}, &CatchExpr{Expr: lit, IsAny: true}, &CatchExpr{Expr: lit, Codes: []Expr{lit}, Default: lit},
		&AssignExpr{Target: variable, Value: lit}, &ListExpr{}, &ListExpr{Elements: []Expr{lit}},
		&ListRangeExpr{Start: lit, End: lit}, &MapExpr{}, &MapExpr{Pairs: []MapPair{{Key: lit, Value: lit}}},
		variable, &PropertyTarget{Object: lit, Name: "p"}, &PropertyTarget{Object: lit, NameExpr: lit},
		&IndexTarget{Collection: variable, Index: lit}, &RangeTarget{Collection: variable, Start: lit, End: lit},
		&DestructuringTarget{}, &DestructuringTarget{Bindings: []Binding{&RequiredBinding{Name: "a"}, &OptionalBinding{Name: "b"}, &RestBinding{Name: "c"}}},
		&RequiredBinding{Name: "a"}, &OptionalBinding{Name: "a"}, &OptionalBinding{Name: "a", Default: lit}, &RestBinding{Name: "a"},
		&EmptyStmt{}, &ExprStmt{Expr: lit}, &IfStmt{Condition: lit}, &WhileStmt{Condition: lit},
		&CollectionLoopStmt{Value: "a", Collection: lit}, &RangeLoopStmt{Value: "a", Start: lit, End: lit},
		&BreakStmt{}, &ContinueStmt{}, &ReturnStmt{}, &ReturnStmt{Value: lit},
		&TryStmt{Handlers: []ExceptionHandler{{IsAny: true}}}, &TryStmt{Finalizer: &Finalizer{}},
		&TryStmt{Handlers: []ExceptionHandler{{Codes: []Expr{lit}}}, Finalizer: &Finalizer{}}, &ForkStmt{Delay: lit},
	}
	for _, node := range nodes {
		if err := ValidateNode(node); err != nil {
			t.Errorf("%T: %v", node, err)
		}
	}
	for op := BinaryAdd; op <= BinaryShiftRight; op++ {
		if err := ValidateNode(&BinaryExpr{Left: lit, Right: lit, Operator: op}); err != nil {
			t.Error(err)
		}
	}
	for op := UnaryNegate; op <= UnaryBitwiseNot; op++ {
		if err := ValidateNode(&UnaryExpr{Operand: lit, Operator: op}); err != nil {
			t.Error(err)
		}
	}
}

func TestValidateBoundsCyclesAndPreservesPosition(t *testing.T) {
	cycle := &UnaryExpr{}
	cycle.Operand = cycle
	if err := ValidateNode(cycle); !errors.Is(err, ErrMaxNestingDepth) {
		t.Fatalf("cycle: %v", err)
	}
	program := &Program{Statements: make([]Stmt, 4096)}
	for i := range program.Statements {
		program.Statements[i] = &EmptyStmt{}
	}
	if err := Validate(program); err != nil {
		t.Fatal(err)
	}
	pos := Position{Line: 7, Column: 9, Offset: 30}
	program.Statements[4095] = &ReturnStmt{Value: &UnaryExpr{Pos: pos}}
	var shape *ValidationError
	if err := Validate(program); !errors.As(err, &shape) || shape.Position != pos || shape.Field != "Operand" {
		t.Fatalf("position error: %#v (%v)", shape, err)
	}
	for _, node := range []Node{nil, (*ReturnStmt)(nil)} {
		if err := ValidateNode(node); !errors.Is(err, ErrInvalidProgram) {
			t.Fatalf("nil node: %v", err)
		}
	}
}
