package engine

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/config"
	dbstore "github.com/MongooseMoo/barn/db/store"
	"github.com/MongooseMoo/barn/internal/isolationprobe"
	"github.com/MongooseMoo/barn/task"
	"github.com/MongooseMoo/barn/types"
)

// Each case changes exactly one observed row from {} to {TOKEN}. The reader
// observes that row before the writer reads its marker and publishes; it then
// appends to the marker. A missing dependency makes both miss the other's write.
// Internal map entries not named by the row are deliberately not observations.
func elleMapPermissionHistories(t *testing.T, store *dbstore.Store, recorder *elleRecorder) []string {
	t.Helper()
	fault := isolationprobe.ActiveFault()
	switch fault {
	case "", "map-key-metadata", "map-key-presence", "map-key-whole-read", "split-slice-prefix-unvalidated", "mocc-skip-locked-validation", "map-alias-escape", "map-key-delete-rebase", "map-nested-rebase", "list-delta-rebase", "list-delta-escape", "counter-delta-rebase", "predicate-revalidate", "waif-map-key-reads", "waif-map-key-rebase", "waif-multi-write-rebase":
	default:
		// Existing faults retain their own bounded witness schedules. Running
		// unrelated scenarios under them can corrupt later fixture state.
		return nil
	}
	cases := []struct {
		name, setup, read, write string
		afterMarker              string
		// Blind updates cannot observe the competing row until after commit.
		// The marker orders their publication after the writer, so a final
		// observer missing the writer's token witnesses the lost update.
		blind, final string
		ordinary     bool
	}{
		{
			name:  "waif-map-key-reads",
			setup: `w=#0:make_waif();w.data=["a" -> {}, "b" -> {}];#0.MAP=w;`,
			read:  `w=#0.MAP; v=w.data["b"];`,
			write: `w=#0.MAP; w.data["b"]={TOKEN};`,
		},
		{
			name:  "waif-map-key-rebase",
			setup: `w=#0:make_waif();w.data=["a" -> {}, "b" -> {}];#0.MAP=w;`,
			blind: `w=#0.MAP; w.data["a"]={TEMP};`,
			write: `w=#0.MAP; w.data["b"]={TOKEN};`,
			final: `w=#0.MAP; v=w.data["b"];`,
		},
		{
			name:  "waif-multi-write-rebase",
			setup: `w=#0:make_waif();w.data=["a" -> {}, "b" -> {}];#0.MAP=w;`,
			blind: `w=#0.MAP; w.data["a"]={TEMP}; w.data["c"]={TEMP};`,
			write: `w=#0.MAP; w.data["b"]={TOKEN};`,
			final: `w=#0.MAP; v=w.data["b"];`,
		},
		{
			name:  "map-alias-escape",
			read:  `saved=#0.MAP; a=saved["a"]; v={@saved["b"]};`,
			write: `#0.MAP["b"]={TOKEN};`,
		},
		{
			name:  "predicate-revalidate",
			setup: `#0.MAP=5;`,
			read:  `if (#0.MAP>=6) v={TOKEN}; else v={}; endif`,
			write: `#0.MAP=6;`,
		},
		{
			name:  "list-delta-escape",
			setup: `#0.MAP={};`,
			// Consume the numeric membership index. A ternary condition only
			// observes presence and can revalidate without a whole-list read.
			read:  `#0.MAP={@#0.MAP,TEMP}; v=[0 -> {}, 1 -> {TOKEN}][TOKEN in #0.MAP];`,
			write: `#0.MAP={TOKEN};`,
		},
		{
			name:  "list-delta-rebase",
			setup: `#0.MAP={};`,
			blind: `#0.MAP=setadd(#0.MAP,TEMP);`,
			write: `#0.MAP={@#0.MAP,TOKEN};`,
			final: `v=(TOKEN in #0.MAP) ? {TOKEN} | {};`,
		},
		{
			name:  "counter-delta-rebase",
			setup: `#0.MAP=0;`,
			blind: `#0.MAP=#0.MAP+1;`,
			write: `#0.MAP=#0.MAP+2;`,
			final: `v=(#0.MAP>=2) ? {TOKEN} | {};`,
		},
		{
			name:  "map-key-delete-rebase",
			blind: `#0.MAP=mapdelete(#0.MAP,"a");`,
			write: `#0.MAP["b"]={TOKEN};`,
			final: `v=#0.MAP["b"];`,
		},
		{
			name:  "map-nested-rebase",
			setup: `#0.MAP=[1 -> ["a" -> {}, "b" -> {}]];`,
			blind: `#0.MAP[1]["a"]={TEMP};`,
			write: `#0.MAP[1]["b"]={TOKEN};`,
			final: `v=#0.MAP[1]["b"];`,
		},
		{
			name:  "map-keyed-vs-whole",
			read:  `v=#0.MAP["a"];`,
			write: `#0.MAP=["a" -> {TOKEN}, "b" -> {}];`,
		},
		{
			name:  "map-whole-vs-keyed",
			read:  `m=#0.MAP; v=m["b"];`,
			write: `#0.MAP["b"]={TOKEN};`,
		},
		{
			name:  "map-whole-after-keyed",
			read:  `#0.MAP["a"]={TEMP}; m=#0.MAP; v=m["b"];`,
			write: `#0.MAP["b"]={TOKEN};`,
		},
		{
			name:  "map-absent-entry",
			read:  `try v=#0.MAP["missing"]; except (E_RANGE) v={}; endtry`,
			write: `#0.MAP["missing"]={TOKEN};`,
		},
		{
			name:  "map-inherited-entry",
			setup: `p=create(#0); add_property(p,"elle_mp_value",["a" -> {}],{#0,"rw"}); c=create(p); add_property(#0,"PARENT",p,{#0,"rw"}); add_property(#0,"CHILD",c,{#0,"rw"});`,
			read:  `v=#0.CHILD.elle_mp_value["a"];`,
			write: `#0.PARENT.elle_mp_value["a"]={TOKEN};`,
		},
		{
			name:  "map-clear-override",
			setup: `p=create(#0); add_property(p,"elle_mp_value",["a" -> {TOKEN}],{#0,"rw"}); c=create(p); c.elle_mp_value=["a" -> {}]; add_property(#0,"CHILD",c,{#0,"rw"});`,
			read:  `v=#0.CHILD.elle_mp_value["a"];`,
			write: `clear_property(#0.CHILD,"elle_mp_value");`,
		},
		{
			name:     "map-permission-revoke",
			read:     `try v=#0.MAP["a"]; except (E_PERM) v={TOKEN}; endtry`,
			write:    `set_property_info(#0,"MAP",{#0,""});`,
			ordinary: true,
		},
		{
			name:     "map-owner-revoke",
			setup:    `set_property_info(#0,"MAP",{#47,""});`,
			read:     `try v=#0.MAP["a"]; except (E_PERM) v={TOKEN}; endtry`,
			write:    `set_property_info(#0,"MAP",{#0,""});`,
			ordinary: true,
		},
		{
			name:        "split-slice-prefix",
			setup:       `#0.MAP={};`,
			read:        `v=#0.MAP;`,
			write:       `#0.MAP={TOKEN};`,
			afterMarker: `set_thread_mode(0); h=sqlite_open(":memory:"); sqlite_close(h);`,
		},
		{
			name:  "reserved-retry",
			setup: `#0.MAP={TEMP};`,
			read:  `v=#0.MAP;`,
			write: `#0.MAP={TOKEN};`,
		},
	}
	var keys []string
	for i, scenario := range cases {
		switch fault {
		case "map-alias-escape", "map-key-delete-rebase", "map-nested-rebase", "list-delta-rebase", "list-delta-escape", "counter-delta-rebase", "predicate-revalidate", "waif-map-key-reads", "waif-map-key-rebase", "waif-multi-write-rebase":
			if scenario.name != fault {
				continue
			}
		case "map-key-metadata":
			if scenario.name != "map-permission-revoke" && scenario.name != "map-owner-revoke" {
				continue
			}
		case "map-key-presence":
			if scenario.name != "map-absent-entry" {
				continue
			}
		case "map-key-whole-read":
			if scenario.name != "map-whole-after-keyed" {
				continue
			}
		case "split-slice-prefix-unvalidated":
			if scenario.name != "split-slice-prefix" {
				continue
			}
		case "mocc-skip-locked-validation":
			if scenario.name != "reserved-retry" {
				continue
			}
		}
		row, marker := scenario.name, scenario.name+"-marker"
		keys = append(keys, row, marker)
		token := 600000 + i*2
		replace := strings.NewReplacer("MAP", fmt.Sprintf("elle_mp_map%d", i),
			"PARENT", fmt.Sprintf("elle_mp_parent%d", i), "CHILD", fmt.Sprintf("elle_mp_child%d", i),
			"TOKEN", fmt.Sprint(token), "TEMP", fmt.Sprint(token+1))
		mapName, markerName := replace.Replace("MAP"), fmt.Sprintf("elle_mp_marker%d", i)
		read, published := make(chan struct{}), make(chan struct{})
		var readOnce, publishedOnce sync.Once
		reserving := scenario.name == "reserved-retry"
		primed := false
		reservations := isolationprobe.Snapshot()["reserved-retry"]
		var step builtins.BuiltinFunc = func(ctx *builtins.Execution, args []types.Value) types.Result {
			wait := read
			switch args[0].Int() {
			case 1:
				// Invalidate the first attempt before starting the held
				// history. Its marker and read must both be discarded. The
				// retry claims MAP, but the other input can still change it.
				if reserving && !primed {
					primed = true
					if ec := store.DirectTxn().SetPropertyValue(0, mapName, types.NewEmptyList()); ec != types.E_NONE {
						return types.Err(ec)
					}
					return types.Ok(types.NewInt(0))
				}
				readOnce.Do(func() { close(read) })
				wait = published
			case 2:
				ctx.PendingEffects = append(ctx.PendingEffects, task.PendingEffect{
					Kind:  task.PendingEffectAsyncStart,
					Start: func() { publishedOnce.Do(func() { close(published) }) },
				})
				return types.Ok(types.NewInt(0))
			}
			select {
			case <-wait:
				return types.Ok(types.NewInt(0))
			case <-time.After(10 * time.Second):
				return types.Err(types.E_QUOTA)
			}
		}
		var observe builtins.BuiltinFunc = recorder.observe
		rt := newTestRuntimeWithWorkersAndBuiltins(t, store, config.Options{AdmissionLimit: 4}, 4,
			testBuiltinSlot("elle_observe", 3, 3, []int64{2, 2, -1}, &observe),
			testBuiltinSlot("elle_map_step", 1, 1, []int64{int64(types.TYPE_INT)}, &step))
		func() {
			defer rt.Stop()
			id := int64(900000 + i*10)
			setup := fmt.Sprintf(`add_property(#0,%q,["a" -> {},"b" -> {}],{#0,"rw"}); add_property(#0,%q,{},{#0,"rw"});`, mapName, markerName)
			elleDrain(t, rt, []*Task{elleTask(t, rt, id, strings.Join([]string{setup, replace.Replace(scenario.setup)}, "\n"))})
			before, after := replace.Replace(scenario.read)+fmt.Sprintf(` elle_observe("r",%q,v);`, row), replace.Replace(scenario.read)
			if scenario.blind != "" {
				before, after = replace.Replace(scenario.blind), replace.Replace(scenario.final)
			}
			reader := elleTask(t, rt, id+1, strings.Join([]string{
				before,
				fmt.Sprintf(`elle_map_step(1); m=#0.%s; elle_observe("r",%q,m); #0.%s={@m,%d}; elle_observe("append",%q,%d);`, markerName, marker, markerName, token+1, marker, token+1),
				scenario.afterMarker,
			}, "\n"))
			if scenario.ordinary {
				reader.Owner, reader.Programmer = 47, 47
				reader.Context.Player, reader.Context.Programmer, reader.Context.IsWizard = 47, 47, false
			}
			writer := elleTask(t, rt, id+2, strings.Join([]string{
				fmt.Sprintf(`elle_map_step(0); m=#0.%s; elle_observe("r",%q,m);`, markerName, marker),
				replace.Replace(scenario.write),
				fmt.Sprintf(`elle_observe("append",%q,%d); elle_map_step(2);`, row, token),
			}, "\n"))
			if reserving {
				reader.FromCommand, writer.FromCommand = true, true
			}
			elleDrain(t, rt, []*Task{reader, writer})
			if reserving && isolationprobe.Snapshot()["reserved-retry"] <= reservations {
				t.Fatal("the stale attempt never reserved its key")
			}
			expected := fmt.Sprintf("{%d}", token)
			if fault != "" && scenario.blind != "" {
				expected = "{}"
			} // the faulty stale overwrite must lose the token
			final := elleTask(t, rt, id+3, strings.Join([]string{
				after,
				fmt.Sprintf(`elle_observe("r",%q,v); if (!equal(v,%s)) raise(E_INVARG); endif elle_observe("r",%q,#0.%s);`, row, expected, marker, markerName),
			}, "\n"))
			if scenario.ordinary {
				final.Owner, final.Programmer = 47, 47
				final.Context.Player, final.Context.Programmer, final.Context.IsWizard = 47, 47, false
			}
			elleDrain(t, rt, []*Task{final})
		}()
	}
	return keys
}
