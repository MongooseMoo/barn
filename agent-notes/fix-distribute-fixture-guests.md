Plan: "yup, your ordering. take care of the stuff you can/should take care of, subagents for the rest"; Q 2026-12-18 on the deleted mongoose.world guests: "only add one"
- [x] Drop barn-ci-06 from GUESTS and the docstring (`python scripts/distribute_fixture.py check`). Done when check reports the pinned fixture on every host. | Evidence: check printed "mongoose.db.new.2026-12-06T0050 (pinned by master): on every host" after sync installed it on barn-ci-05
- [x] Publish (`git push`, `gh pr create`, `gh pr merge --auto`). Done when the PR shows auto-merge enabled. | Evidence: PR #2384 opened with auto-merge enabled

# Fixture distribution after the barn-ci-06 guest was retired

## Goal

Keep scripts/distribute_fixture.py able to reach every CI host after the mongoose.world guest behind mongoose-barn-ci-06 (barn-ci-worker@28, SSH port 22828) was deleted.

## State

Both guests barn-ci-05 and barn-ci-06 (barn-ci-worker@27 and @28) were deleted from mongoose.world around 2026-12-16 (their directories under /var/lib/barn-ci-workers are gone; nothing records why). Q chose on 2026-12-18 to rebuild one. barn-ci-worker@27 was rebuilt from the barn-ci-04 cloud-init and the shared base image and registered as mongoose-barn-ci-05 (group wsl, label barn-merge).

The script contacts every guest in GUESTS and stops at the first SSH failure, so the unreachable port 22828 stopped every sync and check: a new fixture pin would have reached no host. The rebuilt barn-ci-05 also had a new host key; the stale [127.0.0.1]:22827 entries in the workstation known_hosts were replaced after the new key's fingerprint was read inside the guest.

## Surprises

The scheduled sync failed silently while the pin was unchanged, so nothing showed it until a merge-queue job on the rebuilt mongoose-barn-ci-05 waited 60 minutes for a fixture (merge-group run 50444866400, PR #2370).

## Next step

Merge. The stale mongoose-barn-ci-06 runner registration on GitHub is left as is.
