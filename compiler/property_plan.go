package compiler

import (
	"github.com/MongooseMoo/barn/internal/slotop"
	"github.com/MongooseMoo/barn/ir"
	"github.com/MongooseMoo/barn/types"
)

// Plans do not change code layout, evaluation, exception sites or tick costs.
// Only observations whose inputs are already available at the property fetch
// qualify. A nested expression that can run user code uses the ordinary path.
func (c *lowerer) operand(e ir.Expr) (slotop.Operand, bool) {
	switch n := e.(type) {
	case *ir.IdentifierExpr:
		i, ok := c.variables[canonicalIdentifier(n.Name)]
		return slotop.Operand{Slot: i + 1}, ok
	case *ir.LiteralExpr:
		v, err := valueFromLiteral(n)
		return slotop.Operand{Value: v}, err == nil && n.Kind != ir.LiteralFloat
	case *ir.ListExpr:
		items := make([]types.Value, 0, len(n.Elements))
		for _, e := range n.Elements {
			lit, ok := e.(*ir.LiteralExpr)
			if !ok || lit.Kind == ir.LiteralFloat {
				return slotop.Operand{}, false
			}
			v, err := valueFromLiteral(lit)
			if err != nil {
				return slotop.Operand{}, false
			}
			items = append(items, v)
		}
		return slotop.Operand{Value: types.NewList(items)}, true
	}
	return slotop.Operand{}, false
}

func (c *lowerer) plan(n ir.Node, p slotop.Plan, args ...ir.Expr) *slotop.Plan {
	if p.Kind == slotop.Invalid {
		return nil
	}
	for i, e := range args {
		op, ok := c.operand(e)
		if !ok {
			return nil
		}
		if i == 0 {
			p.Arg = op
		} else {
			p.Second = op
		}
	}
	if c.privateUses == nil {
		c.privateUses = make(map[ir.Node]*slotop.Plan)
	}
	c.privateUses[n] = &p
	return &p
}

func (c *lowerer) emitPropertyPlan(n ir.Node) {
	if p := c.privateUses[n]; p != nil {
		if c.program.PropertyUses == nil {
			c.program.PropertyUses = make(map[int]*slotop.Plan)
		}
		c.program.PropertyUses[c.currentOffset()] = p
	}
}

func (c *lowerer) planNestedRead(n *ir.IndexExpr) {
	i, ok := n.Expr.(*ir.IndexExpr)
	if !ok {
		return
	}
	p, ok := i.Expr.(*ir.PropertyExpr)
	if !ok || p.Property == "" {
		return
	}
	c.plan(p, slotop.Plan{Kind: slotop.NestedRead}, i.Index, n.Index)
}

// planPresence plans the property read of maphaskey(x.p, k, c) or typeof(x.p).
func (c *lowerer) planPresence(n *ir.BuiltinCallExpr, id int) {
	if len(n.Args) == 1 && canonicalIdentifier(n.Name) == "TYPEOF" {
		if p, ok := n.Args[0].(*ir.PropertyExpr); ok {
			c.plan(p, slotop.Plan{Kind: slotop.Type, Builtin: id + 1})
		}
		return
	}
	if len(n.Args) != 3 || canonicalIdentifier(n.Name) != "MAPHASKEY" {
		return
	}
	if p, ok := n.Args[0].(*ir.PropertyExpr); ok {
		c.plan(p, slotop.Plan{Kind: slotop.Presence, Builtin: id + 1}, n.Args[1:]...)
	}
}

// planLookup plans the property read of x.p:get(key, default). Which verb that
// calls is known only when it runs, so the VM follows the plan only when the
// verb's program is an EntryLookup. Nothing between the read and the call may
// run other code, which could change the verb or the map's prototype.
func (c *lowerer) planLookup(n *ir.VerbCallExpr) *slotop.Plan {
	p, ok := n.Expr.(*ir.PropertyExpr)
	if !ok || p.Property == "" || canonicalIdentifier(n.Verb) != "GET" || len(n.Args) != 2 || !runsNoCode(n.Args[1]) {
		return nil
	}
	return c.plan(p, slotop.Plan{Kind: slotop.Lookup, Builtin: c.registry["MAPHASKEY"] + 1, Typeof: c.registry["TYPEOF"] + 1}, n.Args[0])
}

