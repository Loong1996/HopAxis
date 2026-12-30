# Control who can connect

Use the source field on a template for a small allowlist. For shared policies, attach a reusable access group to each relevant template.

## Order the rules

Create an access group and set the unmatched action to deny. Evaluation stops at the first match. Values within a field are alternatives. Populated fields must all match.

| Order | Action | Conditions |
| --- | --- | --- |
| 1 | Deny | An explicitly excluded source address |
| 2 | Allow | A complete domain you control, IPv4 or IPv6 ranges |
| 3 | Allow | Guangdong and either of two selected network operators |
| 4 | Allow | A selected autonomous system number |

Test an allowed address and a denied one. Review affected routes before applying the group. Region, provider and ASN matching require local address data.

## What happens when DNS fails

The controller refreshes A and AAAA records separately. It keeps up to 64 distinct addresses per family. A timeout, empty response, invalid address or excessive result keeps the last valid set for that family. The other family can still update. Successful results survive a restart.

If a domain expires or an old IP changes hands, clear the obsolete addresses or remove the condition. Stop or restart the route to end existing TCP sessions immediately. See [access rules](../../docs/access-control.md).

## Relays and source analytics

A managed relay permits its immediate upstream egress addresses. Shared listeners combine authorized upstreams. Check `egress_ip` when using SNAT. The provider manages any firewall on an external relay.

Source analytics records activity only when enabled. Access groups continue to work without collection. The regional ingress plugin adds a separate, locally authorized enforcement layer on eligible Linux hosts.
