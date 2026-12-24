# A11 secondary certification review: pull request 116

- Candidate commit: `28948d51d790954d9da13d2d8e29715c6e677458`
- Candidate tree: `0bf6acdb126144d2f2ccec809bb5e75aad03a101`
- Base: `829fe3328d7cfb9eec17fd026c5377708ad6c898`
- Role: secondary, independent, read-only. Invoked 2026-12-24T04:43:49Z.
- Scope: adversarial review of verifying PocketBase v0.43.2 and v0.43.3 from commits preserved in a hash-pinned
  git bundle when neither the official host nor the mirror has them.

## Summary

No way was found to get unverified or substituted source through the gate. The preserved commits are bound to commit
identifiers that the Go module proxy attests, and the content of all three versions matches the Go checksum database.

## Findings

- Q1 (info, open): v0.43.2 is listed in the exception but cannot currently be the verification target, because the
  proxy recorded it from a branch and not from a tag. It fails closed. The provenance record says this.
- Q2 (info, open): the preserved path is taken on any failure of the mirror fetch, not only when the target commit is
  missing, so the notice may say the mirror lacks a version after another error. The mirror is still needed for the
  older history and every check still applies.
- Q3 (info, open): the current manifest targets v0.43.1, so CI does not import the real bundle. The tests check its
  hash and listed references and use fixtures for the fetch. It was imported and verified end to end in this review.
- Q4 (info, open): the source manifests, the provenance record and its checksums are documentation. The gate and the
  tests do not read the manifests, so a later change to them would not be detected automatically.

No finding blocks the change.

## Adversarial checks

- The bundle matches the pinned hash, lists only the two release tags, requires only v0.43.1, and every one of its 88
  objects is reachable from those tags. It holds 14 commits by the upstream author, with no extra history.
- The exception applies only when the target version and its pinned commit both match the two listed entries. The
  older history must still come from the mirror, and both proxy attestations are required first.
- End to end with the real data and the official host unavailable: the current manifest passes without the bundle; a
  v0.43.3 target passes through the bundle; a ledger missing one commit, a wrong tree and a v0.43.2 target fail.
- Changes to copies of the code (no hash pin, any target allowed, only the tag name checked, no attestation, bundle
  preferred over the official endpoint) were each caught by the tests.
- A search of the new file contents found only a placeholder and a documentation comment about private keys in
  upstream files. No private path or credential was found in the bundle or in the added evidence files.

## Provenance claims

- The Go module `h1` values computed from the three git trees equal the entries of the Go checksum database.
- Each source manifest equals the listing of its commit tree.
- Issues 94 and 95, created on 2026-12-18 and never edited, record the two commit identifiers.
- The proxy records match the statements made about them.
- The date and origin of the clone that produced the bundle, and the history of the official host outage, cannot be
  checked independently. Content addressing and the attested commit identifiers make this unimportant for integrity.

## Tests

- `python3 -m unittest discover -p 'test_version*.py'` in `scripts`: 35 tests passed.
- Module checksum computation, end-to-end gate runs and mutation probes: as described above.

## Limitations

- A tag moved or a release withdrawn on the official host after the proxy record cannot be detected.
- Upstream commits are unsigned; identity rests on the proxy record, the checksum database and the recorded issues.
- CI results of the candidate were not checked. Go tests were not run; no Go code changed.

## Verdict

PASS

The change is narrow and fails closed in the cases tried. The open items are informational.