// runsNoCode reports whether e can neither call anything nor assign anything.
func runsNoCode(e ir.Expr) bool {
	switch n := e.(type) {
	case *ir.LiteralExpr, *ir.IdentifierExpr:
		return true
	case *ir.PropertyExpr:
		return n.Property != "" && runsNoCode(n.Expr)
	case *ir.ListExpr:
		for _, item := range n.Elements {
			if !runsNoCode(item) {
				return false
			}
		}
		return true
	case *ir.MapExpr:
		return len(n.Pairs) == 0
	}
	return false
}

// isEntryLookup recognizes a verb body that starts, after any comments, with
//
//	{k, d} = args;
//	if (typeof(k) != LIST)
//	  return maphaskey(this, k) ? this[k] | d;
//	endif
//
// or with the same return outside an if. Whatever follows does not run for a
// key that is not a list.
func isEntryLookup(stmts []ir.Stmt) bool {
	next := func() ir.Stmt {
		for len(stmts) > 0 {
			s := stmts[0]
			stmts = stmts[1:]
			if e, ok := s.(*ir.ExprStmt); ok {
				if _, comment := e.Expr.(*ir.LiteralExpr); comment {
					continue
				}
			}
			return s
		}
		return nil
	}
	is := func(e ir.Expr, name string) bool {
		id, ok := e.(*ir.IdentifierExpr)
		return ok && canonicalIdentifier(id.Name) == name
	}
	a := plainAssignment(next())
	if a == nil || !is(a.Value, "ARGS") {
		return false
	}
	t, ok := a.Target.(*ir.DestructuringTarget)
	if !ok || len(t.Bindings) != 2 {
		return false
	}
	first, ok1 := t.Bindings[0].(*ir.RequiredBinding)
	second, ok2 := t.Bindings[1].(*ir.RequiredBinding)
	if !ok1 || !ok2 {
		return false
	}
	key, def := canonicalIdentifier(first.Name), canonicalIdentifier(second.Name)
	if key == def {
		return false
	}
	for _, name := range []string{key, def} {
		if name == "THIS" || name == "LIST" {
			return false
		}
	}
	s := next()
	if branch, ok := s.(*ir.IfStmt); ok {
		test, ok := branch.Condition.(*ir.BinaryExpr)
		if !ok || test.Operator != ir.BinaryNotEqual || !is(test.Right, "LIST") {
			return false
		}
		call, ok := test.Left.(*ir.BuiltinCallExpr)
		if !ok || canonicalIdentifier(call.Name) != "TYPEOF" || len(call.Args) != 1 || !is(call.Args[0], key) || len(branch.Body) != 1 {
			return false
		}
		s = branch.Body[0]
	}
	ret, ok := s.(*ir.ReturnStmt)
	if !ok {
		return false
	}
	choice, ok := ret.Value.(*ir.TernaryExpr)
	if !ok || !is(choice.ElseExpr, def) {
		return false
	}
	call, ok := choice.Condition.(*ir.BuiltinCallExpr)
	if !ok || canonicalIdentifier(call.Name) != "MAPHASKEY" || len(call.Args) != 2 || !is(call.Args[0], "THIS") || !is(call.Args[1], key) {
		return false
	}
	read, ok := choice.ThenExpr.(*ir.IndexExpr)
	return ok && is(read.Expr, "THIS") && is(read.Index, key)
}

// planCondition plans the property reads of e, of which only the truth is used.
func (c *lowerer) planCondition(e ir.Expr) {
	for {
		u, ok := e.(*ir.UnaryExpr)
		if !ok || u.Operator != ir.UnaryNot {
			break
		}
		e = u.Operand
	}
	if p, ok := e.(*ir.PropertyExpr); ok {
		c.plan(p, slotop.Plan{Kind: slotop.Truth})
		return
	}
	b, ok := e.(*ir.BinaryExpr)
	if !ok {
		return
	}
	if b.Operator == ir.BinaryAnd || b.Operator == ir.BinaryOr {
		c.planCondition(b.Left)
		c.planCondition(b.Right)
		return
	}
	if b.Operator == ir.BinaryIn {
		if p, ok := b.Right.(*ir.PropertyExpr); ok {
			c.plan(p, slotop.Plan{Kind: slotop.Member})
		}
		return
	}
	c.planComparison(b)
}

