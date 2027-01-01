"""HopAxis v2 server-side HTTPS client, Python 3.10+."""

import http.client
import json
import re
import ssl
from typing import Any, Literal, TypedDict, cast
from urllib.parse import urlsplit


# Generated from openapi.yaml by tests/models.py
Protocol = Literal['tcp', 'udp', 'both']


Driver = Literal['native', 'realm', 'gost', 'nginx', 'socat', 'nftables', 'iptables', 'nftables-managed', 'iptables-managed', 'fxp-v1', 'fxp-v2udp', 'fxp-v3', 'external']


class _AccessRule(TypedDict):
    action: Literal['allow', 'deny']


class AccessRule(_AccessRule, total=False):
    sources: list[str]
    regions: list[str]
    operators: list[Literal['telecom', 'unicom', 'mobile', 'broadnet', 'cernet']]
    asns: list[int]
    note: str


class AccessGroup(TypedDict):
    id: str
    name: str
    default: Literal['allow', 'deny']
    rules: list[AccessRule]


class EntryGroup(TypedDict):
    id: str
    name: str
    nodes: list[str]


class ExitGroup(TypedDict):
    id: str
    name: str
    nodes: list[str]


class Location(TypedDict):
    latitude: float
    longitude: float


class _Destination(TypedDict):
    id: str
    name: str
    target: str


class Destination(_Destination, total=False):
    location: Location


NICDirection = Literal['tx', 'rx', 'max']


class _DynamicLimit(TypedDict):
    trigger_mbps: int
    limit_mbps: int
    release_mbps: int
    trigger_seconds: int
    release_seconds: int


class DynamicLimit(_DynamicLimit, total=False):
    interface: str
    direction: NICDirection
    burst_ms: int
    step_mbps: int


class NodeLimits(TypedDict, total=False):
    inspect_reply: bool
    handshake_ms: int
    block_http: bool
    block_tls: bool
    block_socks: bool
    dynamic: DynamicLimit
    max_ips: int
    max_connections: int


class PortMap(TypedDict):
    port: int
    external: int


class _Node(TypedDict):
    id: str
    address: str


class Node(_Node, total=False):
    name: str
    primary_ipv4: str
    primary_ipv6: str
    location: Location
    limits: NodeLimits
    reachable_from: dict[str, str]
    bind: str
    egress_ip: str
    ix_probe_port: int
    pool: str
    excluded: list[int] | None
    nat: list[PortMap] | None
    interfaces: list[str] | None
    up_mbps: int
    down_mbps: int


class _Mapping(TypedDict):
    id: str
    endpoint: str
    target: str
    protocol: Protocol
    confirmed: bool


class Mapping(_Mapping, total=False):
    pool: str
    expires_at: int
    location: Location
    name: str
    sources: list[str] | None


class FXPV3Options(TypedDict, total=False):
    host: str
    path: str
    user_agent: str
    server_name: str
    multiplex: bool


AddressFamily = Literal['ipv4', 'ipv6']


FXPV3Transport = Literal['tls', 'http', 'ws']


Carrier = Literal['tls', 'wss', 'mux-tls', 'mux-wss', 'tcp', 'mux-tcp']


class GroupPath(TypedDict, total=False):
    entry: Literal['']
    hops: list[str] | None
    hop_candidates: list[list[str] | None]
    mapping: str


WireGuard = str


class _ExitPolicy(TypedDict):
    strategy: Literal['failover', 'round_robin', 'random', 'ip_hash', 'latency', 'reverse']


class ExitPolicy(_ExitPolicy, total=False):
    probe_failures: int
    probe_successes: int
    probe_seconds: int
    retry_seconds: int
    dial_timeout_ms: int
    no_failback: bool
    publish_private: bool
    reverse_address: str
    reverse_port: int
    exits: list[str]


