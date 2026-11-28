# Scanner database rotation

`scanner.dbUpdater.enabled` enables a single-writer CronJob for `scanner.dbExistingClaim`.
Use a claim that the Updater and all Scanner replicas can mount simultaneously.
Use `ReadWriteMany` when they can run on different nodes. The Updater needs write
access under `/var/lib/grype` as the configured Scanner UID/GID. The volume
needs room for the retained databases, the incoming archive and its extracted
database. Use one Updater CronJob per claim.

The default schedule is every 12 hours. Choose an internal Grype listing with
`scanner.dbUpdater.dbSource.updateURL`, or set `archiveURL` to import a Grype
database archive. A checksum-qualified archive URL lets Grype verify the source
archive digest. Configure `proxySecretName` and `caConfigMapName` if required.
The Scanner always has a read-only volume and denies all egress. When
`networkPolicy.enabled` is true, provide `scanner.dbUpdater.networkPolicy.egress`
rules for the required database endpoint or proxy. Allow DNS if needed and the
Kubernetes API if `rolloutRestart` is enabled.

An existing Scanner with a database directly under `/var/lib/grype` needs a
valid `current` symlink when switching to the Updater layout. With an empty
claim the Scanner becomes ready after the first successful rotation. To seed
immediately after installing the CronJob, create one Job from it before its
scheduled execution window.

```sh
kubectl -n <namespace> create job --from=cronjob/<updater-cronjob> scanner-db-initial
```

Only validated generations are activated. To roll back manually, suspend the
CronJob, wait for its active Job to finish, and atomically repoint the symlink
to the retained generation on the volume. The Scanner reads the new generation
through the symlink on subsequent scans. Optional `rolloutRestart` patches the
Scanner pod-template annotation after a successful switch.
