# Operations, cleanup, and arkactl

Use an `arkactl` profile for the target instance. Use `--json` for CI and capture the final state as well as any initial job response. The [production operations handbook](OPERATIONS.md) covers backup, restore, key rotation, and disaster recovery.

## Routine checks

- Check service health and readiness separately. Review PostgreSQL, blob storage, background jobs, and scanner availability in the Console.
- Inspect usage from the storage pool through to individual repositories. Review configured quotas and alarm thresholds against the current repository and pool usage.
- Compare Prometheus signals with a real client operation when diagnosing latency or errors. Review upstream cache behavior and download redirects as separate steps.

## Retention and directory deletion

Preview retention candidates before applying policy. Keep the exact preview and inspect the affected repositories, paths, and object counts. Because multiple assets can reference a blob, review the result of asset cleanup separately from blob garbage collection.

For a Hosted directory, use the directory deletion preview and verify the exact path and descendant asset counts. Archive the preview before confirmation. Check repository visibility and audit records after deleting the directory. See the [management API reference](api-reference.md) for operations and request schemas.

## Rehearse changes with isolated data

Run the [native client matrix](../scripts/cli-matrix-all.sh) by wave or selected formats. Use the [Nexus cutover verification](../scripts/verify-nexus3-live-migration.sh) to rehearse migration, retries, and gates. Verify recovery in an isolated project with the matching PostgreSQL backup, blob snapshot, and credential keys before reopening production traffic.
