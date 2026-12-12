#include <linux/bpf.h>
#include <asm/ptrace.h>
#include <bpf/bpf_helpers.h>

char probe_license[] SEC("license") = "GPL";

struct episode { __u32 depth; __s32 id; };
struct event { __u64 ns; __s32 id; __s32 outcome; };

struct { __uint(type, BPF_MAP_TYPE_ARRAY); __uint(max_entries, 1); __type(key, __u32); __type(value, __u64); } task_address SEC(".maps");
struct { __uint(type, BPF_MAP_TYPE_HASH); __uint(max_entries, 64); __type(key, __u64); __type(value, struct episode); } running SEC(".maps");
struct { __uint(type, BPF_MAP_TYPE_RINGBUF); __uint(max_entries, 1048576); } events SEC(".maps");
struct { __uint(type, BPF_MAP_TYPE_ARRAY); __uint(max_entries, 1); __type(key, __u32); __type(value, __u64); } incomplete SEC(".maps");

static void fail_event(void) {
    __u32 zero = 0;
    __u64 *count = bpf_map_lookup_elem(&incomplete, &zero);
    if (count) __sync_fetch_and_add(count, 1);
}

SEC("uprobe") int observe_enter(struct pt_regs *regs) {
    __u64 thread = bpf_get_current_pid_tgid();
    struct episode *entry = bpf_map_lookup_elem(&running, &thread);
    if (entry) { entry->depth++; return 0; }
    __u32 zero = 0;
    __u64 *address = bpf_map_lookup_elem(&task_address, &zero);
    struct episode initial = {.depth = 1};
    if (!address || bpf_probe_read_user(&initial.id, sizeof(initial.id), (void *)*address) ||
        bpf_map_update_elem(&running, &thread, &initial, BPF_ANY)) fail_event();
    return 0;
}

SEC("uretprobe") int observe_return(struct pt_regs *regs) {
    __u64 thread = bpf_get_current_pid_tgid();
    struct episode *entry = bpf_map_lookup_elem(&running, &thread);
    if (!entry) { fail_event(); return 0; }
    if (--entry->depth > 0) return 0;
    struct event out = {bpf_ktime_get_ns(), entry->id, regs->rax};
    if (bpf_ringbuf_output(&events, &out, sizeof(out), 0)) fail_event();
    bpf_map_delete_elem(&running, &thread);
    return 0;
}
