#include <errno.h>
#include <bpf/bpf.h>
#include <bpf/libbpf.h>
#include <poll.h>
#include <signal.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>

struct sample { uint64_t ns; int32_t id; int32_t outcome; };
static volatile sig_atomic_t stopping;
static void stop(int unused) { stopping = 1; }
static int output_sample(void *unused, void *memory, size_t size) {
    if (size != sizeof(struct sample)) return -EINVAL;
    const struct sample *sample = memory;
    printf("outcome %d %d\n", sample->id, sample->outcome);
    return 0;
}

int main(int argc, char **argv) {
    if (argc != 6) return 2;
    int pid = atoi(argv[3]);
    unsigned long offset = strtoul(argv[4], NULL, 0);
    uint64_t address = strtoull(argv[5], NULL, 0), incomplete = 0;
    uint32_t zero = 0;
    struct bpf_object *object = bpf_object__open_file(argv[1], NULL);
    if (libbpf_get_error(object) || bpf_object__load(object)) return 3;
    if (bpf_map_update_elem(bpf_object__find_map_fd_by_name(object, "task_address"), &zero, &address, BPF_ANY)) return 4;
    struct bpf_link *entry = bpf_program__attach_uprobe(bpf_object__find_program_by_name(object, "observe_enter"), false, pid, argv[2], offset);
    if (libbpf_get_error(entry)) { perror("entry uprobe"); return 5; }
    struct bpf_link *ret = bpf_program__attach_uprobe(bpf_object__find_program_by_name(object, "observe_return"), true, pid, argv[2], offset);
    if (libbpf_get_error(ret)) { perror("return uprobe"); return 6; }
    struct ring_buffer *reader = ring_buffer__new(bpf_object__find_map_fd_by_name(object, "events"), output_sample, NULL, NULL);
    if (!reader) return 7;
    setlinebuf(stdout);
    signal(SIGINT, stop);
    signal(SIGTERM, stop);
    puts("READY");
    while (!stopping) {
        struct pollfd input = { .fd = 0, .events = POLLIN };
        if (poll(&input, 1, 0) > 0 && input.revents & (POLLIN | POLLHUP)) break;
        int err = ring_buffer__poll(reader, 50);
        if (err < 0 && err != -EINTR) return 8;
    }
    ring_buffer__consume(reader);
    if (bpf_map_lookup_elem(bpf_object__find_map_fd_by_name(object, "incomplete"), &zero, &incomplete)) return 9;
    printf("incomplete %llu\n", (unsigned long long)incomplete);
    ring_buffer__free(reader);
    bpf_link__destroy(ret);
    bpf_link__destroy(entry);
    bpf_object__close(object);
    return incomplete ? 9 : 0;
}
