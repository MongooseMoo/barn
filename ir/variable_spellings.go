package ir

import "strings"

// VariableSpellings returns, for each variable of program, the spelling Toast's
// parser keeps for it: the one its grammar interns first (parser.y find_id),
// which names the variable in "Variable not found" errors and saved tasks.
// Identifiers are interned in source order, except that a loop, fork or except
// variable is interned after its statement's body and an optional scatter
// target after its default. Lowering declares variables in a different order
// (an assignment's value before its target), so slots keep that order and only
// the spelling comes from here.
func VariableSpellings(program *Program) map[string]string {
	w := spellingWalker{spellings: make(map[string]string)}
	w.stmts(program.Statements)
	return w.spellings
}

// LastVariableUses indexes all mentions by the number of statements left
// after their final occurrence. A suffix of length n uses a variable iff its
// recorded position is less than n. Reuse the complete naming traversal so
// nested expressions, handlers, fork bodies and destructuring are included.
func LastVariableUses(stmts []Stmt) map[string]int {
	w := spellingWalker{last: make(map[string]int)}
	for i, s := range stmts {
		w.remaining = len(stmts) - i - 1
		w.stmt(s)
	}
	return w.last
}

// VariableMentions counts all references and assignments, including nested
// statements. A local whose every mention lies in a known straight-line
// sequence cannot escape through an enclosing loop, handler or fork.
func VariableMentions(stmts []Stmt) map[string]int {
	w := spellingWalker{counts: make(map[string]int)}
	w.stmts(stmts)
	return w.counts
}

type spellingWalker struct {
	counts    map[string]int
	last      map[string]int
	remaining int
	spellings map[string]string
}

func (w *spellingWalker) name(name string) {
	if name == "" {
		return
	}
	key := strings.ToUpper(name)
	if w.counts != nil {
		w.counts[key]++
		return
	}
	if w.last != nil {
		w.last[key] = w.remaining
		return
	}
	if _, ok := w.spellings[key]; !ok {
		w.spellings[key] = name
	}
}

func (w *spellingWalker) stmts(stmts []Stmt) {
	for _, stmt := range stmts {
		w.stmt(stmt)
	}
}

func (w *spellingWalker) exprs(exprs []Expr) {
	for _, expr := range exprs {
		w.expr(expr)
	}
}

func (w *spellingWalker) stmt(stmt Stmt) {
	switch n := stmt.(type) {
	case *ExprStmt:
		w.expr(n.Expr)
	case *IfStmt:
		w.expr(n.Condition)
		w.stmts(n.Body)
		for _, arm := range n.ElseIf {
			w.stmt(arm)
		}
		w.stmts(n.Else)
	case *WhileStmt:
		w.expr(n.Condition)
		w.stmts(n.Body)
		w.name(n.Label)
	case *CollectionLoopStmt:
		w.expr(n.Collection)
		w.stmts(n.Body)
		w.name(n.Value)
		w.name(n.Index)
		w.name(n.Label)
	case *RangeLoopStmt:
		w.expr(n.Start)
		w.expr(n.End)
		w.stmts(n.Body)
		w.name(n.Value)
		w.name(n.Label)
	case *BreakStmt:
		w.name(n.Label)
	case *ContinueStmt:
		w.name(n.Label)
	case *ReturnStmt:
		w.expr(n.Value)
	case *TryStmt:
		w.stmts(n.Body)
		for _, handler := range n.Handlers {
			w.exprs(handler.Codes)
			w.stmts(handler.Body)
			w.name(handler.Variable)
		}
		if n.Finalizer != nil {
			w.stmts(n.Finalizer.Body)
		}
	case *ForkStmt:
		w.expr(n.Delay)
		w.stmts(n.Body)
		w.name(n.VarName)
	}
}

func (w *spellingWalker) expr(expr Expr) {
	switch n := expr.(type) {
	case *IdentifierExpr:
		w.name(n.Name)
	case *UnaryExpr:
		w.expr(n.Operand)
	case *BinaryExpr:
		w.expr(n.Left)
		w.expr(n.Right)
	case *TernaryExpr:
		w.expr(n.Condition)
		w.expr(n.ThenExpr)
		w.expr(n.ElseExpr)
	case *IndexExpr:
		w.expr(n.Expr)
		w.expr(n.Index)
	case *RangeExpr:
		w.expr(n.Expr)
		w.expr(n.Start)
		w.expr(n.End)
	case *PropertyExpr:
		w.expr(n.Expr)
		w.expr(n.PropertyExpr)
	case *VerbCallExpr:
		w.expr(n.Expr)
		w.expr(n.VerbExpr)
		w.exprs(n.Args)
	case *BuiltinCallExpr:
		w.exprs(n.Args)
	case *SpliceExpr:
		w.expr(n.Expr)
	case *CatchExpr:
		w.expr(n.Expr)
		w.exprs(n.Codes)
		w.expr(n.Default)
	case *AssignExpr:
		w.target(n.Target)
		w.expr(n.Value)
	case *ListExpr:
		w.exprs(n.Elements)
	case *ListRangeExpr:
		w.expr(n.Start)
		w.expr(n.End)
	case *MapExpr:
		for _, pair := range n.Pairs {
			w.expr(pair.Key)
			w.expr(pair.Value)
		}
	}
}

func (w *spellingWalker) target(target Target) {
	switch n := target.(type) {
	case *VariableTarget:
		w.name(n.Name)
	case *PropertyTarget:
		w.expr(n.Object)
		w.expr(n.NameExpr)
	case *IndexTarget:
		w.target(n.Collection)
		w.expr(n.Index)
	case *RangeTarget:
		w.target(n.Collection)
		w.expr(n.Start)
		w.expr(n.End)
	case *DestructuringTarget:
		for _, binding := range n.Bindings {
			switch b := binding.(type) {
			case *RequiredBinding:
				w.name(b.Name)
			case *OptionalBinding:
				w.expr(b.Default)
				w.name(b.Name)
			case *RestBinding:
				w.name(b.Name)
			}
		}
	}
}
