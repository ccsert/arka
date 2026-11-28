# Security policy

## Supported versions

During the prerelease period, security fixes target the latest tagged release candidate and the development branch. After 1.0 general availability, fixes target the latest patch of the current stable minor release. Upgrade to the latest supported build on your release line. Security reports for older versions can help identify issues that still affect a supported release.

## Report a vulnerability privately

Use [Report a vulnerability](https://github.com/ccsert/arka/security/advisories/new) to open a private GitHub Security Advisory. Include the Arka version or commit, relevant deployment and authentication configuration, the affected component, observed impact, and sanitized diagnostic evidence. Keep credentials, signing keys, tokens, and customer data out of reports and attachments. Reserve public issues and pull requests for non-sensitive bugs and coordinated disclosure after a fix is ready.

The maintainers aim to acknowledge reports within **3 business days**, provide an initial assessment or status update within **10 business days**, and coordinate a disclosure date once the fix and upgrade guidance are ready.

For maintainers, enable **Private vulnerability reporting** in the repository's security settings before launch. See [GitHub's setup instructions](https://docs.github.com/en/code-security/how-tos/report-and-fix-vulnerabilities/configure-vulnerability-reporting/configure-for-a-repository).

## Security baseline

- Recoverable credentials use versioned AES-256-GCM encryption. See the [operations handbook](docs/OPERATIONS.md) for key rotation and backup procedures.
- OIDC validates the issuer, audience, expiry, nonce, and signature against the provider's JWKS. Trusted proxy CIDRs and rate limits bound which forwarded identities and request rates Arka accepts.
- Authorization and Portable CSEL evaluation fail closed. Nexus 3 cutover readiness blocks traffic switching when security or policy reconciliation remains unresolved.
- Enabled scan policies gate downloads on accepted evidence. The standalone [scanner](docs/guides/scanner.md) supports offline vulnerability data and digest-based evidence reuse across group members.
