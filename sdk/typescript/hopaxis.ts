// Server-side client, Node.js 24+. Use NODE_EXTRA_CA_CERTS for a private CA.
// Generated from openapi.yaml by tests/models.py
export type Protocol = 'tcp' | 'udp' | 'both'
export type Driver = 'native' | 'realm' | 'gost' | 'nginx' | 'socat' | 'nftables' | 'iptables' | 'nftables-managed' | 'iptables-managed' | 'fxp-v1' | 'fxp-v2udp' | 'fxp-v3' | 'external'
export type AccessRule = {
  action: 'allow' | 'deny'
  sources?: string[]
  regions?: string[]
  operators?: ('telecom' | 'unicom' | 'mobile' | 'broadnet' | 'cernet')[]
  asns?: number[]
  note?: string
}
export type AccessGroup = {
  id: string
  name: string
  default: 'allow' | 'deny'
  rules: AccessRule[]
}
export type EntryGroup = {
  id: string
  name: string
  nodes: string[]
}
export type ExitGroup = {
  id: string
  name: string
  nodes: string[]
}
export type Location = {
  latitude: number
  longitude: number
}
export type Destination = {
  id: string
  name: string
  target: string
  location?: Location
}
export type NICDirection = 'tx' | 'rx' | 'max'
export type DynamicLimit = {
  trigger_mbps: number
  limit_mbps: number
  release_mbps: number
  trigger_seconds: number
  release_seconds: number
  interface?: string
  direction?: NICDirection
  burst_ms?: number
  step_mbps?: number
}
export type NodeLimits = {
  inspect_reply?: boolean
  handshake_ms?: number
  block_http?: boolean
  block_tls?: boolean
  block_socks?: boolean
  dynamic?: DynamicLimit
  max_ips?: number
  max_connections?: number
}
export type PortMap = {
  port: number
  external: number
}
export type Node = {
  id: string
  name?: string
  address: string
  primary_ipv4?: string
  primary_ipv6?: string
  location?: Location
  limits?: NodeLimits
  reachable_from?: Record<string, string>
  bind?: string
  egress_ip?: string
  ix_probe_port?: number
  pool?: string
  excluded?: number[] | null
  nat?: PortMap[] | null
  interfaces?: string[] | null
  up_mbps?: number
  down_mbps?: number
}
export type Mapping = {
  pool?: string
  expires_at?: number
  location?: Location
  id: string
  name?: string
  endpoint: string
  target: string
  protocol: Protocol
  confirmed: boolean
  sources?: string[] | null
}
export type FXPV3Options = {
  host?: string
  path?: string
  user_agent?: string
  server_name?: string
  multiplex?: boolean
}
export type AddressFamily = 'ipv4' | 'ipv6'
export type FXPV3Transport = 'tls' | 'http' | 'ws'
export type Carrier = 'tls' | 'wss' | 'mux-tls' | 'mux-wss' | 'tcp' | 'mux-tcp'
export type GroupPath = {
  entry?: ''
  hops?: string[] | null
  hop_candidates?: (string[] | null)[]
  mapping?: string
}
export type WireGuard = string
export type ExitPolicy = {
  probe_failures?: number
  probe_successes?: number
  probe_seconds?: number
  retry_seconds?: number
  dial_timeout_ms?: number
  no_failback?: boolean
  publish_private?: boolean
  strategy: 'failover' | 'round_robin' | 'random' | 'ip_hash' | 'latency' | 'reverse'
  reverse_address?: string
  reverse_port?: number
  exits?: string[]
}
export type Transport = {
  proxy_receive?: boolean
  proxy_trusted?: string[]
  proxy_send?: 'v1' | 'v2'
  fast_open?: boolean
  tls_server_name?: string
  websocket_path?: string
}
export type Path = {
  entry: string
  hops?: string[] | null
  hop_candidates?: (string[] | null)[]
  mapping?: string
}
export type Template = {
  fxp_v3_options?: FXPV3Options
  listen_family?: AddressFamily
  target_family?: AddressFamily
  access_group?: string
  stream_profile?: string
  fxp_v3_transport?: FXPV3Transport
  carrier?: Carrier
  entry_group?: string
  exit_group?: string
  group_path?: GroupPath
  external_profile?: string
  wireguard?: WireGuard
  policy?: ExitPolicy
  transport?: Transport
  id: string
  name?: string
  driver: Driver
  protocol: Protocol
  paths?: Path[]
  allow: string[]
  meter?: boolean
  transit_meter?: boolean
} & ({ paths: Path[] } | { entry_group: string, group_path: GroupPath })
export type TargetPool = {
  probe_seconds?: number
  fail_seconds?: number
  recover_seconds?: number
  no_failback?: boolean
  keep_sessions?: boolean
  strategy: 'failover' | 'round_robin' | 'random' | 'ip_hash'
  addresses: string[]
}
export type BonusGrant = {
  id: string
  bytes: number
  expires: number
}
export type BonusPolicy = {
  boundary?: number
  grants: BonusGrant[] | null
}
export type ServiceLimits = {
  rate_mode?: 'entry' | 'shared'
  rate_shares?: number
  trigger_mbps?: number
  limit_mbps?: number
  release_mbps?: number
  trigger_seconds?: number
  release_seconds?: number
  cooldown_seconds?: number
  bonus?: BonusPolicy
  max_ips?: number
  max_connections?: number
  expires_at?: string
  quota_bytes?: number
  direction?: 'total' | 'upload' | 'download' | 'max'
  reset?: 'never' | 'daily' | 'weekly' | 'monthly'
  reset_day?: number
  multiplier_milli?: number
}
export type SharedQuota = {
  bonus?: BonusPolicy
  pool_id?: ''
  quota_bytes: number
  direction?: 'upload' | 'download' | 'total' | 'max'
  multiplier_milli?: number
  reset?: 'never' | 'daily' | 'weekly' | 'monthly'
  reset_day?: number
  expires_at?: string
  epoch?: string
}
export type Service = {
  listen_family?: AddressFamily
  target_family?: AddressFamily
  next_stage?: string
  id: string
  name?: string
  template_id: string
  destination_id?: string
  target?: string
  targets?: TargetPool
  groups?: string[]
  restart_token?: string
  limits?: ServiceLimits
  owner?: string
  port: number
  disabled?: boolean
  up_mbps?: number
  down_mbps?: number
  shared_quota?: SharedQuota
  warn_bytes?: number
} & ({ target: string } | { destination_id: string })
export type Catalog = {
  access_groups?: AccessGroup[] | null
  entry_groups?: EntryGroup[] | null
  exit_groups?: ExitGroup[] | null
  destinations?: Destination[] | null
  nodes: Node[] | null
  mappings: Mapping[] | null
  templates: Template[] | null
  services: Service[] | null
}
export type BonusUse = {
  id: string
  remaining: number
  unconfirmed?: number
}
export type BonusReport = {
  at: number
  grants: BonusUse[] | null
}
export type StageEdge = {
  listener: string
  endpoint: string
}
export type ExitBranch = {
  mapping?: string
  expires_at?: number
  listener_ids?: string[]
  via?: string[]
  node_id: string
  endpoint: string
  listener_id: string
}
export type NativeRoute = {
  branches?: ExitBranch[]
  probe_failures?: number
  probe_successes?: number
  probe_seconds?: number
  retry_seconds?: number
  dial_timeout_ms?: number
  no_failback?: boolean
}
export type StreamLink = {
  ref: string
  branches?: ExitBranch[]
}
export type FXPLink = {
  v3_options?: FXPV3Options
  routed?: boolean
  next?: string
  v3_transport?: 'http' | 'ws'
  link_id: string
  protocol: Protocol
  endpoint?: string
}
export type Tunnel = {
  carrier?: Carrier
  relay_id: string
  protocol: Protocol
  endpoint?: string
  targets?: string[]
}
export type RelayPath = {
  relay_chain: Tunnel[]
  exits: Tunnel[]
}
export type Listener = {
  listen_family?: AddressFamily
  target_family?: AddressFamily
  fxp_relay_next?: string
  group_receiver?: boolean
  stage_edges?: StageEdge[]
  drain_service?: string
  access_group?: string
  access_revision?: string
  id: string
  node_id: string
  driver: Driver
  bind: string
  target: string
  protocol: Protocol
  port: number
  allow: string[] | null
  meter: boolean
  service_id: string
  role: 'entry' | 'transit'
  native_route?: NativeRoute
  stream?: StreamLink
  fxp?: FXPLink
  fxp_alternates?: FXPLink[]
  targets?: TargetPool
  tunnel?: Tunnel
  strategy?: 'failover' | 'round_robin' | 'random' | 'ip_hash' | 'latency' | 'chain-failover' | 'chain-round_robin' | 'chain-random' | 'chain-ip_hash' | 'chain-latency' | 'chain-fixed' | 'chain-backup-fixed' | 'chain-backup-failover' | 'chain-backup-round_robin' | 'chain-backup-random' | 'chain-backup-ip_hash' | 'chain-backup-latency' | 'reverse' | 'reverse-accept' | 'reverse-exit'
  relay_hop?: boolean
  relay_chain?: Tunnel[]
  relay_paths?: RelayPath[]
  alternatives?: Tunnel[]
  external_profile?: string
  wireguard?: WireGuard
  wireguard_revision?: number
  transport?: Transport
  restart_token?: string
  node_limits?: NodeLimits
  limits?: ServiceLimits
  up_mbps?: number
  down_mbps?: number
  node_up_mbps?: number
  node_down_mbps?: number
}
export type RelayBranch = {
  listener_ids: string[] | null
  via: string[] | null
  exits?: ExitBranch[]
}
export type Route = {
  service_id: string
  entry: string
  port: number
  endpoint: string
  via: string[] | null
  target: string
  listener_ids: string[] | null
  exits?: ExitBranch[]
  relay_paths?: RelayBranch[]
}
export type Plan = {
  listeners: Listener[] | null
  routes: Route[] | null
  order: string[] | null
  changes: string[] | null
}
export type Preview = {
  id: string
  plan: Plan
}
export type PublishedEndpoint = {
  entry: string
  endpoint: string
}
export type Endpoints = {
  service_id: string
  revision: number
  endpoints: PublishedEndpoint[]
}
export type NICLimitReport = {
  interface: string
  direction: NICDirection
  rx_rate: number
  tx_rate: number
  cap_mbps: number
  burst_bytes: number
  state: 'sampling' | 'normal' | 'reducing' | 'limited' | 'recovering' | 'degraded'
  error?: string
}
export type LimitUsage = {
  product_limited?: boolean
  product_bps?: number
  bonus?: BonusReport
  service_id: string
  connections: number
  ips: number
  used_bytes: number
  paused?: 'expired' | 'quota' | 'storage' | 'shared'
  next_reset?: string
}
export type LimitReport = {
  reply_denied?: number
  nic?: NICLimitReport
  http_denied?: number
  tls_denied?: number
  socks_denied?: number
  unclassified?: number
  upload_limited: boolean
  download_limited: boolean
  connections: number
  ips: number
  entries?: LimitUsage[]
  error?: string
}
export type ExitStatus = {
  preferred_target?: number
  failed_targets?: number
  checked_targets?: number
  listener_id: string
  service_id: string
  connected: boolean
  branch: number
  state?: 'waiting' | 'connecting' | 'unreachable' | 'authenticating' | 'connected' | 'reconnecting' | 'native_tcp_down'
  retried?: boolean
  relay_path?: number
  latency_ms: number
}
export type NodeStatus = {
  id: string
  enrolled: boolean
  online: boolean
  last_seen: string | null
  version: string
  drivers: string[] | null
  revision: number
  error: string
  diverged?: boolean
  meter_error?: string
  limits?: LimitReport
  exits?: ExitStatus[]
  interfaces: string[] | null
  rx_rate: number
  tx_rate: number
}
export type Job = {
  id: string
  revision: number
  status: 'pending' | 'rolling_back' | 'failed' | 'succeeded'
  nodes: string[] | null
  completed: number
  error: string
  created_at: string
  updated_at: string
  actor: string
  changes: string[] | null
}
export type Usage = {
  day: string
  node_id: string
  role: 'host' | 'entry' | 'transit'
  service_id: string
  listener_id: string
  rx: number
  tx: number
  incomplete: boolean
}
export type History = {
  revision: number
  created_at: string
  actor: string
  changes: string[] | null
}
export type State = {
  version: string
  revision: number
  catalog: Catalog
  plan: Plan
  nodes: NodeStatus[] | null
  jobs: Job[] | null
  usage: Usage[] | null
  history: History[] | null
  fingerprint: ''
  controller: ''
  keys: null
}
export type NodeSpec = Node
// End models

