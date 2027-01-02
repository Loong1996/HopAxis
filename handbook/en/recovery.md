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

## Reconnect existing nodes after a reinstall

![Recover nodes in Classic with recovery closed by default](../../docs/images/node-recovery-en.png)

1. **Prepare on the original panel.** Upgrade the controller, sign in as the primary administrator, then upgrade Node. Under **Nodes → Recover nodes → View details**, wait until each node is ready. With two-step verification, export the encrypted node recovery file from **Database and backups**. Keep it off the server and separate from the password. It contains encrypted authenticator material. Export a fresh file after changing passwords or authenticators and check synchronization, including nodes that were offline.
2. **Restore the path.** Bring the original domain, port publishing and management relays back online. Prefer a full restore when possible. Otherwise select **Open temporarily** on the new panel. Approve with the current admin credentials. The default window is 15 minutes. Limit it to known IPs or networks.
3. **Verify the previous identity.** Enter the previous admin password. If the old panel required two-step verification, also provide the matching recovery file and a fresh code from the original authenticator. The encrypted file can be loaded during setup. Review the names and IPs, then select only your nodes.
4. **Check traffic before publishing.** Approval stops new requests. Check the recovery history and authenticated heartbeats. Nodes keep their local forwarding rules until a replacement is deployed. Users, subscriptions, orders, full routing relationships and usage history need a complete backup.

Lost your credentials or original endpoint? Create a node on the new panel. Choose **Reconnect existing node** and run the one-time command in a private SSH session on the original host. The local Node must be running v2.16.0 or later. Verify the panel fingerprint and keep the command out of shell history. The command supports standard native, Docker and Compose installations.
