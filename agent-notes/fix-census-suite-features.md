# fix/census-suite-features

## Goal
Make the fuzz workflow's builtin census load again (plan fixes A1, A3, A4).
scripts/fuzz_builtin_census.py loads tests/mongoose-conformance through the
suite's validate_test_suite, which failed "suite requires.features names
features missing from features.yaml: ast" once the suite closed its feature
vocabulary (suite PR #306); fuzz.yml checked the suite out unpinned.

## State
- A1 done: parse_ast, unparse_ast, validate_ast, verb_ast yaml declare
  `requires: builtins:` with the AST builtins each calls, not `features: [ast]`.
  feature.ast removed from profile/manifest.go (with its only helper),
  manifest_test.go (now asserts the key is absent) and profiles/barn/profiles.json.
- A3 done: ci.yml shard 3 step "Validate every local conformance file" runs the
  pinned suite's collect_builtin_calls over tests/ (every local yaml).
- A4 done: .github/actions/conformance-suite-sha reads and checks the pin;
  ci.yml's tested job and both fuzz.yml suite checkouts use it, the checkouts
  with `ref: ${{ steps.suite.outputs.sha }}`. Test in scripts/test_fuzz_compute.py.
- Companion suite branch barn-known-difference-features adds
  bracketed_first_index_before_property, unfolded_double_negation and
  no_waif_colon_property to features.yaml and the five profiles (Q's decision).

## Landing order (required)
1. Suite PR (barn-known-difference-features) merges first.
2. This branch then bumps .github/conformance-suite.sha to that suite merge
   commit, in this branch, before it merges. Without the bump the new A3 step
   is red: at the current pin, tests/ has 2 failing files (parse_ast.yaml
   test #9 skip_if no_waif_colon_property, verb_code_layout.yaml test #11
   skip_if unfolded_double_negation). The fuzz census also stays broken until
   the pin carries the three names, because A4 makes fuzz use the pin.
3. The bump moves the pin across 57 suite commits (2cb409f..suite main as of
   this branch), so the full conformance shards run on new suite tests; any
   red there is part of adopting the pin.

## Decisions and why
- requires.builtins: the harness probes builtins live (test_conformance.py
  _has_builtin), so no manifest key is needed on Barn or the fork Toast.
- Toast oracle manifests (profiles/toast/mongoose-{0ff6fd7,99a114d}-wsl-testdb.json)
  still carry feature.ast. Nothing reads it now (profile_gate compares only
  its required keys); left because the plan names only Barn's profiles.json and
  editing the 0ff6fd7 manifest triggers toast-check.yml's oracle rebuild.
- One composite action for the pin read: the same shell would otherwise exist
  three times.

## Surprises
- internal/app git_metadata_test.go's one-second wall-clock bound failed once
  under load (1.1157851s), passed on rerun.
- claude-fix.yml's three suite checkouts are unpinned too; not in this scope.

## Next step
Lead pushes both branches; suite PR first, then the sha bump here, then this PR.