class Transport(TypedDict, total=False):
    proxy_receive: bool
    proxy_trusted: list[str]
    proxy_send: Literal['v1', 'v2']
    fast_open: bool
    tls_server_name: str
    websocket_path: str


class _Path(TypedDict):
    entry: str


class Path(_Path, total=False):
    hops: list[str] | None
    hop_candidates: list[list[str] | None]
    mapping: str


class _Template(TypedDict):
    id: str
    driver: Driver
    protocol: Protocol
    allow: list[str]


class Template(_Template, total=False):
    fxp_v3_options: FXPV3Options
    listen_family: AddressFamily
    target_family: AddressFamily
    access_group: str
    stream_profile: str
    fxp_v3_transport: FXPV3Transport
    carrier: Carrier
    entry_group: str
    exit_group: str
    group_path: GroupPath
    external_profile: str
    wireguard: WireGuard
    policy: ExitPolicy
    transport: Transport
    name: str
    paths: list[Path]
    meter: bool
    transit_meter: bool


class _TargetPool(TypedDict):
    strategy: Literal['failover', 'round_robin', 'random', 'ip_hash']
    addresses: list[str]


class TargetPool(_TargetPool, total=False):
    probe_seconds: int
    fail_seconds: int
    recover_seconds: int
    no_failback: bool
    keep_sessions: bool


class BonusGrant(TypedDict):
    id: str
    bytes: int
    expires: int


class _BonusPolicy(TypedDict):
    grants: list[BonusGrant] | None


class BonusPolicy(_BonusPolicy, total=False):
    boundary: int


class ServiceLimits(TypedDict, total=False):
    rate_mode: Literal['entry', 'shared']
    rate_shares: int
    trigger_mbps: int
    limit_mbps: int
    release_mbps: int
    trigger_seconds: int
    release_seconds: int
    cooldown_seconds: int
    bonus: BonusPolicy
    max_ips: int
    max_connections: int
    expires_at: str
    quota_bytes: int
    direction: Literal['total', 'upload', 'download', 'max']
    reset: Literal['never', 'daily', 'weekly', 'monthly']
    reset_day: int
    multiplier_milli: int


class _SharedQuota(TypedDict):
    quota_bytes: int


class SharedQuota(_SharedQuota, total=False):
    bonus: BonusPolicy
    pool_id: Literal['']
    direction: Literal['upload', 'download', 'total', 'max']
    multiplier_milli: int
    reset: Literal['never', 'daily', 'weekly', 'monthly']
    reset_day: int
    expires_at: str
    epoch: str


class _Service(TypedDict):
    id: str
    template_id: str
    port: int


class Service(_Service, total=False):
    listen_family: AddressFamily
    target_family: AddressFamily
    next_stage: str
    name: str
    destination_id: str
    target: str
    targets: TargetPool
    groups: list[str]
    restart_token: str
    limits: ServiceLimits
    owner: str
    disabled: bool
    up_mbps: int
    down_mbps: int
    shared_quota: SharedQuota
    warn_bytes: int


class _Catalog(TypedDict):
    nodes: list[Node] | None
    mappings: list[Mapping] | None
    templates: list[Template] | None
    services: list[Service] | None


class Catalog(_Catalog, total=False):
    access_groups: list[AccessGroup] | None
    entry_groups: list[EntryGroup] | None
    exit_groups: list[ExitGroup] | None
    destinations: list[Destination] | None


class _BonusUse(TypedDict):
    id: str
    remaining: int


class BonusUse(_BonusUse, total=False):
    unconfirmed: int


class BonusReport(TypedDict):
    at: int
    grants: list[BonusUse] | None


class StageEdge(TypedDict):
    listener: str
    endpoint: str


class _ExitBranch(TypedDict):
    node_id: str
    endpoint: str
    listener_id: str


class ExitBranch(_ExitBranch, total=False):
    mapping: str
    expires_at: int
    listener_ids: list[str]
    via: list[str]


