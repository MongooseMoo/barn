# Compare two worlds as the game itself exports them

Plan: "I bet we can use $porting_utils to make the prospect less scary. think specifically about upgrading the fuzz job with comparing two worlds as dumped from their in-world representations from the in-moo tooling?" and "Make it so!"

## Goal

Toast on a save, Barn on the same save, and Toast on Barn's save each export
their world through `$porting_utils:export()`, and all three must match.

- [x] The comparison tool passes its tests | `python -m unittest test_compare_world_exports` | Done when: OK
- [ ] One command runs the three exports and the comparison | `python scripts/compare_world_exports.py` | Done when: it reports the live save's three worlds equal
- [ ] The fuzz job runs it on generated worlds | `python scripts/toast_reads_barn_db.py worlds` | Done when: a cycle compares exports
- [ ] CI runs it on the pinned Mongoose save | `gh pr checks --watch` | Done when: the check is green and prints only counts
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## State

`scripts/compare_world_exports.py` compares two export files. On a real save
(165,057 records, 819 MB each) it takes about 20 seconds.

## Decisions and why

- Records are compared as bytes. The one allowed difference is the numbering of
  WAIFs or anonymous objects of equal content that are keys of one map, which a
  server orders by memory address. The tool pairs the numbers, follows the
  pairs through the definitions, requires them to be one to one, and holds
  every record that mentions one to the pairing.
- Only counts are printed unless `--details` is given: an export of a live game
  holds players' data and this repository's logs are public.
- Barn must be built with `-tags aspell`; without it, calls to spellcheck() are
  rewritten to call_function() on load and the verbs differ.

## Next step

Make Barn's own export finish in reasonable time (it slows as it goes), then
add the three-export command.
