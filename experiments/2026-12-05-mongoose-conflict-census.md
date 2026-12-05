# Mongoose conflict census on December 5, 2026

[Barn #266](https://github.com/MongooseMoo/barn/issues/266) asks which keys account for more than 5% of lost commits at 16 players. On the 06:46 checkpoint, both such keys belonged to the shared Mongoose `$events` delivery queue. The same day's 08:35 checkpoint has a per-announcer delivery batch in place of that queue's shared maps.

## Measurement

- Barn revision `b2be0cbbde344184392037f574e2021d6b4d005e`, Windows amd64, `go version go1.27.1 windows/amd64`, `GOMAXPROCS=32`, Ryzen 9 5950X.
- 06:46 checkpoint SHA-256 `800ccbb07e786f8e1d286f1b3b22207d1da28990b7f7153cf5c5c3f7c8b3d6bf`, the Goodput series pin on that revision. The sound catalog SHA-256 was `0fcdc8d7f909d3e57a801ec1089b69c86fb390b4dc1d85331e25e68e00639318`.
- Ran `TestMongooseRealWorkload` at 1 and 16 players, 5 seconds of warmup and 30 seconds of measurement per level, `GOGC=400`, and a command mix of 35% look, 30% say, 10% inventory, 10% who, and 15% home. Set `BARN_MONGOOSE_STALE_READS=1` for the tracked run and `BARN_MONGOOSE_CENSUS_TOP=4096` to print the bounded table. The control used the same binary and settings with tracking off.

| Players | Goodput | Failed commands | Uncaught exceptions | Commit abort rate | Census losses | Losses on exactly one key | Overflow losses |
| --- | ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 1 | 45/s | 0 | 0 | 0.65% | 63 | 49.2% | 0 |
| 16 | 64/s | 0 | 0 | 48.14% | 10,908 | 73.9% | 0 |

The tracked run ended with `PASS`. The subsequent control stopped before measurement at `snapshot home repair failed: {2, {E_INVIND, "Invalid indirection", 0}}`. Host CPU samples around the tracked run were 40% and 100%, and around the control they were 100% and 60%. These runs provide no idle-host estimate of tracking overhead. Three valid measured pairs remain outstanding. Both modes also retain the baseline typed conflict records and per-key counters, so an on/off comparison would only measure the additional cost of optional tracking.

Three shorter retries on the same checkpoint completed the same startup repair and passed. The failing control log contains only the generic exception result, so it cannot distinguish a nonexistent receiver in a property expression from one in a verb call, including a nested call from a room's `accept`. The harness now retains the native error message and structured frames if the same repair fails again. [MOO property values](https://brn227.brown.wmich.edu/Barn/files/docs/lambdamoo/pm1.8.1/ProgrammersManual_24.html), [MOO verb calls](https://lambda.moo.mud.org/pub/MOO/html/ProgrammersManual_25.html).

The follow-up comparison waited eight minutes for a quiet start on the same host. Across 40 pre-run windows, mean processor use ranged from 21.24% to 78.33%. The chosen admission criteria were a mean of at most 12.5% and a peak of at most 20% across six native processor samples spaced two seconds apart. No window qualified, so no additional measurement started. An idle period on the fixture workstation or a dedicated machine with access to the same pinned inputs is required for the three controlled pairs.

## Keys above 5% of 16-player losses

| Key | Losses | Share of lost commits | Losses per command | Sole mismatch | Stale at first read |
| --- | ---: | ---: | ---: | ---: | ---: |
| `#5959.deliveries` | 10,384 | 95.2% | 4.72 | 7,650 | 4.8% of 8,779 classified losses |
| `#5959.open_deliveries` | 1,417 | 13.0% | 0.64 | 0 | 0.0% of 1,417 classified losses |

One commit can contribute to both rows. The next key (`#53591.air_seen`) appeared in 478 losses (4.4%). `_enqueue` accounted for all 1,417 reported `open_deliveries` losses and was the largest individual root on `deliveries` (1,487), followed by player `say` roots and the background `wake` root. The source checkpoint confirms that `#5959:_enqueue` line 10 appends to a delivery list inside the shared map and lines 24–25 register a new delivery in both maps. `#5959:_deliver_queued` removes the announcing-task entry from `open_deliveries` and reads, updates and removes delivery entries. Independent announcements and their delivery tasks therefore overlap on shared map reads and writes. The first-read timing coverage shows that most classified losses became stale after the read.

Both keys come from the same mechanism documented in [Barn #1682](https://github.com/MongooseMoo/barn/pull/1682), which corrected first-run admission for forks awaited by player commands. The subsequent Mongoose source change removed those map writes from ordinary announcements. Inspecting the 08:35 checkpoint (`4faf8093c82a063b0183a8b2a4735bbceadd94661dc7f7d60c19a66b8a6ffa32`) with `moodb code` shows `_enqueue` lines 8–25 recording the batch on the announcing task and appending to its waif. `_deliver_queued` reads and writes the batch's entries, rest and waiting continuation. The list-valued task-local fallback uses a separate shared registry and is outside the ordinary map-valued announcement path.

## Follow-up on the 08:35 checkpoint

The same tracked harness settings completed with zero failed commands and uncaught exceptions at both levels. At one player it reported 42 lost commits, 57.1% with one mismatch and a 0.37% abort rate. At 16 players it reported 5,736 lost commits, 62.6% with one mismatch, zero overflow losses and a 9.30% abort rate. Neither former delivery-map key appears in the complete census. The newer checkpoint contains other world changes, and the machine load differed, so these two runs do not isolate a goodput or abort-rate effect from the delivery change.

| Key | Losses | Share | Sole mismatch | Losses per command |
| --- | ---: | ---: | ---: | ---: |
| Global verb memo shape | 1,228 | 21.4% | 535 | 0.09 |
| `#53591.air_seen` | 1,032 | 18.0% | 820 | 0.08 |
| WAIF `4be52763adbab7a970dcdcb4af421df0` | 672 | 11.7% | 270 | 0.05 |
| Global property memo shape | 597 | 10.4% | 4 | 0.05 |
| WAIF `6656185060b790f2a3a9685e85236cbd` | 544 | 9.5% | 177 | 0.04 |
| WAIF `09592d4caa41b74712bb01bbe29b9648` | 401 | 7.0% | 133 | 0.03 |
| WAIF `98f3f5b29305e47924841488499bc417` | 343 | 6.0% | 177 | 0.03 |
| WAIF `1685c62215051074b1ee1fed8d042adb` | 342 | 6.0% | 155 | 0.03 |
| WAIF `0f18bb0138811b3a204d0df4af932299` | 330 | 5.8% | 128 | 0.03 |
| WAIF `53df046d5a21f475ba50dfa536e37d21` | 312 | 5.4% | 74 | 0.02 |
| WAIF `0ebfbda7949dd4a94388c44a90effc85` | 294 | 5.1% | 73 | 0.02 |
| WAIF `6a084b63b35de10a8ecadf943f924f5a` | 293 | 5.1% | 105 | 0.02 |
| WAIF `cdbd3bd4a831e0daa240e2efd4b95a9f` | 291 | 5.1% | 93 | 0.02 |

- `#53591:room_air` lines 6–8 read the complete room cache and lines 21–23 update the complete map on a miss. The diagnostics attribute writes to line 23 on `say` paths. Of 1,032 classified losses, 11.7% were stale at the read. The entire cache is a shared read-modify-write even though its entries are keyed by room.
- The two shape rows are global generation checks. `db/store/store_txn_validation.go` compares the property or verb memo catalog's shape timestamp against the reader's clock and records a conflict without a source object. The census cannot tell which particular generation increments changed the relevant lookup.
- The WAIF rows identify individual persistent WAIFs and losing tasks. The captured diagnostics do not identify their writer sites or WAIF class, so the mechanism for these rows remains unresolved.