class NativeRoute(TypedDict, total=False):
    branches: list[ExitBranch]
    probe_failures: int
    probe_successes: int
    probe_seconds: int
    retry_seconds: int
    dial_timeout_ms: int
    no_failback: bool


class _StreamLink(TypedDict):
    ref: str


class StreamLink(_StreamLink, total=False):
    branches: list[ExitBranch]


class _FXPLink(TypedDict):
    link_id: str
    protocol: Protocol


class FXPLink(_FXPLink, total=False):
    v3_options: FXPV3Options
    routed: bool
    next: str
    v3_transport: Literal['http', 'ws']
    endpoint: str


class _Tunnel(TypedDict):
    relay_id: str
    protocol: Protocol


class Tunnel(_Tunnel, total=False):
    carrier: Carrier
    endpoint: str
    targets: list[str]


class RelayPath(TypedDict):
    relay_chain: list[Tunnel]
    exits: list[Tunnel]


class _Listener(TypedDict):
    id: str
    node_id: str
    driver: Driver
    bind: str
    target: str
    protocol: Protocol
    port: int
    allow: list[str] | None
    meter: bool
    service_id: str
    role: Literal['entry', 'transit']


class Listener(_Listener, total=False):
    listen_family: AddressFamily
    target_family: AddressFamily
    fxp_relay_next: str
    group_receiver: bool
    stage_edges: list[StageEdge]
    drain_service: str
    access_group: str
    access_revision: str
    native_route: NativeRoute
    stream: StreamLink
    fxp: FXPLink
    fxp_alternates: list[FXPLink]
    targets: TargetPool
    tunnel: Tunnel
    strategy: Literal['failover', 'round_robin', 'random', 'ip_hash', 'latency', 'chain-failover', 'chain-round_robin', 'chain-random', 'chain-ip_hash', 'chain-latency', 'chain-fixed', 'chain-backup-fixed', 'chain-backup-failover', 'chain-backup-round_robin', 'chain-backup-random', 'chain-backup-ip_hash', 'chain-backup-latency', 'reverse', 'reverse-accept', 'reverse-exit']
    relay_hop: bool
    relay_chain: list[Tunnel]
    relay_paths: list[RelayPath]
    alternatives: list[Tunnel]
    external_profile: str
    wireguard: WireGuard
    wireguard_revision: int
    transport: Transport
    restart_token: str
    node_limits: NodeLimits
    limits: ServiceLimits
    up_mbps: int
    down_mbps: int
    node_up_mbps: int
    node_down_mbps: int


class _RelayBranch(TypedDict):
    listener_ids: list[str] | None
    via: list[str] | None


class RelayBranch(_RelayBranch, total=False):
    exits: list[ExitBranch]


class _Route(TypedDict):
    service_id: str
    entry: str
    port: int
    endpoint: str
    via: list[str] | None
    target: str
    listener_ids: list[str] | None


class Route(_Route, total=False):
    exits: list[ExitBranch]
    relay_paths: list[RelayBranch]


class Plan(TypedDict):
    listeners: list[Listener] | None
    routes: list[Route] | None
    order: list[str] | None
    changes: list[str] | None


class Preview(TypedDict):
    id: str
    plan: Plan


class PublishedEndpoint(TypedDict):
    entry: str
    endpoint: str


class Endpoints(TypedDict):
    service_id: str
    revision: int
    endpoints: list[PublishedEndpoint]


class _NICLimitReport(TypedDict):
    interface: str
    direction: NICDirection
    rx_rate: int
    tx_rate: int
    cap_mbps: int
    burst_bytes: int
    state: Literal['sampling', 'normal', 'reducing', 'limited', 'recovering', 'degraded']


class NICLimitReport(_NICLimitReport, total=False):
    error: str


class _LimitUsage(TypedDict):
    service_id: str
    connections: int
    ips: int
    used_bytes: int