// planComparison plans a comparison of a property. Its value is 0 or 1, so it
// depends on the answer alone wherever it stands.
func (c *lowerer) planComparison(b *ir.BinaryExpr) {
	hint := slotop.Plan{Kind: slotop.Compare}
	switch b.Operator {
	case ir.BinaryEqual:
		hint.Compare = slotop.EQ
	case ir.BinaryNotEqual:
		hint.Compare = slotop.NE
	case ir.BinaryLess:
		hint.Compare = slotop.LT
	case ir.BinaryLessEqual:
		hint.Compare = slotop.LE
	case ir.BinaryGreater:
		hint.Compare = slotop.GT
	case ir.BinaryGreaterEqual:
		hint.Compare = slotop.GE
	default:
		return
	}
	left, arg := b.Left, b.Right
	reversed := false
	switch left.(type) {
	case *ir.LiteralExpr, *ir.IdentifierExpr:
		left, arg = arg, left
		reversed = true
		hint.Compare = [...]slotop.Comparison{slotop.EQ, slotop.NE, slotop.GT, slotop.GE, slotop.LT, slotop.LE}[hint.Compare]
	}
	if call, ok := left.(*ir.BuiltinCallExpr); ok && len(call.Args) == 1 && canonicalIdentifier(call.Name) == "LENGTH" {
		hint.Kind = slotop.Length
		hint.Builtin = c.registry["LENGTH"] + 1
		left = call.Args[0]
	}
	if p, ok := left.(*ir.PropertyExpr); ok {
		// The left operand was evaluated before the receiver. Do not
		// reread it if computing the receiver could have changed it.
		if reversed {
			switch p.Expr.(type) {
			case *ir.LiteralExpr, *ir.IdentifierExpr:
			default:
				return
			}
		}
		c.plan(p, hint, arg)
	}
}
func sameReceiver(a, b ir.Expr) bool {
	switch l := a.(type) {
	case *ir.IdentifierExpr:
		r, ok := b.(*ir.IdentifierExpr)
		return ok && canonicalIdentifier(l.Name) == canonicalIdentifier(r.Name)
	case *ir.LiteralExpr:
		r, ok := b.(*ir.LiteralExpr)
		return ok && l.Kind == ir.LiteralObj && r.Kind == ir.LiteralObj && l.ObjID == r.ObjID
	}
	return false
}
func sameSlot(t *ir.PropertyTarget, p *ir.PropertyExpr) bool {
	if !sameReceiver(t.Object, p.Expr) {
		return false
	}
	if t.Name == "" {
		return p.Property == "" && plannedName(t.NameExpr) && plannedName(p.PropertyExpr) && sameReceiver(t.NameExpr, p.PropertyExpr)
	}
	return canonicalIdentifier(t.Name) == canonicalIdentifier(p.Property)
}

