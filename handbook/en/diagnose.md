# Troubleshoot a deployment

Start where the failure occurs. Record the time, program version, job ID and last successful acknowledgement. Keep environment values, credentials, cookies, tokens and raw archives out of shared logs.

## Panel unreachable

Check the address printed at installation, local HTTPS port, container mapping and SSH tunnel. Run this on the default Docker host after independently verifying the public CA.

```sh
curl --cacert /opt/hopaxis/controller-ca.pem https://127.0.0.1:9810/healthz
```

`HOPAXIS_LISTEN` is the process bind address. `HOPAXIS_ADVERTISE` is the HTTPS origin that Nodes should use. Supply `HOPAXIS_TLS_CERT` and `HOPAXIS_TLS_KEY` together. Check DNS, port publishing and proxy routing. After an unreachable trial, allow the 180-second recovery window and check [HTTPS settings](../../docs/panel-setup.md).

## Enrollment fails or a Node goes offline

Verify `HOPAXIS_CONTROLLER`, `HOPAXIS_NODE_ID`, `HOPAXIS_FINGERPRINT`, system time and certificates. The first connection can read a management proxy from `HOPAXIS_PROXY_FILE`. Preserve direct access or TLS passthrough for mutual TLS. Use separate mirrors for installer downloads.

## Database initialization or write failure

Check `HOPAXIS_DATA`, `HOPAXIS_DB_DRIVER` and `HOPAXIS_DB_DSN_FILE`. Keep separate data directories for the two roles. Verify the database user, TLS hostname, available space, file permissions and writer lock. Copy the redacted diagnostic from database settings. If a switch was interrupted, keep the original files and follow [recovery](recovery.md).

## Download or update failure

Check architecture, version folder, `SHA256SUMS`, `HOPAXIS_MIRRORS` and `HOPAXIS_MIRROR_ONLY`. `HOPAXIS_UPDATE_INDEX` controls discovery. `HOPAXIS_PACKAGE_DIR` points at local releases. Investigate digest or version mismatches with your trusted source. Keep verification enabled.

## Portal or callback failure

| Symptom | First checks |
| --- | --- |
| `/portal` returns 404 | Enable the customer app and pass the `X-HopAxis-Portal` response header through your proxy |
| Payment appears unsettled | Verify `/api/v2/pay/hook/{provider}`, order ID, amount and currency. Use merchant lookup before recovery |
| Sign-in redirect fails | Verify the exact origin, port and path, for example `/api/v2/portal/federation/callback/google` |
| Bot does not respond | Check the delivery mode, signature headers and `/api/v2/bots/telegram` or `/api/v2/bots/discord` |

Preserve the original method, body, parameters and signature headers. See [payments](../../docs/payments.md), [sign-in](../../docs/federation.md) and [diagnostics](../../docs/monitoring-v24.md).
