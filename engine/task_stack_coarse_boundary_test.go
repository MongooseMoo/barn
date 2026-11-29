package engine

import (
	"testing"
	"time"

	dbstore "github.com/MongooseMoo/barn/db/store"
)

// conformance builtins/call_function_callback_frames.yaml
// task_stack_of_task_suspended_in_create_initialize_* and language/anonymous.yaml
// task_stack_returns_valid_anonymous_for_wizards: a task that reads another
// task's row with task_stack(), kills it, then crosses a coarse builtin boundary
// (recycle, anonymous-object work) must finish.
func TestTaskStackThenKillThenCoarseBoundaryFinishes(t *testing.T) {
	cases := map[string]struct{ code, want string }{
		"create initialize": {code: `body = {"suspend();"};
p = create(#-1); add_verb(p, {player, "rxd", "initialize"}, {"this", "none", "this"}); set_verb_code(p, "initialize", body); objs = {p};
fork t (0)
  create(p);
endfork
s = 0;
for i in [1..50]
  s = ` + "`task_stack(t, 1) ! ANY'" + `;
  if (typeof(s) == LIST)
    break;
  endif
  suspend(0);
endfor
` + "`kill_task(t) ! ANY'" + `;
for x in (objs)
  if (typeof(x) == OBJ && valid(x))
    while (verbs(x)) delete_verb(x, 1); endwhile
  endif
endfor
for x in (objs)
  if (typeof(x) == OBJ && valid(x))
    recycle(x);
  endif
endfor
return {s[2][2], s[2][6]};`, want: `{"create", 2}`},
		"anonymous": {code: `class = #-1;
o = #-1;
try
  class = create(#-1);
  add_verb(class, {player, "xd", "a"}, {"this", "none", "this"});
  set_verb_code(class, "a", {"suspend();"});
  add_verb(class, {player, "xd", "b"}, {"this", "none", "this"});
  set_verb_code(class, "b", {"return this:a();"});
  add_verb(class, {player, "xd", "c"}, {"this", "none", "this"});
  set_verb_code(class, "c", {"t = 0;", "try", "  fork t (0)", "    c = this:b();", "  endfork", "  suspend(0);", "  stack = task_stack(t);", "  result = {stack[1][2], stack[2][2], stack[3][2]};", "finally", "  if (t)", "    try", "      kill_task(t);", "    except (ANY)", "    endtry", "  endif", "endtry", "return result;"});
  o = create(class, 1);
  result = o:c();
finally
  if (valid(o))
    recycle(o);
  endif
  if (valid(class))
    recycle(class);
  endif
endtry
return result;`, want: `{"a", "b", "c"}`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			store := dbstore.NewStore()
			wizard := dbstore.NewObjectBuilder(3)
			wizard.SetOwner(3)
			wizard.SetFlags(dbstore.FlagWizard | dbstore.FlagProgrammer | dbstore.FlagUser)
			if err := store.Add(wizard.Build()); err != nil {
				t.Fatalf("Add wizard failed: %v", err)
			}
			s := NewRuntime(store)
			defer s.Stop()

			done := make(chan string, 1)
			go func() { done <- s.EvalCommandOutput(3, tc.code) }()
			select {
			case line := <-done:
				if line != "{1, "+tc.want+"}" {
					t.Fatalf("eval result = %q, want {1, %s}", line, tc.want)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("eval did not finish within 10s")
			}
		})
	}
}