// plannedName reports whether the computed name of x.(name) is a local, which
// runs no code. The store finds the slot by the name each instruction pops, so
// a local rebound between the read and the write only loses the plan.
func plannedName(name ir.Expr) bool {
	_, ok := name.(*ir.IdentifierExpr)
	return ok
}
func (c *lowerer) planDiscarded(expr ir.Expr) *slotop.Plan {
	a, ok := expr.(*ir.AssignExpr)
	if !ok {
		return nil
	}
	if p := c.aliasEnds[a]; p != nil {
		return p
	}
	if i, ok := a.Target.(*ir.IndexTarget); ok {
		if j, ok := i.Collection.(*ir.IndexTarget); ok {
			if p, ok := j.Collection.(*ir.PropertyTarget); ok && p.Name != "" {
				return c.plan(p, slotop.Plan{Kind: slotop.NestedSet}, j.Index, i.Index)
			}
		}
		return nil
	}
	t, ok := a.Target.(*ir.PropertyTarget)
	if !ok || t.Name == "" && !plannedName(t.NameExpr) {
		return nil
	}
	var base ir.Expr
	var args []ir.Expr
	var p slotop.Plan
	switch n := a.Value.(type) {
	case *ir.BinaryExpr:
		switch n.Operator {
		case ir.BinaryAdd:
			p.Kind = slotop.Add
		case ir.BinarySubtract:
			p.Kind = slotop.Subtract
		default:
			return nil
		}
		base = n.Left
		args = []ir.Expr{n.Right}
		if p.Kind == slotop.Add {
			if _, right := n.Right.(*ir.PropertyExpr); right {
				base, args = n.Right, []ir.Expr{n.Left}
			}
		}
	case *ir.BuiltinCallExpr:
		if len(n.Args) != 2 {
			return nil
		}
		name := canonicalIdentifier(n.Name)
		switch name {
		case "SETADD":
			p.Kind = slotop.SetAdd
		case "SETREMOVE":
			p.Kind = slotop.SetRemove
		case "MAPDELETE":
			p.Kind = slotop.Delete
		default:
			return nil
		}
		base = n.Args[0]
		args = n.Args[1:]
		p.Builtin = c.registry[name] + 1
	case *ir.ListExpr:
		if len(n.Elements) < 2 {
			return nil
		}
		first, ok := n.Elements[0].(*ir.SpliceExpr)
		if !ok {
			return nil
		}
		base = first.Expr
		p.Kind = slotop.Append
	case *ir.RangeExpr:
		keep := trimKeep(n)
		if keep == nil {
			return nil
		}
		base, args = n.Expr, []ir.Expr{keep}
		p.Kind = slotop.Trim
	default:
		return nil
	}
	prop, ok := base.(*ir.PropertyExpr)
	if !ok || !sameSlot(t, prop) {
		return nil
	}
	return c.plan(prop, p, args...)
}

// trimKeep returns K of x[($ - K) + 1..$], the last K elements of x, or nil
// for any other range.
func trimKeep(n *ir.RangeExpr) ir.Expr {
	last := func(e ir.Expr) bool {
		b, ok := e.(*ir.IndexBoundaryExpr)
		return ok && b.Boundary == ir.IndexLast
	}
	next, ok := n.Start.(*ir.BinaryExpr)
	if !ok || next.Operator != ir.BinaryAdd || !last(n.End) {
		return nil
	}
	if one, ok := next.Right.(*ir.LiteralExpr); !ok || one.Kind != ir.LiteralInt || one.IntValue != 1 {
		return nil
	}
	from, ok := next.Left.(*ir.BinaryExpr)
	if !ok || from.Operator != ir.BinarySubtract || !last(from.Left) {
		return nil
	}
	return from.Right
}

func plainAssignment(s ir.Stmt) *ir.AssignExpr {
	if stmt, ok := s.(*ir.ExprStmt); ok {
		a, _ := stmt.Expr.(*ir.AssignExpr)
		return a
	}
	return nil
}

