package bytecode

// ReadsLocalFrom reports whether a frame that goes on at any of ips can read a
// local slot before storing to it. The answer errs toward true: a branch counts
// as taken both ways and every instruction in a TRY as one that can raise.
func (program *Program) ReadsLocalFrom(slot int, ips ...int) bool {
	seen := make([]bool, len(program.Code))
	pending := append([]int(nil), ips...)
	for len(pending) > 0 {
		ip := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		if ip < 0 || ip >= len(seen) || seen[ip] {
			continue
		}
		seen[ip] = true
		instruction, err := decodeInstruction(program.Code, ip)
		if err != nil {
			return true
		}
		reads := 0
		switch instruction.op {
		case OP_SET_VAR, OP_SET_LOCAL:
			if instruction.local(0) == slot {
				continue
			}
		case OP_GET_VAR, OP_INDEX_SET, OP_RANGE_SET:
			reads = 1
		case OP_FOR_RANGE_CHECK, OP_FOR_RANGE_NEXT, OP_FOR_RANGE_CHECK_WIDE, OP_FOR_RANGE_NEXT_WIDE,
			OP_FOR_LIST_CHECK_WIDE:
			reads = 2
		case OP_FOR_LIST_LOAD, OP_FOR_LIST_LOAD_KV, OP_FOR_LIST_LOAD_COLUMNS, OP_FOR_LIST_LOAD_VALUE:
			reads = len(instruction.operands) / instruction.localBytes()
		case OP_FORK, OP_FORK_WIDE, OP_FORK_LOCAL_WIDE:
			// The body starts with a copy of the locals.
			pending = append(pending, instruction.next)
		case OP_TRY_EXCEPT, OP_TRY_EXCEPT_WIDE, OP_TRY_EXCEPT_LOCAL_WIDE:
			found := false
			_ = forEachExceptClause(instruction, func(codesLocal, _, _ int) error {
				found = found || codesLocal == slot
				return nil
			})
			if found {
				return true
			}
		}
		for index := range reads {
			if instruction.local(index) == slot {
				return true
			}
		}
		for _, edge := range successors(instruction, 0, 0) {
			pending = append(pending, edge.ip)
		}
	}
	return false
}
