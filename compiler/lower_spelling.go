package compiler

import "github.com/MongooseMoo/barn/ir"

// sourceSpellings returns, for each variable of program, the spelling Toast's
// parser keeps for it: the one its grammar interns first (parser.y find_id),
// which names the variable in "Variable not found" errors and saved tasks.
// Identifiers are interned in source order, except that a loop, fork or except
// variable is interned after its statement's body and an optional scatter
// target after its default. Lowering declares variables in a different order
// (an assignment's value before its target), so slots keep that order and only
// the spelling comes from here.
func sourceSpellings(program *ir.Program) map[string]string {
	w := spellingWalker{spellings: make(map[string]string)}
	w.stmts(program.Statements)
	return w.spellings
}

type spellingWalker struct {
	spellings map[string]string
}

func (w *spellingWalker) name(name string) {
	if name == "" {
		return
	}
	key := canonicalIdentifier(name)
	if _, ok := w.spellings[key]; !ok {
		w.spellings[key] = name
	}
}

func (w *spellingWalker) stmts(stmts []ir.Stmt) {
	for _, stmt := range stmts {
		w.stmt(stmt)
	}
}

func (w *spellingWalker) exprs(exprs []ir.Expr) {
	for _, expr := range exprs {
		w.expr(expr)
	}
}

func (w *spellingWalker) stmt(stmt ir.Stmt) {
	switch n := stmt.(type) {
	case *ir.ExprStmt:
		w.expr(n.Expr)
	case *ir.IfStmt:
		w.expr(n.Condition)
		w.stmts(n.Body)
		for _, arm := range n.ElseIf {
			w.stmt(arm)
		}
		w.stmts(n.Else)
	case *ir.WhileStmt:
		w.expr(n.Condition)
		w.stmts(n.Body)
		w.name(n.Label)
	case *ir.CollectionLoopStmt:
		w.expr(n.Collection)
		w.stmts(n.Body)
		w.name(n.Value)
		w.name(n.Index)
		w.name(n.Label)
	case *ir.RangeLoopStmt:
		w.expr(n.Start)
		w.expr(n.End)
		w.stmts(n.Body)
		w.name(n.Value)
		w.name(n.Label)
	case *ir.BreakStmt:
		w.name(n.Label)
	case *ir.ContinueStmt:
		w.name(n.Label)
	case *ir.ReturnStmt:
		w.expr(n.Value)
	case *ir.TryStmt:
		w.stmts(n.Body)
		for _, handler := range n.Handlers {
			w.exprs(handler.Codes)
			w.stmts(handler.Body)
			w.name(handler.Variable)
		}
		if n.Finalizer != nil {
			w.stmts(n.Finalizer.Body)
		}
	case *ir.ForkStmt:
		w.expr(n.Delay)
		w.stmts(n.Body)
		w.name(n.VarName)
	}
}

func (w *spellingWalker) expr(expr ir.Expr) {
	switch n := expr.(type) {
	case *ir.IdentifierExpr:
		w.name(n.Name)
	case *ir.UnaryExpr:
		w.expr(n.Operand)
	case *ir.BinaryExpr:
		w.expr(n.Left)
		w.expr(n.Right)
	case *ir.TernaryExpr:
		w.expr(n.Condition)
		w.expr(n.ThenExpr)
		w.expr(n.ElseExpr)
	case *ir.IndexExpr:
		w.expr(n.Expr)
		w.expr(n.Index)
	case *ir.RangeExpr:
		w.expr(n.Expr)
		w.expr(n.Start)
		w.expr(n.End)
	case *ir.PropertyExpr:
		w.expr(n.Expr)
		w.expr(n.PropertyExpr)
	case *ir.VerbCallExpr:
		w.expr(n.Expr)
		w.expr(n.VerbExpr)
		w.exprs(n.Args)
	case *ir.BuiltinCallExpr:
		w.exprs(n.Args)
	case *ir.SpliceExpr:
		w.expr(n.Expr)
	case *ir.CatchExpr:
		w.expr(n.Expr)
		w.exprs(n.Codes)
		w.expr(n.Default)
	case *ir.AssignExpr:
		w.target(n.Target)
		w.expr(n.Value)
	case *ir.ListExpr:
		w.exprs(n.Elements)
	case *ir.ListRangeExpr:
		w.expr(n.Start)
		w.expr(n.End)
	case *ir.MapExpr:
		for _, pair := range n.Pairs {
			w.expr(pair.Key)
			w.expr(pair.Value)
		}
	}
}

func (w *spellingWalker) target(target ir.Target) {
	switch n := target.(type) {
	case *ir.VariableTarget:
		w.name(n.Name)
	case *ir.PropertyTarget:
		w.expr(n.Object)
		w.expr(n.NameExpr)
	case *ir.IndexTarget:
		w.target(n.Collection)
		w.expr(n.Index)
	case *ir.RangeTarget:
		w.target(n.Collection)
		w.expr(n.Start)
		w.expr(n.End)
	case *ir.DestructuringTarget:
		for _, binding := range n.Bindings {
			switch b := binding.(type) {
			case *ir.RequiredBinding:
				w.name(b.Name)
			case *ir.OptionalBinding:
				w.expr(b.Default)
				w.name(b.Name)
			case *ir.RestBinding:
				w.name(b.Name)
			}
		}
	}
}
