# Back up and migrate

Changing database engines, moving the controller and restoring old data are different operations. Record the version, controller fingerprint, TLS configuration and active writer before you begin.

## Export a backup

Check database health, then export an encrypted snapshot. Keep its digest and passphrase separately. Automatic snapshots use `update-backup.key` in the data directory. Store that key separately as well. Exclude all of these secrets from support reports.

## Switch database engines

HopAxis supports SQLite, MySQL 8.4 and PostgreSQL 17. Prepare an empty external database and a dedicated user. Put `main.mysql.dsn` or `main.postgres.dsn` under `database-targets/` in the data directory. The service user must own the directory (0700) and private file (0600).

Test the empty target. Verify the backup location and database name, approve the copy and wait for table verification. Sign in again and check the receipt, Nodes, accounts and orders. Keep the old store retired. Use [controller handoff](../../docs/handoff.md) if you are moving the same identity to another server.

## Recover data

Web recovery accepts encrypted primary snapshots up to 2 GiB with matching identity and certificate configuration. If the original controller is gone, first isolate all original writers and copies. Use the matching program in an empty directory. Check the digest and original fingerprint against your records.

```sh
hopaxis restore --primary --help
```

Reconcile payments, revoked access, listener states and pending work since the backup. Confirm there is only one writer before reconnecting Nodes. See the [database guide](../../docs/databases.md).
