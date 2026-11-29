# bench_differ 2026-11-28 16:12:55

- db: `C:\Users\Q\code\moo-conformance-tests\src\moo_conformance\_db\Test.db` sha256 `1a3f23ebb549e02ccf5341668425118fcdc935b977096add87bc2a8ef29d408e`
- toast: `/root/src/toaststunt/build-release/moo` (WSL Debian)
- barn binary: `experiments\2026-11-28-rmatch-search\differ-new\barn_linux` sha256 `712bd8625de34b09d3563827943e1217d8e50eabe1b9228cc8d983657da311bd`
- driver checkout: `C:\Users\Q\code\barn-perf-1262-rmatch` @ 6820f211 (may differ from a supplied binary's source)
- repeats: 5 (interleaved); timing = in-MOO ftime(1) bookends around eval()
- lane wall clock: toast 5.1s, barn 5.5s

| workload | toast ms (med/min) | barn ms (med/min) | barn/toast | n | values |
|---|---|---|---|---|---|
| rmatch_long_end_1k | 1.51 / 1.39 | 22.35 / 21.95 | 14.80x | 5/5 | match |
| rmatch_long_start_1k | 10.52 / 10.18 | 70.26 / 66.79 | 6.68x | 5/5 | match |
| rmatch_long_none_1k | 9.35 / 9.27 | 61.81 / 59.08 | 6.61x | 5/5 | match |
| rmatch_short_extended_10k | 10.86 / 10.42 | 64.06 / 59.29 | 5.90x | 5/5 | match |
| rmatch_short_class_10k | 10.70 / 10.50 | 33.29 / 30.45 | 3.11x | 5/5 | match |
| rmatch_short_word_10k | 10.71 / 10.54 | 26.26 / 23.70 | 2.45x | 5/5 | match |
| rmatch_short_bol_10k | 10.64 / 10.03 | 24.14 / 21.98 | 2.27x | 5/5 | match |
| rmatch_short_literal_10k | 10.48 / 10.31 | 23.48 / 21.50 | 2.24x | 5/5 | match |
| rmatch_short_capture_10k | 12.51 / 12.01 | 25.02 / 22.31 | 2.00x | 5/5 | match |
| rmatch_short_none_10k | 6.17 / 5.51 | 8.50 / 7.73 | 1.38x | 5/5 | match |
