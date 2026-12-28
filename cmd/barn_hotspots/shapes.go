package main

import (
	"fmt"
	"strings"

	"github.com/MongooseMoo/barn/ir"
	"github.com/MongooseMoo/barn/parser"
)

// shapeCensus groups statements, expressions and loops by the shape of their
// parsed code. Variables are always renamed by order of first use.
type shapeCensus struct {
	named, bare, expressions, loops patternSet
	unmatched                       int64
	unparsed                        int
}

func (c *census) shapes() *shapeCensus {
	out := &shapeCensus{named: patternSet{}, bare: patternSet{}, expressions: patternSet{}, loops: patternSet{}}
	for _, p := range c.programs {
		lines := map[int]int64{}
		for i := range p.Code {
			if n := p.Code[i].nanos; n != 0 {
				lines[p.Code[i].Line] += n
			}
		}
		if len(lines) == 0 {
			continue
		}
		tree, err := parser.NewParser(strings.Join(p.Source, "\n")).ParseProgram()
		if err != nil {
			out.unparsed++
			for _, n := range lines {
				out.unmatched += n
			}
			continue
		}
		v := &shapeVisitor{out: out, p: p, lines: lines, used: map[int]bool{}}
		v.block(tree.Statements)
		for line, n := range lines {
			if !v.used[line] {
				out.unmatched += n
			}
		}
	}
	return out
}

type shapeVisitor struct {
	out   *shapeCensus
	p     *program
	lines map[int]int64
	used  map[int]bool
}

// block visits statements and returns the time of their lines.
func (v *shapeVisitor) block(body []ir.Stmt) int64 {
	var nanos int64
	for _, s := range body {
		nanos += v.statement(s)
	}
	return nanos
}

func (v *shapeVisitor) statement(s ir.Stmt) int64 {
	line := s.Position().Line
	var own int64
	if !v.used[line] {
		v.used[line] = true
		own = v.lines[line]
	}
	example := fmt.Sprintf("%s:%d  %s", v.p.name(), line, v.p.sourceLine(line))
	v.out.named.add((&shaper{names: true}).header(s), v.p.name(), example, own)
	bare := (&shaper{}).header(s)
	v.out.bare.add(bare, v.p.name(), example, own)
	if own != 0 {
		seen := map[string]bool{}
		each(s, func(e ir.Expr) {
			sh := &shaper{names: true}
			text := sh.expr(e)
			if sh.nodes >= 3 && !seen[text] {
				seen[text] = true
				v.out.expressions.add(text, v.p.name(), example, own)
			}
		})
	}
	nanos, loop := own, false
	switch s := s.(type) {
	case *ir.IfStmt:
		nanos += v.block(s.Body)
		for _, arm := range s.ElseIf {
			nanos += v.statement(arm)
		}
		nanos += v.block(s.Else)
	case *ir.WhileStmt:
		nanos, loop = nanos+v.block(s.Body), true
	case *ir.CollectionLoopStmt:
		nanos, loop = nanos+v.block(s.Body), true
	case *ir.RangeLoopStmt:
		nanos, loop = nanos+v.block(s.Body), true
	case *ir.TryStmt:
		nanos += v.block(s.Body)
		for _, h := range s.Handlers {
			nanos += v.block(h.Body)
		}
		if s.Finalizer != nil {
			nanos += v.block(s.Finalizer.Body)
		}
	case *ir.ForkStmt:
		nanos += v.block(s.Body)
	}
	if loop {
		v.out.loops.add(bare, v.p.name(), example, nanos)
	}
	return nanos
}

// shaper writes code with its variables renamed, and without names set, its
// properties and verbs too. Constants keep only their type.
type shaper struct {
	names bool
	vars  map[string]string
	nodes int
}

func (s *shaper) variable(name string) string {
	switch name = strings.ToLower(name); name {
	case "this", "player", "caller", "args", "verb":
		return name
	}
	if s.vars == nil {
		s.vars = map[string]string{}
	}
	if s.vars[name] == "" {
		s.vars[name] = fmt.Sprintf("v%d", len(s.vars)+1)
	}
	return s.vars[name]
}

