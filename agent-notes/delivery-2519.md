<!-- codex-stop: 01a2a5c7-b9d4-71d0-802b-d3f2a5738aff -->
- [x] Resolve #2519 with focused coverage | Evidence: Four managed cases including admission passed on Toast and Barn. The focused Go VM and database codec tests passed, including restart, retry and malformed metadata.
- [ ] Publish the issue fix to a separate PR against master
- [ ] Verify green checks, merge through the queue and verify closure

# Goal
Tracebacks for errors that pass through a finally block lose "Input to EVAL" and "built-in function" lines

## State
The managed Toast session confirmed the move callback labels, preservation of caught errors through suspension and dropping of uncaught reports on suspension. The original Barn lost the labels.

## Decisions and why
Keep this fix independent of other issue branches. No deployment.

## Surprises
The checkpoint regression at vm/exception_reason_test.go:132 initially saw no traceback details. The fixture now supplies the task activation corresponding to its VM frame.

## Next step
Follow the PR checks and verify merge and issue closure.
