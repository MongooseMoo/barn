# Barn

Barn is a MOO server written in Go. It loads
[ToastStunt](https://github.com/lisdude/toaststunt) databases, runs their MOO
code the way ToastStunt does, and runs tasks in parallel across CPU cores.
The [README](https://github.com/MongooseMoo/barn#readme) covers building,
running a server and the command-line tools.

## Running Barn

- [Operator and debug HTTP listeners](operator-http.md): Prometheus metrics, health probes, debug routes
- [Workload diagnostics](workload-diagnostics.md): diagnosing slow or failing workloads
- [Reducing wasted ticks](reducing-wasted-ticks.md): finding and removing the work Barn throws away and runs again
- [Execution tracing](TRACING.md)
- [Checkpoint recovery](checkpoint-recovery.md)
- [Builtin capabilities and outbound policy](builtin-descriptors.md)
- [Barn extensions](barn-extensions.md): WebSocket listeners, vector search and other things ToastStunt does not have
- [WASM builtins](wasm-builtins.md): adding builtins as WebAssembly components
- [Going back to ToastStunt](going-back-to-toast.md)
- [Profile-guided builds](pgo.md)
- [Bare-metal Barn](bare-metal.md): building for TamaGo and booting under QEMU

## How Barn works

- [Implementation map](go-design.md): which Go package does what, and where Barn differs from ToastStunt on purpose

## How Barn is checked

- [Serializable isolation checking with Elle](elle-isolation.md)
- [Parser fuzzing](parser-fuzzing.md)
- [Memory leak detection](memory-leak-detection.md)

## The MOO language

- [Specification](https://github.com/MongooseMoo/barn/tree/master/spec): the MOO language and builtins as ToastStunt implements them
- [LambdaMOO Programmer's Manual](https://www.hayseed.net/MOO/manuals/ProgrammersManual.html)