func (s *shaper) label(name string, computed ir.Expr, bare string) string {
	switch {
	case computed != nil:
		return "(" + s.expr(computed) + ")"
	case s.names:
		return name
	}
	return bare
}

func (s *shaper) list(exprs []ir.Expr) string {
	parts := make([]string, len(exprs))
	for i, e := range exprs {
		parts[i] = s.expr(e)
	}
	return strings.Join(parts, ", ")
}

func (s *shaper) header(stmt ir.Stmt) string {
	switch n := stmt.(type) {
	case *ir.ExprStmt:
		return s.expr(n.Expr) + ";"
	case *ir.IfStmt:
		return "if (" + s.expr(n.Condition) + ")"
	case *ir.WhileStmt:
		return "while (" + s.expr(n.Condition) + ")"
	case *ir.CollectionLoopStmt:
		names := s.variable(n.Value)
		if n.Index != "" {
			names += ", " + s.variable(n.Index)
		}
		return "for " + names + " in (" + s.expr(n.Collection) + ")"
	case *ir.RangeLoopStmt:
		return "for " + s.variable(n.Value) + " in [" + s.expr(n.Start) + ".." + s.expr(n.End) + "]"
	case *ir.ReturnStmt:
		if n.Value == nil {
			return "return;"
		}
		return "return " + s.expr(n.Value) + ";"
	case *ir.ForkStmt:
		return "fork (" + s.expr(n.Delay) + ")"
	}
	return strings.TrimPrefix(fmt.Sprintf("%T", stmt), "*ir.")
}

var operators = map[ir.BinaryOperator]string{
	ir.BinaryAdd: "+", ir.BinarySubtract: "-", ir.BinaryMultiply: "*", ir.BinaryDivide: "/", ir.BinaryModulo: "%",
	ir.BinaryPower: "^", ir.BinaryEqual: "==", ir.BinaryNotEqual: "!=", ir.BinaryLess: "<", ir.BinaryLessEqual: "<=",
	ir.BinaryGreater: ">", ir.BinaryGreaterEqual: ">=", ir.BinaryIn: "in", ir.BinaryAnd: "&&", ir.BinaryOr: "||",
}

func (s *shaper) expr(e ir.Expr) string {
	s.nodes++
	switch n := e.(type) {
	case nil:
		return ""
	case *ir.LiteralExpr:
		return [...]string{"INT", "FLOAT", "STR", "BOOL", "OBJ", "ERR"}[n.Kind]
	case *ir.IdentifierExpr:
		return s.variable(n.Name)
	case *ir.UnaryExpr:
		return map[ir.UnaryOperator]string{ir.UnaryNegate: "-", ir.UnaryNot: "!", ir.UnaryBitwiseNot: "~"}[n.Operator] + s.expr(n.Operand)
	case *ir.BinaryExpr:
		op := operators[n.Operator]
		if op == "" {
			op = n.Operator.String()
		}
		return "(" + s.expr(n.Left) + " " + op + " " + s.expr(n.Right) + ")"
	case *ir.TernaryExpr:
		return "(" + s.expr(n.Condition) + " ? " + s.expr(n.ThenExpr) + " | " + s.expr(n.ElseExpr) + ")"
	case *ir.IndexBoundaryExpr:
		if n.Boundary == ir.IndexFirst {
			return "^"
		}
		return "$"
	case *ir.IndexExpr:
		return s.expr(n.Expr) + "[" + s.expr(n.Index) + "]"
	case *ir.RangeExpr:
		return s.expr(n.Expr) + "[" + s.expr(n.Start) + ".." + s.expr(n.End) + "]"
	case *ir.PropertyExpr:
		return s.expr(n.Expr) + "." + s.label(n.Property, n.PropertyExpr, "PROP")
	case *ir.VerbCallExpr:
		return s.expr(n.Expr) + ":" + s.label(n.Verb, n.VerbExpr, "VERB") + "(" + s.list(n.Args) + ")"
	case *ir.BuiltinCallExpr:
		return n.Name + "(" + s.list(n.Args) + ")"
	case *ir.SpliceExpr:
		return "@" + s.expr(n.Expr)
	case *ir.CatchExpr:
		return "`" + s.expr(n.Expr) + " ! " + s.list(n.Codes) + " => " + s.expr(n.Default) + "'"
	case *ir.AssignExpr:
		value := s.expr(n.Value)
		return s.target(n.Target) + " = " + value
	case *ir.ListExpr:
		return "{" + s.list(n.Elements) + "}"
	case *ir.ListRangeExpr:
		return "{" + s.expr(n.Start) + ".." + s.expr(n.End) + "}"
	case *ir.MapExpr:
		return fmt.Sprintf("[map of %d]", len(n.Pairs))
	}
	return fmt.Sprintf("%T", e)
}

