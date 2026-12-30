# Upgrade and roll back

Authorize the local supervisor once for each role. The primary administrator can then choose a version and a target in the Update Center. The commands below only run preflight checks.

## Grant local permission

Verify `setup-updates.sh` from the matching release. For an official native Linux controller, run this check.

```sh
sudo sh setup-updates.sh native controller
```

For the official single-file Compose deployment, check your actual project and configuration path. This example assumes project `hopaxis`.

```sh
sudo sh setup-updates.sh docker controller --project hopaxis --file /opt/hopaxis/compose.yaml
```

After checking the result and taking a backup, append `--apply` to the selected command. It can restart the service or recreate the container. Consult the [Update Center reference](../../docs/update-center.md) before using a custom Compose stack or a different service manager. Keep the Docker socket outside the controller container.

## Roll out in stages

Check for updates and review the release notes and reported capabilities. Upgrade the controller first. Sign in again and wait for Nodes to reconnect. Upgrade a small wave, verify the listeners, order queue and traffic, then continue.

For restricted networks, use a trusted local directory or HTTPS mirror. With fallback disabled and no release index, select a version manually.

## Recover from failure

Review the job and supervisor receipt. If the candidate fails readiness checks, wait for automatic recovery. For manual rollback, check whether a previous build is present or choose a compatible historical release.

Program rollback retains current data. Resolve any compatibility warnings about permissions, metering or pending work in the current version. Restoring a database uses a [separate process](recovery.md).