// Prove a straight-line alias lifetime ending in a single writeback. Range
// bounds, unrecognized uses and any subsequent mention make it a whole read.
// The original key's value is retained even when the RHS is a blind overwrite.
func (c *lowerer) planAlias(stmts []ir.Stmt, nested bool) {
	original := stmts
	a := plainAssignment(stmts[0])
	if a == nil {
		return
	}
	p, ok := a.Value.(*ir.PropertyExpr)
	if !ok || p.Property == "" {
		return
	}
	local, ok := a.Target.(*ir.VariableTarget)
	if !ok {
		return
	}
	name := canonicalIdentifier(local.Name)
	isLocal := func(e ir.Expr) bool {
		id, ok := e.(*ir.IdentifierExpr)
		return ok && canonicalIdentifier(id.Name) == name
	}
	var key ir.Expr
	var hint slotop.Plan
	var writeback *ir.AssignExpr
	var tail []ir.Stmt
	usesAlias := func(tail []ir.Stmt) bool {
		if len(tail) == 0 {
			return false
		}
		_, escapes := ir.VariableSpellings(&ir.Program{Statements: tail})[name]
		return escapes
	}
	// A guarded cache miss and a ternary lookup both inspect exactly one
	// entry if the condition and subscript use the same stable operand.
	guardedKey := func(condition, yes ir.Expr) ir.Expr {
		call, ok := condition.(*ir.BuiltinCallExpr)
		if !ok || canonicalIdentifier(call.Name) != "MAPHASKEY" || len(call.Args) != 2 || !isLocal(call.Args[0]) {
			return nil
		}
		read, ok := yes.(*ir.IndexExpr)
		if !ok || !isLocal(read.Expr) || isLocal(read.Index) {
			return nil
		}
		a, ok1 := c.operand(call.Args[1])
		b, ok2 := c.operand(read.Index)
		if !ok1 || !ok2 || a.Slot != b.Slot || !a.Value.Identical(b.Value) {
			return nil
		}
		return read.Index
	}
	var guard ir.Expr
	if branch, ok := stmts[1].(*ir.IfStmt); ok && len(stmts) >= 4 && len(branch.Body) == 1 && len(branch.Else) == 0 && len(branch.ElseIf) == 0 {
		ret, ok := branch.Body[0].(*ir.ReturnStmt)
		if !ok {
			return
		}
		guard = guardedKey(branch.Condition, ret.Value)
		if guard == nil {
			return
		}
		stmts = stmts[1:]
	}
	// Skip simple local preparation that cannot change the alias or run
	// user code. The receiver and key must also stay bound to their values.
	var skipped []string
	for len(stmts) >= 4 {
		assign := plainAssignment(stmts[1])
		if assign == nil || isLocal(assign.Value) {
			break
		}
		target, ok := assign.Target.(*ir.VariableTarget)
		if !ok || canonicalIdentifier(target.Name) == name {
			break
		}
		if _, ok := c.operand(assign.Value); !ok {
			break
		}
		skipped = append(skipped, canonicalIdentifier(target.Name))
		stmts = stmts[1:]
	}
	if len(stmts) >= 3 {
		change, end := plainAssignment(stmts[1]), plainAssignment(stmts[2])
		if change != nil && end != nil && isLocal(end.Value) {
			dest, ok := end.Target.(*ir.PropertyTarget)
			if !ok || !sameSlot(dest, p) {
				return
			}
			switch t := change.Target.(type) {
			case *ir.IndexTarget:
				v, ok := t.Collection.(*ir.VariableTarget)
				if !ok || canonicalIdentifier(v.Name) != name {
					return
				}
				key = t.Index
				if usesAlias([]ir.Stmt{&ir.ExprStmt{Expr: change.Value}}) {
					bin, ok := change.Value.(*ir.BinaryExpr)
					if !ok {
						return
					}
					read, ok := bin.Left.(*ir.IndexExpr)
					if !ok || !isLocal(read.Expr) || usesAlias([]ir.Stmt{&ir.ExprStmt{Expr: bin.Right}}) {
						return
					}
					k1, ok1 := c.operand(key)
					k2, ok2 := c.operand(read.Index)
					if !ok1 || !ok2 || k1.Slot != k2.Slot || !k1.Value.Identical(k2.Value) {
						return
					}
				}
				hint.Kind = slotop.AliasSet
			case *ir.VariableTarget:
				call, ok := change.Value.(*ir.BuiltinCallExpr)
				if canonicalIdentifier(t.Name) != name || !ok || canonicalIdentifier(call.Name) != "MAPDELETE" || len(call.Args) != 2 || !isLocal(call.Args[0]) {
					return
				}
				key = call.Args[1]
				hint = slotop.Plan{Kind: slotop.Delete, Builtin: c.registry["MAPDELETE"] + 1}
			default:
				return
			}
			writeback = end
			tail = stmts[3:]
		}
	}
	if writeback == nil {
		if guard != nil {
			return
		}
		var v ir.Expr
		if use := plainAssignment(stmts[1]); use != nil {
			if _, ok := use.Target.(*ir.VariableTarget); !ok {
				return
			}
			v = use.Value
		} else if ret, ok := stmts[1].(*ir.ReturnStmt); ok {
			v = ret.Value
		}
		switch n := v.(type) {
		case *ir.TernaryExpr:
			if usesAlias([]ir.Stmt{&ir.ReturnStmt{Value: n.ElseExpr}}) {
				return
			}
			key = guardedKey(n.Condition, n.ThenExpr)
			if key == nil {
				return
			}
			hint = slotop.Plan{Kind: slotop.AliasRead, Builtin: c.registry["MAPHASKEY"] + 1}
		case *ir.IndexExpr:
			if !isLocal(n.Expr) {
				return
			}
			key = n.Index
			hint.Kind = slotop.AliasRead
		case *ir.BuiltinCallExpr:
			if canonicalIdentifier(n.Name) != "MAPHASKEY" || (len(n.Args) != 2 && len(n.Args) != 3) || !isLocal(n.Args[0]) {
				return
			}
			key = n.Args[1]
			hint = slotop.Plan{Kind: slotop.Presence, Builtin: c.registry["MAPHASKEY"] + 1}
			if len(n.Args) == 3 {
				op, ok := c.operand(n.Args[2])
				if !ok || isLocal(n.Args[2]) || len(skipped) > 0 {
					return
				}
				hint.Second = op
			}
		default:
			return
		}
		tail = stmts[2:]
		// Consecutive reads can share a fetch when no intervening
		// assignment changes a key operand or rebinds the alias.
		if hint.Kind == slotop.AliasRead && hint.Builtin == 0 && len(tail) > 0 {
			changed := make(map[string]bool)
			for _, v := range skipped {
				changed[v] = true
			}
			for len(tail) != 0 {
				prev := plainAssignment(stmts[len(stmts)-len(tail)-1])
				use := plainAssignment(tail[0])
				if prev == nil || use == nil {
					break
				}
				target, ok := prev.Target.(*ir.VariableTarget)
				if !ok || canonicalIdentifier(target.Name) == name {
					break
				}
				changed[canonicalIdentifier(target.Name)] = true
				if _, ok := use.Target.(*ir.VariableTarget); !ok {
					break
				}
				read, ok := use.Value.(*ir.IndexExpr)
				if !ok || !isLocal(read.Expr) || isLocal(read.Index) {
					break
				}
				if id, ok := read.Index.(*ir.IdentifierExpr); ok && changed[canonicalIdentifier(id.Name)] {
					return
				}
				op, ok := c.operand(read.Index)
				if !ok {
					return
				}
				hint.OtherKeys = append(hint.OtherKeys, op)
				tail = tail[1:]
			}
		}
	}
	if isLocal(key) || isLocal(p.Expr) {
		return
	}
	for _, v := range skipped {
		if r, ok := p.Expr.(*ir.IdentifierExpr); ok && canonicalIdentifier(r.Name) == v {
			return
		}
		if k, ok := key.(*ir.IdentifierExpr); ok && canonicalIdentifier(k.Name) == v {
			return
		}
	}
	if guard != nil {
		a, _ := c.operand(guard)
		b, ok := c.operand(key)
		if hint.Kind != slotop.AliasSet || !ok || a.Slot != b.Slot || !a.Value.Identical(b.Value) {
			return
		}
		hint.Builtin = c.registry["MAPHASKEY"] + 1
		hint.Guarded = true
	}
	// A large verb with many aliases should only scan its remaining source
	// once. Later candidates use suffix lengths in that same index.
	if nested {
		if c.mentions == nil {
			c.mentions = ir.VariableMentions(c.verbBody)
		}
		if ir.VariableMentions(original[:len(original)-len(tail)])[name] != c.mentions[name] {
			return
		}
	} else {
		if len(tail) != 0 && c.lastUse == nil {
			c.lastUse = ir.LastVariableUses(original)
		}
		if pos, ok := c.lastUse[name]; ok && pos < len(tail) {
			if hint.Kind != slotop.AliasRead {
				return
			}
			hint.Escapes = true
		}
	}
	plan := c.plan(p, hint, key)
	if writeback != nil && plan != nil {
		if c.aliasEnds == nil {
			c.aliasEnds = make(map[*ir.AssignExpr]*slotop.Plan)
		}
		c.aliasEnds[writeback] = plan
	}
}
