<!-- codex-stop: 01a24dd8-9a94-7533-9517-13ae54a1424f -->
- [x] Matcher fix and focused test | Evidence: unpatched Barn returned #8 for " me " and failed; fixed Barn reported 2 passed, including capability admission
- [x] Verify the managed WSL oracle including capability admission | Evidence: 2 passed; capability admission and quoted_object_whitespace each PASSED
- [x] Draft the PR body with Closes #1938 | Evidence: PR body below

## Goal

Preserve post-tokenization whitespace in direct and indirect object matching.

## State

The managed run reproduced the issue with `reviewobject " me "`. Unpatched Barn returned `{" me ", #8}` and ToastStunt returned `{" me ", #-3}`. After removing the second trim, both engines passed the regression and capability admission. The managed reports are in `.tmp/conformance/toast.xml`, `.tmp/conformance/barn-before.xml`, and `.tmp/conformance/barn-after.xml`.

## Decisions and why

Exercise real commands through the managed harness so tokenization and object resolution both run through their normal entry points.

Leave tokenization in place and preserve every character it leaves in the object string. The programming-target parser trims its object text before calling the same matcher.

## Surprises

A quoted single space matched the test object with a leading space under ToastStunt. The case checks that it resolves rather than expecting a failed match.

## Next step

Parent publishes the commit and opens the PR.

## PR body

Match direct and indirect object names with the whitespace preserved by command tokenization. A quoted `" me "` no longer resolves to the connected player, and a quoted name with surrounding spaces can match an object with those spaces in its name.

The managed regression covers the original input, a quoted single space, an ID surrounded by spaces, and a real indirect object with a spaced name. Stock ToastStunt and fixed Barn each passed the regression and capability admission.

Closes #1938
