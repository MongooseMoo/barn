<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Confirm #1499 and record its disposition. | Evidence: The 256-entry benchmark dropped from 11.78–12.24 ms to 0.684–0.686 ms per construction. The fingerprint and fork-source compatibility checks passed.
- [ ] Follow any published fix through checks, merge, and issue closure.

# Investigate Barn issue 1499

`builtins.NewRegistryFromDescriptors` calls `compiler.New` from `builtins/descriptors.go:243`. `compiler.New` rebuilds, sorts, and formats all names for every ID prefix before hashing it. Sort names and encode pairs once, then hash the same name-ordered bytes for each distinct cutoff. Preserve existing accepted fingerprints because the compiler uses them to check saved or previously compiled bytecode.

`compileUncached` and `compileNativeVector` each compute `parser.ElseIfArms` for statement numbering. `forkSources` performs the same recursive walk a second time for a program containing forks. Pass the first map to fork formatting so it uses the same AST annotations.

With `go test ./compiler -run '^TestBuiltinLayoutFingerprints$' -bench '^BenchmarkCompilerNewBuiltinLayout$' -benchtime 500ms -count 3`, construction fell from about 4.04 MB and 36,328 allocations per operation to about 71 kB and 910 allocations. This measures registry compilation setup using a synthetic 256-entry map; it is not a server throughput measurement. SHA-256 still hashes each distinct cutoff in the existing encoding, so the remaining prefix work is quadratic.