class LimitUsage(_LimitUsage, total=False):
    product_limited: bool
    product_bps: int
    bonus: BonusReport
    paused: Literal['expired', 'quota', 'storage', 'shared']
    next_reset: str


class _LimitReport(TypedDict):
    upload_limited: bool
    download_limited: bool
    connections: int
    ips: int


class LimitReport(_LimitReport, total=False):
    reply_denied: int
    nic: NICLimitReport
    http_denied: int
    tls_denied: int
    socks_denied: int
    unclassified: int
    entries: list[LimitUsage]
    error: str


class _ExitStatus(TypedDict):
    listener_id: str
    service_id: str
    connected: bool
    branch: int
    latency_ms: int


class ExitStatus(_ExitStatus, total=False):
    preferred_target: int
    failed_targets: int
    checked_targets: int
    state: Literal['waiting', 'connecting', 'unreachable', 'authenticating', 'connected', 'reconnecting', 'native_tcp_down']
    retried: bool
    relay_path: int


class _NodeStatus(TypedDict):
    id: str
    enrolled: bool
    online: bool
    last_seen: str | None
    version: str
    drivers: list[str] | None
    revision: int
    error: str
    interfaces: list[str] | None
    rx_rate: int
    tx_rate: int


class NodeStatus(_NodeStatus, total=False):
    diverged: bool
    meter_error: str
    limits: LimitReport
    exits: list[ExitStatus]


class Job(TypedDict):
    id: str
    revision: int
    status: Literal['pending', 'rolling_back', 'failed', 'succeeded']
    nodes: list[str] | None
    completed: int
    error: str
    created_at: str
    updated_at: str
    actor: str
    changes: list[str] | None


class Usage(TypedDict):
    day: str
    node_id: str
    role: Literal['host', 'entry', 'transit']
    service_id: str
    listener_id: str
    rx: int
    tx: int
    incomplete: bool


class History(TypedDict):
    revision: int
    created_at: str
    actor: str
    changes: list[str] | None


class State(TypedDict):
    version: str
    revision: int
    catalog: Catalog
    plan: Plan
    nodes: list[NodeStatus] | None
    jobs: list[Job] | None
    usage: list[Usage] | None
    history: list[History] | None
    fingerprint: Literal['']
    controller: Literal['']
    keys: None
# End models


class APIError(Exception):
    def __init__(self, status: int, message: str):
        super().__init__(f"HTTP {status}: {message}")
        self.status = status


def _id(value: str) -> str:
    if not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.-]{0,63}", value):
        raise ValueError("invalid HopAxis ID")
    return value


