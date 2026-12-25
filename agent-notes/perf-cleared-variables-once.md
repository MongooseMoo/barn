# Resolve cleared variables once per program

Plan: "Make it so!"

## Goal

`task_stack()`, `queued_tasks()` and tracebacks with variables compiled the
paused verb again for each sleeping activation, to learn which variables Toast
has unbound there. In one server running a real world's tests, profiled for 20
seconds, that was 34% of the CPU time.

- [x] Each call position of a program is resolved once | `go test ./vm -run ResolvedOncePerProgram` | Done when: ok, and fails without the change | Evidence: passes; fails with the cache bypassed
- [ ] CI is green | `gh pr checks --watch` | Done when: no failing check
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## Decisions and why

- The names are kept on the program, as extracted fork bodies are: the answer
  depends only on the program and the position. Fork bodies have their own.
- A program made without the compiler has no store and is resolved each time.

## Next step

Watch CI, merge, then profile the world's tests again.
