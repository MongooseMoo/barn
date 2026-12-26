# Pin the suite with the checkpoint wait fix

## Goal

Barn's merge queue dropped PR 2602 once because a conformance test restarted the server, probably before its checkpoint was finished. The suite fix is moo-conformance-tests PR 374. Barn runs the pinned suite, so the pin must move for the queue to get it.

Plan: "let's trace down the goodput failure"

- [x] Move the pin: `git diff origin/master -- .github/conformance-suite.sha`. Done when it names the merge of PR 374. | Evidence: only that merge is new since the old pin.
- [ ] Open the pull request: `gh pr create --repo MongooseMoo/barn`. Done when its checks are green and it is merged.

## Next step

Open the pull request and queue it.