func (s *shaper) target(t ir.Target) string {
	switch n := t.(type) {
	case *ir.VariableTarget:
		return s.variable(n.Name)
	case *ir.PropertyTarget:
		return s.expr(n.Object) + "." + s.label(n.Name, n.NameExpr, "PROP")
	case *ir.IndexTarget:
		return s.target(n.Collection) + "[" + s.expr(n.Index) + "]"
	case *ir.RangeTarget:
		return s.target(n.Collection) + "[" + s.expr(n.Start) + ".." + s.expr(n.End) + "]"
	case *ir.DestructuringTarget:
		return fmt.Sprintf("{%d names}", len(n.Bindings))
	}
	return fmt.Sprintf("%T", t)
}

// each calls f for every expression in a statement's own line.
func each(stmt ir.Stmt, f func(ir.Expr)) {
	var walk func(...ir.Expr)
	var target func(ir.Target)
	walk = func(exprs ...ir.Expr) {
		for _, e := range exprs {
			if e == nil {
				continue
			}
			f(e)
			switch n := e.(type) {
			case *ir.UnaryExpr:
				walk(n.Operand)
			case *ir.BinaryExpr:
				walk(n.Left, n.Right)
			case *ir.TernaryExpr:
				walk(n.Condition, n.ThenExpr, n.ElseExpr)
			case *ir.IndexExpr:
				walk(n.Expr, n.Index)
			case *ir.RangeExpr:
				walk(n.Expr, n.Start, n.End)
			case *ir.PropertyExpr:
				walk(n.Expr, n.PropertyExpr)
			case *ir.VerbCallExpr:
				walk(n.Expr, n.VerbExpr)
				walk(n.Args...)
			case *ir.BuiltinCallExpr:
				walk(n.Args...)
			case *ir.SpliceExpr:
				walk(n.Expr)
			case *ir.CatchExpr:
				walk(n.Expr, n.Default)
				walk(n.Codes...)
			case *ir.AssignExpr:
				walk(n.Value)
				target(n.Target)
			case *ir.ListExpr:
				walk(n.Elements...)
			case *ir.ListRangeExpr:
				walk(n.Start, n.End)
			case *ir.MapExpr:
				for _, pair := range n.Pairs {
					walk(pair.Key, pair.Value)
				}
			}
		}
	}
	target = func(t ir.Target) {
		switch n := t.(type) {
		case *ir.PropertyTarget:
			walk(n.Object, n.NameExpr)
		case *ir.IndexTarget:
			target(n.Collection)
			walk(n.Index)
		case *ir.RangeTarget:
			target(n.Collection)
			walk(n.Start, n.End)
		}
	}
	switch n := stmt.(type) {
	case *ir.ExprStmt:
		walk(n.Expr)
	case *ir.IfStmt:
		walk(n.Condition)
	case *ir.WhileStmt:
		walk(n.Condition)
	case *ir.CollectionLoopStmt:
		walk(n.Collection)
	case *ir.RangeLoopStmt:
		walk(n.Start, n.End)
	case *ir.ReturnStmt:
		walk(n.Value)
	case *ir.ForkStmt:
		walk(n.Delay)
	}
}
