# Count string positions in bytes, as Toast does

Plan: "Make it so!"

## Goal

A world written for ToastStunt runs unchanged. The world's own tests, run on
both servers, showed that Barn counts characters where Toast counts bytes, and
that `decode_binary` and `pcre_replace` drop bytes above ASCII from text. The
second is right for stock ToastStunt; Mongoose's keeps them.

- [x] With `BYTE_STRINGS` on, text functions give Toast's answers | `go test ./vm -run ByteStrings` | Done when: ok | Evidence: passes; the wanted values were read from the Mongoose Toast
- [x] With it on, `decode_binary` and `pcre_replace` keep bytes 128 to 254 | `go test ./vm -run 'DecodeBinary|ByteStrings'` | Done when: ok | Evidence: passes; Mongoose's list.cc and pcre_moo.cc have the same range, stock's do not
- [ ] The world's text suites pass on Barn | `run_mongoose_gameplay.py --scenario suites` | Done when: the suites that differed match Toast
- [ ] CI is green | `gh pr checks --watch` | Done when: no failing check
- [ ] Merged | `gh pr view --json state` | Done when: MERGED

## Decisions and why

- Counting characters is documented as deliberate (PR 333), so it stays the
  default and Toast's counting is an option, as number promotion is.
- The setting is one for the process: string values and map keys have no
  runtime to ask. It is made before the world loads.
- With it on, every byte above ASCII takes the path Barn already has for bytes
  outside valid UTF-8, which behaves as Toast treats them.

## Next step

Run the world's suites with this build, then the PR.
