package builtins

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"testing"
)

func TestNativeCatalogPreservesHistoricalContract(t *testing.T) {
	// Captured independently from d6d396e's centralized table. Pin both the
	// whole native order (including its appended tail) and every policy column.
	// Since then kill_task (ImplementationOwned) and resume (Irreversible) became
	// Transactional: they stage the target task's store row in the caller's
	// transaction. dump_database (CommitGateReentrant) became Transactional too:
	// it queues its checkpoint request as a commit-deferred effect.
	// file_count_lines and file_grep became Irreversible because their scans
	// move the shared file cursor, just like file_readline and file_seek.
	// exec became ImplementationOwned: it crosses the boundary itself, after its
	// argument, permission and path checks and just before starting the process.
	// Signature gained PromotedFloat, set on the 22 float math builtins whose
	// FLOAT positions admit INT under PROMOTE_NUMBERS.
	// Signature gained IncarnationArgs; valid's is STR, the Mongoose fork's
	// optional expected incarnation_id, admitted only under VALID_INCARNATION.
	// ToastStunt 61f2b7a registers the flag positions of isa, locate_by_name,
	// occupants, locations, explode, sort, queued_tasks, switch_player,
	// set_thread_mode, is_member, maphaskey, file_grep and pcre_match as
	// TYPE_FLAG (-3, INT or BOOL) instead of TYPE_INT.
	// read became ImplementationOwned: it crosses the boundary itself, after its
	// authority and connection checks, so a denied read stays retryable.
	// connection_name_lookup became ImplementationOwned so only a requested
	// rewrite crosses the boundary, after authority and connection checks.
	// verb_cache_stats and log_cache_stats became ImplementationOwned so they
	// preserve wizard checks before crossing the irreversible-effect boundary.
	// server_log, coverage_start, coverage_stop, and shutdown became
	// ImplementationOwned so refused calls leave the slice eligible for retry.
	// call_function gained LineSync so dynamically called stack readers see
	// the same source lines as direct builtin calls.
	// next_recycled_object stopped admitting an integer alternative for its
	// optional object argument. The public type code and native ID stay the same.
	// reset_max_object became ImplementationOwned so its wizard check runs
	// before the builtin crosses the coarse mutation boundary.
	// force_input and flush_input are transactional. set_connection_option
	// owns the boundary for synchronous kernel configuration.
	// listen, read_http and sqlite_close own their I/O boundaries so refused
	// operations do not prematurely publish a prefix.
	// background_test takes 0 to 2 arguments, as Toast registers it, and has
	// Toast's own message for a wrong count.
	// Builtins that can take the commit gate became Gated, resume and
	// reset_max_object among them, and every effect outside the store now names
	// its Boundary.
	// add_verb, set_verb_info and set_verb_args became Transactional.
	// locate_by_name, owned_objects, recycled_objects and next_recycled_object
	// became Transactional: they read the task's snapshot, and its commit checks
	// that their answers still hold.
	// chparent and chparents became Transactional.
	const expected = "148e86f5b3205541d9d47ae132dd7cc387af8736ec7aad5a3f9b16a54201577f"
	type contract struct {
		Name       string
		Signature  *Signature
		Visibility Visibility
		Effect     EffectPolicy
		Boundary   Boundary
		LineSync   bool
		Capability uint64
	}
	var contracts []contract
	for _, d := range Descriptors()[:258] {
		sig := *d.Signature
		if len(sig.ArgTypes) == 0 {
			sig.ArgTypes = nil
		}
		if len(sig.Alternatives) == 0 {
			sig.Alternatives = nil
		}
		contracts = append(contracts, contract{d.Name, &sig, d.Visibility, d.Effect, d.Boundary, d.LineSync, uint64(d.Capability)})
	}
	data, err := json.Marshal(contracts)
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != expected {
		t.Fatalf("historical native catalog changed: %s", got)
	}
}

func TestCatalogRequiresCompleteVMContribution(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Fatal("partial VM contribution accepted")
		}
	}()
	Descriptors(testDescriptor("eval"))
}
