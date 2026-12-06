# issue-1914: queued fork activations drop WAIF/non-ObjID `this`

## Goal
Fix #1914: readQueuedTaskActivation and loadQueuedTask drop a WAIF or other non-ObjID
`this` value on queued forks in a checkpoint. PR to master, merge when green.

## State
- Defect confirmed on master (branch base: merge of #1935):
  - db/format/reader.go QueuedTask has only `This types.ObjID`.
  - db/format/reader_task.go readQueuedTaskActivation: `asObjID(tempThis)` rejects
    WAIF/primitive, so the typed `_this` is dropped and the legacy recv integer is used.
  - db/format/reader_task.go persistenceSnapshot: `ThisValue: types.NewObj(queued.This)`.
  - engine/task_load.go loadQueuedTask: ForkInfo.ThisValue never set; frame/context
    ThisValue set only for anonymous ids.
- Live forks (vm/control.go fork op, engine/task_factory.go CreateForkedTask) carry
  ForkInfo.ThisValue into context, frame and CallStack[0]; the writer
  (db/format/writer_task.go writeActivationAsPI) writes CallStack[0].ThisValue typed.
  So the write side already keeps the WAIF; only the read/restore side loses it.

- Toast reference (origin/master src/execute.cc read_activ_as_pi): for DBV_This and
  later, `a->_this = _this` (the typed Var, any type); before DBV_This,
  `a->_this = Var::new_obj(a->recv)`. `recv` is kept separately from the scanf line.

## Decisions and why
- QueuedTask gets `ThisValue types.Value`, always set by the reader: the typed value
  for version >= 11, `types.NewObj(recv)` before, as Toast does. `This` keeps its
  current meaning (typed object id when the value is OBJ/ANON, else recv), which is
  what Barn's suspended-frame reader and the writer's legacy recv field use.
- A zero `types.Value` is int 0, a legal Toast receiver, so it cannot mean "absent";
  the hand-built QueuedTask literals in engine tests set ThisValue explicitly.
- loadQueuedTask: a TYPE_OBJ receiver restores as None (frame.This carries it), the
  way a live call on a numbered object leaves ThisValue None (vm/op_verb.go); any other
  value (ANON, WAIF, primitive) goes onto ForkInfo, context, VM frame and CallStack[0].

- Fix done:
  - db/format/reader.go: QueuedTask.ThisValue.
  - db/format/reader_task.go: readQueuedTaskActivation keeps the typed `_this`
    (NewObj(recv) before version 11); persistenceSnapshot writes ThisValue back.
  - engine/task_load.go: loadQueuedTask puts the receiver on ForkInfo, Context, VM frame
    and CallStack[0].
- Tests: new engine TestCheckpointedQueuedForkKeepsWaifReceiver (WAIF receiver written
  by WriteCheckpoint, reloaded with LoadDatabase, restored by LoadQueuedTasks) failed
  before the fix (`VM/context activation = #1 None, 0`) and passes after.
  TestQueuedActivationPrefersTypedReferences now checks ThisValue too.
  `go test ./db/format ./engine -count=1` ok; gofmt clean; go vet ./db/format ./engine ./vm ok.

## Surprises
- Before the fix a restored numbered-object fork had Context.ThisValue left as the zero
  Value (int 0), not None; it is now None.
- The checkpoint fuzzers cannot cover this: FuzzCheckpointResumeEquivalence runs
  generated programs as eval (this = #-1) and its reloadCheckpoint (vm/checkpoint_resume_test.go)
  rebuilds fork info itself with ThisValue None; no WAIF receiver is generated.
- No conformance test added: the MOO `this` variable already survived via the saved
  fork environment; what was lost is the activation receiver (callers(), queued_tasks(),
  context). Toast's behaviour is read from source (read_activ_as_pi), not from an
  oracle run; whether the managed harness can restart a server on its own checkpoint
  was not checked.

## Next step
Commit, push branch claude/issue-1914, open PR, queue merge, watch CI.
