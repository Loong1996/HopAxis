# Choose apps, permissions and themes

Open **App center** from `/admin`. If you only want to change your language or light and dark modes, use **Language and appearance** in your own browser.

## Configure a feature

Open **App center → Features** or visit `/admin#features`. The [panel settings reference](../../docs/console-settings.md) covers built-in apps, node permissions, AI, connections and service settings.

1. Choose the application or operation. Read its requirements and check whether the host already provides the component.
2. For node permissions, choose all nodes or a specific node. A node may narrow the global permissions. Local restrictions still apply.
3. Review the affected scope before saving. Granting permission does not change the kernel or start a task. Public pages, customer registration, source IP collection and outbound messages keep their own settings.

For a running node, use [Node settings](../../docs/node-settings.md) and wait for the node to acknowledge the change. For startup options, file paths or host permissions, use the [host deployment workspace](../../docs/host-settings.md). These two references are in Chinese.

## Pick an extension

| Need | Open |
| --- | --- |
| Enable billing, tickets, DNS or alerts | Built-in apps |
| Install a signed business module or theme | Catalog |
| Manage plugin pages and authorized node operations | Plugins |
| Add connectors to a controller-only build | Native components |
| Change the look of the console and portal | Themes |

## Preview a theme

Classic is the default for new sites. Open `/admin#themes` to preview Qinglan Ferry and other themes. Explicit setup choices, published themes and local colors survive upgrades.

On Windows desktops HopAxis compensates for display scaling such as 125%, 150%, 175% and 200%. To use the larger Windows setting, open **Language and appearance**, clear **Adjust for Windows display scaling** and save. The choice is local to this browser.

1. Select **Preview** on a theme card. Try the console, sign-in page, portal, checkout and public status in light or dark mode, at desktop or mobile width. The samples contain no customer data.
2. Choose **Install** if needed. Open **Brand and layout**, review public images and labels, then choose **Publish site-wide**. Previewing or installing alone leaves the site unchanged.
3. Check `/admin` and the customer portal at `/`. Use **Restore defaults** to withdraw the publication, or publish another installed theme.

See the [theme guide](../../docs/themes.md) for templates, custom colors, media and local profiles.

## Work offline

Choose either `HopAxis-market.zip` or `HopAxis-market.tgz` from a release. Verify the source and public key independently. Review dependencies and permission changes before installing. Keep signing keys private.

[Market reference](../../docs/market.md) · [Plugin reference](../../docs/plugins.md) · [Node permissions](../../docs/node-permissions.md)

## Connection audit

The plugin is absent on a fresh installation. Install it in Plugin center and open Audit center to select the collection scope, storage and retention. Central storage receives uploads. Local IX history stays on the node until requested. Uninstalling keeps existing records. Back up archives and their matching identities separately. See [audit coverage](../../docs/connection-audit.md).
