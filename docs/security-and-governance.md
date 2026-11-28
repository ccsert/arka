# Supply chain security and proxy governance

Configure identity, repository grants, and request policy together. Use the Console to verify the effect of a change, then test real package requests with the identity that will publish or consume artifacts.

## Credential encryption and identity

Supply a stable `ARKA_CREDENTIAL_KEY` to all replicas and the migration process. Protect the key separately from database backups and follow the [secret rotation handbook](OPERATIONS.md) for independent signing keys and upstream credentials.

Configure OIDC or LDAP under Access. Confirm read and write grants for the actual repository and Group member, and give service accounts scoped tokens with expiry. Verify both the allowed and denied cases after updating groups, roles, or selectors.

## Portable CSEL and Routing Rules

Portable CSEL grants can narrow repository access by path or coordinates. For example, `format == 'raw' && path =^ '/samples/'` grants scope under `/samples/` when used in a repository grant. Run selector preview against representative allowed and denied paths. A matching selector still requires the relevant principal and repository grants.

Routing Rules control which Proxy requests reach the upstream. Use the live rules tester on a matching and a nonmatching path, then verify with real protocol clients. During a Nexus migration, use the [cutover reconciliation](migration-nexus3.md) to review unmappable expressions and rule bindings.

## Egress, repository offline mode, and release cooldowns

Configure an outbound proxy and private CA at the system level, then apply repository policy where needed. After enabling offline mode, verify a previously cached package and an uncached request individually. Release-age gates depend on trustworthy upstream release timestamps. Test an existing eligible release and a recent release using a cold cache, and check policy, metadata cache, and negative cache state separately.

## Download quarantine and the external scanner

Download quarantine evaluates a binary against the configured policy before delivery. Verify a pending, allowed, and denied download when introducing a policy. Check the resulting scan reports and SBOMs against the asset SHA-256. Group can reuse compatible evidence for matching content across readable members.

Deploy `arka-scanner` separately with the scanner API credential, Syft, and Grype. For an isolated environment import a vetted vulnerability database and verify reports against a known asset. See the [external scanner guide](guides/scanner.md) for configuration and offline updates.
