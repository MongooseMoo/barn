<!-- codex-stop: 01a22f21-d206-7281-86aa-423016050fd3 -->
- [x] Compare the reported anonymous property error with existing fixes and the oracle result. | Evidence: recorded differential, VM tuple producer, eval formatter, and Toast emergency output source.
- [x] Verify the ordinary receiver path and draft the repair or disposition. | Evidence: both cases of TestEvalPrintsAnonymousMissingPropertyReceiver match the recorded output using the shared public formatter.
- [ ] Monitor published hosted CI.

# Barn issue 1321

Preserve an anonymous receiver in the missing-property diagnostic.

The original ToastDifferential run records the same E_PROPNF code and
message on both engines. The only difference is the receiver in the
printed value tuple: Toast's `*anonymous*` versus Barn's internal
`*#4611686018427387904` notation.

The VM already places the actual receiver in the value tuple on both
property read and assignment. The differential wraps that tuple as a
normal MOO return, and runs Barn's `eval --file`, whose `resultLine` uses
the internal value formatter. Toast's `unparse_value` and Barn's
`builtins.PublicLiteral` already specify the recorded public spelling
recursively. The regression uses the producing eval output boundary and
asserts the caught receiver is still the same anonymous object.

The test reproduced the numeric object ID for both reading and assigning
the absent property. After changing the eval output to use PublicLiteral,
both exact-text cases pass (`dbtool 0.228s`). This changes display only.
It keeps the production receiver identity, which the test checks explicitly.
The reported Toast result supplies the expected text. The pinned Toast
source also uses its public literal formatter at its emergency-mode output.
