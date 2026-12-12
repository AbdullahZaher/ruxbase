# Preserved c9 independent assessments

These are the unchanged A11 Primary and Secondary assessment artifacts for the superseded PR #90 application candidate `c9d928aa9600136a86e1563ec60ebb57eae1ff5c`, tree `f02f426055c7a5c37465c32e4609908f28b4b44c`, base `73c17a053978cf78bea5bfc7d0ea1c12cb93697b`.

Both assessments returned `REQUEST_CHANGES`. Primary independently reproduced the reserved-identity membership-table probe failure on PostgreSQL 17 and 18. Secondary source-traced a joined tenant-authority error path that could be treated as a normal realtime denial; it did not claim end-to-end cursor-loss reproduction. In a separate A01 follow-up, the joined-authority case was reproduced against the immutable c9 snapshot on PostgreSQL 17 and 18: the injected membership failure occurred, but the connected client was not discarded. The extra test source and raw RED logs below preserve that result. These c9 results are not certification for a later candidate.

The reports and JSON records are byte-for-byte copies of the agents' completed scratch outputs. The Primary's deterministic failure logs are also copied unchanged. Original full review inventories, build/test logs and all other agent artifacts remain in their separate scratch directories. The `report.path` fields in these failed records name the originally requested certification paths; the records are intentionally stored here outside `certification/pr-90/` so the required gate does not interpret a REQUEST_CHANGES record as final certification.

SHA-256:

| File | SHA-256 |
| --- | --- |
| `a11-primary-report.md` | `6ec282df108486e61f1d701f7c55e9d118ce854c937056ce6d6286242eed588c` |
| `a11-primary-record.json` | `8d72f626a72ebf3890d7d60bc41f9402b6d9898985d7c3f76bf72af055973edc` |
| `a11-primary-reserved-identity-pg17.log` | `f4959826b8c849eb77dd766ec566d3f982b27daa9008f2836c8f68842a2d8e59` |
| `a11-primary-reserved-identity-pg18.log` | `53b5e167ebc1b881d2018c71fce5128fc5a0227302cae4b44c4abb486b6e0a06` |
| `a11-secondary-report.md` | `4f99fa5461f0aa7bceee89cdc7b1f4f059815225d07f0a66fe117fa97bebb87d` |
| `a11-secondary-record.json` | `ab4f47f99ed81fd00dc67878d29c18ae88591d8459c26631d7cf2fbdb2831353` |
| `a01-joined-authority-red-test.go.txt` | `e61ddea6fe6258c6bccf02e76f1344aa6ab0af804fd0a5fb9751c28c7f74c751` |
| `a01-joined-authority-red-pg17.log` | `77007bef6d0dd741440b6044638b3c786de2dda5d871aea0aae2908026e14aa8` |
| `a01-joined-authority-red-pg18.log` | `8dbb8b1395fa26087cc32d755693e1d737fbaba6a39e23502c5ae33672a77164` |
| `a01-joined-authority-red-exit.txt` | `cff8f6233e359c3c561c6fb390078d3dc86bdcc455800dfb5a7af7d8db10e43d` |
