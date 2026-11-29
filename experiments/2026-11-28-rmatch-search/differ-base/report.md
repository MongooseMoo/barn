# bench_differ 2026-11-28 16:12:33

- db: `C:\Users\Q\code\moo-conformance-tests\src\moo_conformance\_db\Test.db` sha256 `1a3f23ebb549e02ccf5341668425118fcdc935b977096add87bc2a8ef29d408e`
- toast: `/root/src/toaststunt/build-release/moo` (WSL Debian)
- barn binary: `C:\Users\Q\code\barn-perf-1262-rmatch\experiments\2026-11-28-rmatch-search\differ-base\barn_linux` sha256 `148dd6dc8499d185c4d1bdf38ce88438c3fc8405cf67e96ad27a8f261952bcf3`
- driver checkout: `C:\Users\Q\code\barn-perf-1262-rmatch-base` @ 6820f211 (may differ from a supplied binary's source)
- repeats: 5 (interleaved); timing = in-MOO ftime(1) bookends around eval()
- lane wall clock: toast 4.0s, barn 12.0s

| workload | toast ms (med/min) | barn ms (med/min) | barn/toast | n | values |
|---|---|---|---|---|---|
| rmatch_long_end_1k | 1.46 / 1.40 | 173.55 / 171.88 | 118.49x | 5/5 | match |
| rmatch_long_none_1k | 9.61 / 9.15 | 485.77 / 482.23 | 50.54x | 5/5 | match |
| rmatch_long_start_1k | 10.72 / 10.30 | 495.09 / 491.93 | 46.20x | 5/5 | match |
| rmatch_short_extended_10k | 11.44 / 9.92 | 67.71 / 64.86 | 5.92x | 5/5 | match |
| rmatch_short_bol_10k | 11.16 / 10.52 | 58.58 / 51.05 | 5.25x | 5/5 | match |
| rmatch_short_literal_10k | 10.57 / 9.89 | 47.20 / 32.57 | 4.47x | 5/5 | match |
| rmatch_short_none_10k | 6.36 / 5.83 | 27.53 / 26.48 | 4.33x | 5/5 | match |
| rmatch_short_word_10k | 11.45 / 10.25 | 46.03 / 40.30 | 4.02x | 5/5 | match |
| rmatch_short_class_10k | 10.92 / 10.38 | 40.03 / 34.09 | 3.66x | 5/5 | match |
| rmatch_short_capture_10k | 13.17 / 12.47 | 41.42 / 34.55 | 3.14x | 5/5 | match |
