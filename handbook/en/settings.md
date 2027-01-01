# Configure features from one place

Sign in as the primary administrator at `/admin#features`. You can also open **App center → Features** or follow the shortcut in **System settings**.

Search by purpose or paste a setting name. Searching for `HOPAXIS_AI_ENDPOINT` leads to **Models and MCP**. Add a provider, set the compatible endpoint and model ID, and supply an API key if your service requires one. You choose when to contact a provider or enable analysis.

## Choose a category

| Category | Typical actions |
| --- | --- |
| Node permissions | Set global permissions, then narrow the scope for individual nodes |
| Apps & services | Enable an app, manage registration, tickets, payments and source collection |
| Access & security | Set up trusted URLs, certificates, database connections, sign-in and DNS |
| Messages & AI | Connect bots, notification channels, model providers and MCP clients |
| Updates & extensions | Change version checks, add node package mirrors and manage trusted catalogs |
| Deployment | Apply online node settings or export a host configuration |

Existing registration, publication, data collection and outbound messaging choices are preserved when you upgrade.

## Save a service configuration

Supply your administrator password and a second factor if enabled. Saved secrets remain hidden. Leave a credential blank to keep it for the same destination. Enter it again when changing the associated host or account.

Saving an alternate database or listener registers a candidate. Test a database before switching. Try a new HTTPS listener and confirm it from the new address before retiring the old one.

## When a change belongs on the host

A running node can acknowledge approved changes to monitoring and diagnostic settings. For first boot, executable paths, service permissions or container mounts, open **Host configuration**. Select the controller or node and export the reviewed configuration. Apply it locally on the designated host. Keep the original installation manifest for supervised Compose projects.

The [settings reference](../../docs/console-settings.md) includes the detailed steps in Chinese. The [upgrade guide](maintenance.md) explains version checks and rollback.
