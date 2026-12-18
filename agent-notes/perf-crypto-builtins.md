Plan: "Your job: hashing and password builtins." — "Read Toast's implementations ... and Barn's, profile the Go side, and remove the extra work (allocation, hex encoding, repeated setup, a slower algorithm variant). Results must stay byte-identical to Toast's."

- [x] Measure the baseline with bench_differ on the targeted corpus lines plus loop_baseline: `python scripts/bench_differ.py --corpus <scratch>/corpus.txt --repeats 5 --barn-linux <master build> --out <scratch>/before2` | Done when: report has all nine workloads with values matching | Evidence: master build, CPU load 59%/49%, all values match (table below)
- [x] Profile the Go side: `go test ./builtins -run '^$' -bench BenchmarkCryptoBuiltins -benchmem -cpuprofile ...` and an IDKey profile | Done when: each gap has a named cause | Evidence: hmac.New 9 allocs/664 B per HMAC; []byte(string) >32 B alloc in string_hash; salt decode+concat allocs; x/crypto argon2 allocates and zeroes the whole block memory per call and starts a goroutine per lane per slice (half of IDKey wall time in runtime memclr/GC/goroutine handoff)
- [x] Fork x/crypto argon2 (Argon2id only) into internal/argon2 with pooled memory and inline lane 0: `go test ./internal/argon2 -count=1 -bench .` | Done when: outputs equal upstream IDKey for every tested parameter set and the benchmark is faster | Evidence: TestIDKeyMatchesUpstream passes (10 parameter sets x 3 passwords, two rounds, interleaved memory sizes, p up to 255); IDKey(t=1,m=1024,p=1) 1,626,483 -> 581,782 ns/op, 1,050,502 -> 2,242 B/op
- [x] Replace crypto/hmac with an RFC 2104 HMAC over sha1.Sum/sha256.Sum256 with stack buffers; decode keys, binary data and salt input into stack scratch; build salt("$1$") in one buffer; hex digests through a pair table: `go test ./builtins -count=1` | Done when: builtins tests pass and TestHMACDigestMatchesCryptoHMAC matches crypto/hmac for keys 0..200 and messages 0..600 bytes, both algorithms, both output forms | Evidence: ok builtins, ok internal/argon2; StringHmacDefault 9 -> 1 alloc, SaltMD5 2 -> 1 alloc, StringHashDefault 2 -> 1 alloc
- [x] Lint touched packages: `gofmt -l builtins internal/argon2; go vet ./builtins ./internal/argon2; staticcheck ./builtins ./internal/argon2; golangci-lint run ./builtins/... ./internal/argon2/...` | Done when: no output, 0 issues | Evidence: 0 issues (processBlockGeneric moved to blamka_ref.go so the amd64 build has no unused function; GOARCH=arm64 go vet passes)
- [x] Measure after: `python scripts/bench_differ.py --corpus <scratch>/corpus.txt --repeats 5 --out <scratch>/final` | Done when: all values match Toast | Evidence: CPU load 54%/46%, all values match (table below)
- [ ] Open the PR, queue auto-merge, watch checks: `gh pr create --repo MongooseMoo/barn --base master`, `gh pr merge <n> --repo MongooseMoo/barn --auto`, `gh pr checks <n> --repo MongooseMoo/barn --watch` | Done when: checks green and merge queued

## Goal

Close the Barn/Toast per-call gap for argon2, argon2_verify, string_hmac,
string_hash, binary_hmac, salt, crypt and binary_hash (2026-12-18 builtin
bench, origin/builtin-bench-vs-toast experiments/2026-12-18-builtin-bench-vs-toast)
without changing any result.

## Results (net ns per call = min ms / iterations - loop_baseline per iteration)

| builtin | Toast before | Barn before | Toast after | Barn after |
|---|---|---|---|---|
| argon2 | 727,611 | 1,687,990 | 828,110 | 472,365 |
| argon2_verify | 725,286 | 1,363,190 | 861,185 | 468,090 |
| string_hmac | 500 | 1,473 | 507 | 677 |
| binary_hmac | 659 | 1,252 | 662 | 684 |
| string_hash | 195 | 470 | 195 | 340 |
| binary_hash | 316 | 411 | 314 | 363 |
| salt | 196 | 307 | 209 | 253 |
| crypt | 3,837 | 4,459 | 3,813 | 4,530 |

## Decisions and why

- internal/argon2 is a reduced copy of golang.org/x/crypto/argon2 v0.46.0
  (BSD licence kept in internal/argon2/LICENSE). The x/crypto API has no way
  to reuse block memory or to run a single lane without goroutines, and those
  two costs were half of each call. Pass 0 now overwrites blocks
  (processBlock) instead of XORing into zeroed memory, which is what RFC 9106
  specifies and why pooled memory needs no clearing.
- HMAC is computed directly; crypto/hmac is no longer imported by builtins.
  Messages over 256 bytes use one heap buffer for ipad||message.

## Left slower, with measured reasons

- string_hash, binary_hash, salt, string_hmac: the remaining gap is the
  builtin call path (Barn task_id 115 ns vs Toast 27 ns in the 2026-12-18
  per-call table; another agent owns it), the result-string allocation every
  call (formatDigest microbench ~150-200 ns under load, nearly all malloc),
  and Go's crypto/sha256 one-shot wrapper (Sum256 of 43 bytes ~80 ns, of
  which blockSHANI is under half).
- crypt with a DES salt: the CGO-off Linux build (crypto_nocgo.go) calls the
  pure-Go github.com/digitive/crypt DES; Barn's code around it is a prefix
  check and the tick charge. Library speed.

## Surprises

- The workstation was at 50-100% CPU from other sessions during every run;
  the before/after pair above was taken back to back at 59/49% and 54/46%.

## Next step

PR, auto-merge, watch checks.
