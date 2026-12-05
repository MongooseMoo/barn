package builtins_test

import (
	"strings"
	"testing"

	"github.com/MongooseMoo/barn/builtins"
	"github.com/MongooseMoo/barn/vm"
)

func TestBuiltinDeterminismCatalog(t *testing.T) {
	// Keep this list independent of the assembled catalog. A changed class or
	// a catalog addition or removal must change this expectation deliberately.
	groups := []struct {
		class builtins.Determinism
		names string
	}{
		{builtins.Pure, `
abs binary_hash binary_hmac capitalize charname distance downcase equal floatstr
index length ltrim maphaskey mapkeys mapvalues match max min ord raise
relative_heading remove_ansi reverse rindex rmatch rtrim salt simplex_noise slice
strcmp string_hash string_hmac string_width tochar tofloat toint toobj trim typeof
unique upcase url_decode validate_string_lines value_bytes
`},
		{builtins.Snapshot, `
ancestors children descendants is_player isa locations max_object occupants parent
parents players
`},
		{builtins.Ambient, `
acos acosh add_property add_verb all_members argon2 argon2_verify asin asinh atan
atan2 atanh background_test boot_player buffered_output_length call_function
caller_perms callers cbrt ceil chparent chparents chr clear_property
connected_players connected_seconds connection_info connection_name
connection_name_lookup connection_option connection_options cos cosh coverage_start
coverage_stop create crypt ctime curl db_disk_size decode_base64 decode_binary
decode_chars delete_property delete_verb disassemble dump_database encode_base64
encode_binary encode_chars eval exec exp explode file_chmod file_close
file_count_lines file_eof file_flush file_grep file_handles file_last_access
file_last_change file_last_modify file_list file_mkdir file_mode file_name file_open
file_openmode file_read file_readline file_readlines file_remove file_rename
file_rmdir file_seek file_size file_stat file_tell file_type file_write
file_writeline file_writelines finished_tasks floor flush_input force_input frandom
ftime function_info gc_stats generate_json getenv graphemes idle_seconds implode
is_clear_property is_member kill_task listappend listdelete listen listeners
listinsert listset load_server_options locate_by_name log log10 log_cache_stats
malloc_stats mapdelete mapmerge memory_usage move new_waif next_recycled_object
notify object_bytes open_network_connection output_delimiters owned_objects
parse_ansi parse_ast parse_json pass pcre_cache_stats pcre_match pcre_replace
properties property_info queue_info queued_tasks random random_bytes read read_http
read_stdin recreate recycle recycled_objects renumber reseed_random reset_max_object
respond_to resume round run_gc seconds_left server_log server_version
set_connection_option set_player_flag set_property_info set_task_local set_task_perms
set_thread_mode set_verb_args set_verb_code set_verb_info setadd setremove shutdown
sin sinh sort spellcheck sqlite_close sqlite_execute sqlite_handles sqlite_info
sqlite_interrupt sqlite_last_insert_row_id sqlite_limit sqlite_open sqlite_query sqrt
strsub strtr substitute suspend switch_player tan tanh task_id task_local task_perms
task_stack thread_pool threads ticks_left time toliteral tostr trunc tz_offset
unlisten unparse_ast url_encode usage valid validate_ast value_hash value_hmac
verb_args verb_ast verb_cache_stats verb_code verb_info verbs waif_owner_count
waif_stats wasm_call wasm_load wasm_modules wasm_unload yin
`},
	}
	want := make(map[string]builtins.Determinism)
	for _, group := range groups {
		for _, name := range strings.Fields(group.names) {
			if _, exists := want[name]; exists {
				t.Fatalf("duplicate determinism expectation for %s", name)
			}
			want[name] = group.class
		}
	}
	// Descriptors includes unavailable and capability-gated slots, plus both
	// VM-owned builtins. The registry itself would filter some of these out.
	for _, desc := range vm.Descriptors() {
		expected, ok := want[desc.Name]
		if !ok {
			t.Errorf("%s is missing from the determinism table", desc.Name)
		} else if desc.Determinism != expected {
			t.Errorf("%s determinism = %v, want %v", desc.Name, desc.Determinism, expected)
		}
		delete(want, desc.Name)
	}
	for name := range want {
		t.Errorf("determinism table lists absent builtin %s", name)
	}
}

func TestIrreversibleBuiltinsAreAmbient(t *testing.T) {
	for _, desc := range vm.Descriptors() {
		if desc.Effect == builtins.Irreversible && desc.Determinism != builtins.Ambient {
			t.Errorf("irreversible builtin %s has determinism %v, want Ambient", desc.Name, desc.Determinism)
		}
	}
}
