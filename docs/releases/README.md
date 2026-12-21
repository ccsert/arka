# Writing Arka release notes

Add `docs/releases/vX.Y.Z.md` to the commit that will be tagged. RCs get their own note. The release workflow checks it **before** publishing any artifacts. GitHub displays the authored text first and a manifest-derived install and verification appendix last.

Start with what changes for an operator, developer or CI owner, not an asset list or a dump of commits. Use an overview, then group changes by workflow: registry clients, migrations, security/identity, operations and CLI. Explain the previous behavior, what changed, who is affected and what to do. Link tested guides and issue/PR references where useful. Publish a short Chinese summary under `## 中文摘要` when it helps the audience.

Keep these top-level sections in every note:

| Section | Required content |
| --- | --- |
| Highlights | The two or three changes worth knowing and who benefits. |
| Changes by area | User-visible additions, behavior changes, fixes, affected endpoints or commands, and any required configuration. |
| Upgrade and rollback | Source version, backup and migration steps, post-upgrade checks and the boundary where image-only rollback stops being safe. |
| Compatibility and known limitations | Tested client/runtime versions, deprecated behavior, unsupported or unverified scenarios, and practical mitigations. |
| Verification | Exact test scope, environment, pass/fail/skip and evidence links. Separate fixture, real-client and production testing. |

The validator checks structure, not truth. Review every claim against evidence, especially wording like “drop-in,” “all clients,” or “zero downtime.” If a map is incomplete, label it; do not present skipped tests as passed. Keep checksums, OCI digests and signer identity out of the authored note: they come from the candidate manifest. See [v1.1.0](v1.1.0.md) for a worked example.
