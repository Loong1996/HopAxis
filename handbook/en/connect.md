# Connect your first Node

Each forwarding host runs a Node. Its business address is used by clients and adjacent hops. The controller URL is for registration, configuration and reporting.

## Prepare a package source

In the Node packages view, select the version, CPU architecture and installation type. Use a verified mirror, controller cache or offline archive. The new host must be able to reach the download URL. For isolated networks, see [local distribution](../../docs/distribution.md).

## Enroll from the console

1. Open node management and choose to add a node. Enter its name, service address and port pool, for example `20000-20999`. Exclude reserved and management ports.
2. Confirm the HTTPS address reachable from this host. Choose a native service or Docker Compose and grant only the maintenance permissions needed.
3. Preview, save and run the generated command in a trusted terminal on this host. Compare the full controller public key fingerprint against a trusted startup log.
4. Wait for the token prompt, then issue a single-use enrollment token in the console. Paste it into the hidden prompt within ten minutes. Keep it out of commands, screenshots, URLs and support tickets.

## Verify the connection

Check the authenticated heartbeat, version, node identity and advertised drivers. You will test the data path separately in the next chapter.

Keep existing keys and data during a temporary outage. For a replacement machine, use the [replacement workflow](../../docs/onboarding.md) and verify the new heartbeat before retiring the original.
