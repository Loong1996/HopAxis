# Connect your first Node

Each forwarding host runs a Node. Its business address is used by clients and adjacent hops. The controller URL is for registration, configuration and reporting.

In System settings, choose Node connection address to use automatic detection or set a fixed HTTPS origin. Expand the address in the wizard for a one-time override. If an IX cannot reach the panel, an online front node can relay management messages.

## Prepare a package source

The package cache is enabled by default. In the Node packages view, select the version, CPU architecture and installation type. Use a verified mirror, controller cache or offline archive. The new host must be able to reach the download URL. For isolated networks, see [local distribution](../../docs/distribution.md).

## Enroll from the console

1. Open node management and choose to add a node. Enter its name, service address and port pool, for example `20000-20999`. Exclude reserved and management ports.
2. Confirm the HTTPS address reachable from this host. Choose a native service or Docker Compose and grant only the maintenance permissions needed.
3. Preview, save and run the generated command in a trusted terminal on this host. Compare the full controller public key fingerprint against a trusted startup log.
4. Wait for the token prompt, then issue a single-use enrollment token in the console. Paste it into the hidden prompt within ten minutes. Keep it out of commands, screenshots, URLs and support tickets.

## Verify the connection

On v2.6.1, native Linux and Docker nodes accept on-demand management by default. Clear any permissions you do not need in the installation wizard. Installing a node does not enable BBR or create forwarding rules. Shutdown and plaintext FXP require separate approval.

Primary administrators can open **Node permissions** in node details. Yellow indicates a dependency to check. Gray indicates a local opt-out. Set unwanted options to `0` before upgrading an existing node. See the [permission list](../../docs/node-permissions.md).

Check the authenticated heartbeat, version, node identity and advertised drivers. You will test the data path separately in the next chapter.

Keep existing keys and data during a temporary outage. For a replacement machine, use the [replacement workflow](../../docs/onboarding.md) and verify the new heartbeat before retiring the original.
