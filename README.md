# HopAxis

**English** · [简体中文](README.zh-CN.md) · [Handbook](https://loong1996.github.io/HopAxis/en/) · [Release v2.13.0](https://github.com/Loong1996/HopAxis/releases/tag/v2.13.0) · [Offline guide](https://github.com/Loong1996/HopAxis/releases/download/v2.13.0/HopAxis-docs.zip)

HopAxis manages **TCP and UDP forwarding** across Linux hosts. Define entry ports, fixed IX relays and access rules once in a route template. Choose a destination, preview the path and check that every affected node has applied the change.

<p align="center">
  <img src="docs/images/qinglan-desktop-en.png" width="73%" alt="HopAxis desktop console with five example routes, entry ports and reported traffic">
  <img src="docs/images/qinglan-mobile-en.png" width="21%" alt="The same routes in the mobile console">
</p>

The screenshots show Qinglan Ferry, the default theme in **v2.12.0**, with local test nodes. Existing published themes are preserved on upgrade.

## Install the panel

On a new Linux host with Docker Engine and Compose v2, run this in a trusted root shell. The command executes the [installer](https://github.com/Loong1996/HopAxis/blob/main/scripts/install-panel-docker.sh). For remote nodes, [configure a reachable HTTPS address](https://loong1996.github.io/HopAxis/en/connect.html) before installation.

```bash
curl -fsSL https://raw.githubusercontent.com/Loong1996/HopAxis/main/scripts/install-panel-docker.sh | bash -s -- install --language en-US
```

The panel listens on `127.0.0.1:9800` by default. For a remote server, run this on your computer and keep the tunnel open.

```sh
ssh -N -L 127.0.0.1:9800:127.0.0.1:9800 user@server
```

1. Verify the certificate and read the initial password using the paths printed by the installer. Sign in to the [admin console](https://127.0.0.1:9800/admin) and finish the six-step setup. Keep mTLS as the default or configure a [dedicated node channel](docs/secure-channels.md). [Connection audit](docs/connection-audit.md) is opt-in through the plugin center.
2. In the [admin console](https://127.0.0.1:9800/admin), open **Nodes**, add a node and copy its enrollment command. Run it once on the forwarding host. Keep the command private.
3. [Create your first route](https://loong1996.github.io/HopAxis/en/route.html) and test it with the destination application. Customers sign in at [the root URL](https://127.0.0.1:9800/) or `/portal`.

The controller manages configuration. A separate Node forwards traffic, even when it runs on the controller host. Remote nodes need their own path to the controller.

## Next steps

- [Native, Docker and offline installation](https://loong1996.github.io/HopAxis/en/) · [Upgrade and rollback](https://loong1996.github.io/HopAxis/en/maintenance.html) · [Troubleshooting](https://loong1996.github.io/HopAxis/en/diagnose.html)
- [Access rules](https://loong1996.github.io/HopAxis/en/access.html) · [Self-service plans](https://loong1996.github.io/HopAxis/en/plans.html) · [Apps and themes](https://loong1996.github.io/HopAxis/en/extensions.html)
- [Feature settings](https://loong1996.github.io/HopAxis/en/settings.html) · [API and SDKs](sdk/README.md) · [Migration from realmctl](docs/migration.md) · [Third-party licenses](licenses/)

## Build from source

Go 1.26.12 can build the checked-in panel assets directly.

```sh
go build -trimpath -o bin/hopaxis ./cmd/hopaxis
```

After editing the [React frontend](https://github.com/Loong1996/HopAxis/blob/main/frontend/README.md), regenerate and verify its assets before the Go build.

```sh
cd frontend && npm ci --ignore-scripts && npm run build && npm run check
```