export class APIError extends Error {
  readonly status: number
  constructor(status: number, message: string) {
    super(message)
    this.status = status
  }
}

function id(value: string) {
  if (!/^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$/.test(value)) throw Error('Invalid HopAxis ID')
  return value
}

// Keep only Bearer status fields. Preserve the full editable catalog.
function retain<T extends object>(value: T, fields: (keyof T)[]) {
  for (const field of Object.keys(value) as (keyof T)[]) {
    if (!fields.includes(field)) delete value[field]
  }
}

export class Client {
  readonly #base: string
  readonly #token: string
  readonly #timeout: number
  constructor(origin: string, token: string, timeoutMs = 15000) {
    const u = new URL(origin)
    if (u.protocol !== 'https:' || u.pathname !== '/' || u.search || u.hash || u.username || u.password ||
      /[\s\\]/.test(origin)) throw Error('Expected an HTTPS origin')
    if (!/^[a-zA-Z0-9_-]+$/.test(token)) throw Error('Invalid API key')
    this.#base = u.origin + '/api/v2/'
    this.#token = token
    this.#timeout = timeoutMs
  }

  async #request<T>(path: string, body?: object): Promise<T> {
    const response = await fetch(this.#base + path, {
      method: body ? 'POST' : 'GET', redirect: 'error', signal: AbortSignal.timeout(this.#timeout),
      headers: {Authorization: 'Bearer ' + this.#token, 'Content-Type': 'application/json'},
      ...(body ? {body: JSON.stringify(body)} : {})
    })
    const data = await response.json().catch(() => null)
    if (!data || response.status !== 200) {
      throw new APIError(response.status, data?.error ?? 'Invalid HopAxis response')
    }
    // Keep Node credentials out of public plans even on a nonconforming response.
    for (const service of data.catalog?.services ?? []) {
      delete service.self
      delete service.grant_quota
    }
    for (const listener of data.plan?.listeners ?? []) {
      delete listener.self_targets
      delete listener.shared
      if (listener.native_route) delete listener.native_route.checks
      if (listener.stream) delete listener.stream.material
      for (const link of [listener.fxp, ...(listener.fxp_alternates ?? [])]) {
        if (link) delete link.key
      }
      const tunnels = [listener.tunnel, ...(listener.relay_chain ?? []), ...(listener.alternatives ?? [])]
      for (const path of listener.relay_paths ?? []) {
        tunnels.push(...(path.relay_chain ?? []), ...(path.exits ?? []))
      }
      for (const tunnel of tunnels) {
        if (tunnel) {
          for (const field of ['username', 'password', 'ca', 'cert', 'key', 'server_name']) delete tunnel[field]
        }
      }
    }
    return data as T
  }
  async state() {
    const state = await this.#request<State>('state')
    retain(state, ['version', 'revision', 'catalog', 'plan', 'nodes', 'jobs', 'usage', 'history'])
    state.keys = null
    state.controller = state.fingerprint = ''
    for (const node of state.nodes ?? []) {
      retain(node, ['id', 'enrolled', 'online', 'last_seen', 'version', 'drivers', 'revision', 'error',
        'diverged', 'meter_error', 'limits', 'exits', 'interfaces', 'rx_rate', 'tx_rate'])
      if (node.drivers) node.drivers = node.drivers.filter(d =>
        !d.startsWith('bbr-') && !d.startsWith('host-net-') && !d.startsWith('node-auth-') && !d.startsWith('mimic-needs-') && !d.startsWith('forwardxwg-needs-') &&
        !['plugins-v1', 'self-target-v1',
          'management-relay-v1', 'management-relay-front-v1', 'kernels-v1', 'power-off-v1',
          'support-pack-v1', 'ingress-v1', 'ingress-nft-v1', 'ingress-iptables-v1', 'ingress-managed-v1',
          'lifecycle-v1', 'external-services-v1',
          'local-address-v1', 'source-stats-v1', 'source-conntrack-v1',
          'wg-managed-v1', 'forwardxwg-v1', 'mimic-0.7.1', 'health-probes-v1',
          'carrier-check-v1'].includes(d))
    }
    return state
  }
  preview(revision: number, catalog: Catalog) {
    if (![catalog.nodes, catalog.mappings, catalog.templates, catalog.services, catalog.destinations ?? null,
      catalog.entry_groups ?? null, catalog.exit_groups ?? null]
      .every(x => x === null || Array.isArray(x))) {
      throw Error('Full catalog required')
    }
    return this.#request<Preview>('plans', {revision, catalog})
  }
  async apply(plan: string) {
    return (await this.#request<{job: Job}>('plans/' + id(plan) + '/apply', {})).job
  }
  job(job: string) { return this.#request<Job>('jobs/' + id(job)) }
  cancel(job: string) { return this.#request<{ok:true}>('jobs/' + id(job) + '/cancel', {}) }
  rollbackPreview(revision: number) { return this.#request<Preview>('history/' + id(String(revision)) + '/preview', {}) }
  endpoints(service: string) { return this.#request<Endpoints>('services/' + id(service) + '/endpoints') }
}