class Client:
    """Use a trusted HTTPS origin. Pass the private CA file for private deployments."""

    def __init__(self, origin: str, token: str, *, ca_file: str | None = None, timeout: float = 15):
        u = urlsplit(origin)
        if (u.scheme != "https" or not u.hostname or u.username is not None or
                u.path not in ("", "/") or u.query or u.fragment or u.port == 0 or
                re.search(r"[\s\\]", origin)):
            raise ValueError("expected an HTTPS origin")
        if not re.fullmatch(r"[A-Za-z0-9_-]+", token):
            raise ValueError("invalid API key")
        self._host, self._port = u.hostname, u.port
        self._token, self._timeout = token, timeout
        self._tls = ssl.create_default_context(cafile=ca_file)

    def _request(self, path: str, payload: dict[str, Any] | None = None) -> dict[str, Any]:
        conn = http.client.HTTPSConnection(
            self._host, self._port, context=self._tls, timeout=self._timeout
        )
        try:
            headers = {"Authorization": "Bearer " + self._token, "Accept": "application/json"}
            body = None
            if payload is not None:
                headers["Content-Type"] = "application/json"
                body = json.dumps(payload, allow_nan=False).encode()
            conn.request("GET" if body is None else "POST", "/api/v2/" + path, body, headers)
            response = conn.getresponse()
            try:
                value = json.load(response)
            except ValueError:
                raise APIError(response.status, "expected JSON") from None
            if not isinstance(value, dict):
                raise APIError(response.status, "expected an object")
            if response.status != 200:
                raise APIError(response.status, value.get("error", "request failed"))
            # Node-only credentials must not reach callers, even if a
            # controller accidentally includes them in a state or preview.
            for service in value.get("catalog", {}).get("services") or []:
                service.pop("self", None)
                service.pop("grant_quota", None)
            for listener in value.get("plan", {}).get("listeners") or []:
                listener.pop("self_targets", None)
                listener.pop("shared", None)
                if listener.get("native_route"):
                    listener["native_route"].pop("checks", None)
                if listener.get("stream"):
                    listener["stream"].pop("material", None)
                for link in [listener.get("fxp"), *(listener.get("fxp_alternates") or [])]:
                    if link is not None:
                        link.pop("key", None)
                tunnels = [listener.get("tunnel"), *listener.get("relay_chain", []),
                           *listener.get("alternatives", [])]
                for path in listener.get("relay_paths", []):
                    tunnels.extend(path.get("relay_chain", []))
                    tunnels.extend(path.get("exits", []))
                for tunnel in tunnels:
                    if tunnel is not None:
                        for field in ("username", "password", "ca", "cert", "key", "server_name"):
                            tunnel.pop(field, None)
            return value
        finally:
            conn.close()

    def state(self) -> State:
        # Keep only Bearer status fields. Preserve the full editable catalog.
        raw = self._request("state")
        state = {k: v for k, v in raw.items() if k in State.__annotations__}
        state.update(keys=None, controller="", fingerprint="")
        for node in state.get("nodes") or []:
            for field in node.keys() - NodeStatus.__annotations__.keys():
                del node[field]
            if node.get("drivers") is not None:
                node["drivers"] = [d for d in node["drivers"]
                                   if not d.startswith(("bbr-", "host-net-", "node-auth-", "mimic-needs-", "forwardxwg-needs-"))
                                   and d not in ("plugins-v1",
                                                 "self-target-v1", "management-relay-v1", "management-relay-front-v1",
                                                 "kernels-v1", "power-off-v1", "support-pack-v1",
                                                 "ingress-v1", "ingress-nft-v1", "ingress-iptables-v1", "ingress-managed-v1",
                                                 "lifecycle-v1", "external-services-v1",
                                                 "local-address-v1", "source-stats-v1", "source-conntrack-v1",
                                                 "wg-managed-v1", "forwardxwg-v1", "mimic-0.7.1",
                                                 "health-probes-v1", "carrier-check-v1")]
        return cast(State, state)

    def preview(self, revision: int, catalog: Catalog) -> Preview:
        if not all(k in catalog and (catalog.get(k) is None or isinstance(catalog.get(k), list))
                   for k in ("nodes", "mappings", "templates", "services")):
            raise ValueError("full catalog required")
        for collection in ("entry_groups", "exit_groups", "destinations"):
            if catalog.get(collection) is not None and not isinstance(catalog.get(collection), list):
                raise ValueError(f"expected a {collection} list")
        return cast(Preview, self._request("plans", {"revision": revision, "catalog": catalog}))

    def apply(self, plan_id: str) -> Job:
        return cast(Job, self._request("plans/" + _id(plan_id) + "/apply", {})["job"])

    def job(self, job_id: str) -> Job:
        return cast(Job, self._request("jobs/" + _id(job_id)))

    def cancel(self, job_id: str) -> dict[str, Literal[True]]:
        return self._request("jobs/" + _id(job_id) + "/cancel", {})

    def rollback_preview(self, revision: int) -> Preview:
        return cast(Preview, self._request("history/" + _id(str(revision)) + "/preview", {}))

    def endpoints(self, service_id: str) -> Endpoints:
        return cast(Endpoints, self._request("services/" + _id(service_id) + "/endpoints"))
