<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm and measure duplicate validation | Evidence: cold compilation benchmark before and after logs
- [x] Verify entry points and diagnostics | Evidence: focused IR, parser and compiler tests passed
- [x] Prepare publication draft | Evidence: `G:/barn-sol-campaign/evidence/issue-1426/pr-body.md`
- [ ] Verify hosted CI and integration

# Issue 1426

## Goal

Reduce cold compilation's validation cost without changing IR checks or diagnostics.

## State

Cold `CompileMOOWithKey` first traversed IR for parser nesting and then traversed it fully in `lowerer.compileProgram`. Validation used reflection to visit positions and primitive payloads. The replacement keeps an iterative typed stack of semantic children, preserving depth and source order. Integrated ordinary compilation validates once before recursive line analysis. Direct IR lowering keeps its full check, the standalone parser keeps depth validation, and native lowering uses its already validated layout input.

## Decisions and why

Keep validation before recursive compiler consumers. Nesting diagnostics still take the EOF syntax path, and semantic shape errors retain their location and bytecode stage. A focused regression checks that map pairs, except arms, and finalizers visit their children in field order. Existing validation cases cover the semantic node families.

## Surprises

On Windows amd64 with one Go CPU, four single 256-statement cold compile samples took 1.24–1.29 ms before and 0.52–0.55 ms after. Allocations went from 4585 to 4577 and bytes from 245552 to approximately 223232 per operation. Raw samples are in `G:/barn-sol-campaign/evidence/issue-1426/`. Open #1560 changes the IR representation of elseif branches and its walking logic, #1587 changes lowering options, and #1359 changes coverage plumbing. None duplicates this optimization. Any later integration with #1560 must carry its new branch fields into the typed walk.

## Merge with master (2026-12-03)

Merging master conflicted only in `compiler/lower.go`: master (#1587 and the temporary-reuse change) replaced `lowerOnce` with `lowerProgram[T bool | loweringOptions]` and `lowerWithOptions`. The merge keeps master's code and the PR's `compileValidatedProgram` call and "lowers validated IR" comment. Master's new legacy-loop rebuild path goes through `parseMOO` (validated parse) and `compileParsedMOO`, so it is validated before lowering. Master added no IR node types since the branch point (only `MaxScatterBindings`, checked in `validateNodeShape`); #1560 is still unmerged. gofmt, go vet, go build, and `go test ./ir ./compiler ./vm ./parser` passed locally.

## Next step

Publish the checked change and follow its hosted unit, parser, and checkpoint checks.
