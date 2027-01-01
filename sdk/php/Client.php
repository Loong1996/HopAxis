<?php
declare(strict_types=1);
namespace HopAxis;

use InvalidArgumentException;
use RuntimeException;

final class APIError extends RuntimeException {}

/**
 * Generated from openapi.yaml by tests/models.py
 * @phpstan-type Protocol 'tcp'|'udp'|'both'
 * @phpstan-type Driver 'native'|'realm'|'gost'|'nginx'|'socat'|'nftables'|'iptables'|'nftables-managed'|'iptables-managed'|'fxp-v1'|'fxp-v2udp'|'fxp-v3'|'external'
 * @phpstan-type AccessRule array{
 *     action: 'allow'|'deny',
 *     sources?: list<string>,
 *     regions?: list<string>,
 *     operators?: list<'telecom'|'unicom'|'mobile'|'broadnet'|'cernet'>,
 *     asns?: list<int>,
 *     note?: string
 * }
 * @phpstan-type AccessGroup array{
 *     id: string,
 *     name: string,
 *     default: 'allow'|'deny',
 *     rules: list<AccessRule>
 * }
 * @phpstan-type EntryGroup array{
 *     id: string,
 *     name: string,
 *     nodes: list<string>
 * }
 * @phpstan-type ExitGroup array{
 *     id: string,
 *     name: string,
 *     nodes: list<string>
 * }
 * @phpstan-type Location array{
 *     latitude: float,
 *     longitude: float
 * }
 * @phpstan-type Destination array{
 *     id: string,
 *     name: string,
 *     target: string,
 *     location?: Location
 * }
 * @phpstan-type NICDirection 'tx'|'rx'|'max'
 * @phpstan-type DynamicLimit array{
 *     trigger_mbps: int,
 *     limit_mbps: int,
 *     release_mbps: int,
 *     trigger_seconds: int,
 *     release_seconds: int,
 *     interface?: string,
 *     direction?: NICDirection,
 *     burst_ms?: int,
 *     step_mbps?: int
 * }
 * @phpstan-type NodeLimits array{
 *     inspect_reply?: bool,
 *     handshake_ms?: int,
 *     block_http?: bool,
 *     block_tls?: bool,
 *     block_socks?: bool,
 *     dynamic?: DynamicLimit,
 *     max_ips?: int,
 *     max_connections?: int
 * }
 * @phpstan-type PortMap array{
 *     port: int,
 *     external: int
 * }
 * @phpstan-type Node array{
 *     id: string,
 *     name?: string,
 *     address: string,
 *     primary_ipv4?: string,
 *     primary_ipv6?: string,
 *     location?: Location,
 *     limits?: NodeLimits,
 *     reachable_from?: array<array-key, string>,
 *     bind?: string,
 *     egress_ip?: string,
 *     ix_probe_port?: int,
 *     pool?: string,
 *     excluded?: list<int>|null,
 *     nat?: list<PortMap>|null,
 *     interfaces?: list<string>|null,
 *     up_mbps?: int,
 *     down_mbps?: int
 * }
 * @phpstan-type Mapping array{
 *     pool?: string,
 *     expires_at?: int,
 *     location?: Location,
 *     id: string,
 *     name?: string,
 *     endpoint: string,
 *     target: string,
 *     protocol: Protocol,
 *     confirmed: bool,
 *     sources?: list<string>|null
 * }
 * @phpstan-type FXPV3Options array{
 *     host?: string,
 *     path?: string,
 *     user_agent?: string,
 *     server_name?: string,
 *     multiplex?: bool
 * }
 * @phpstan-type AddressFamily 'ipv4'|'ipv6'
 * @phpstan-type FXPV3Transport 'tls'|'http'|'ws'
 * @phpstan-type Carrier 'tls'|'wss'|'mux-tls'|'mux-wss'|'tcp'|'mux-tcp'
 * @phpstan-type GroupPath array{
 *     entry?: '',
 *     hops?: list<string>|null,
 *     hop_candidates?: list<list<string>|null>,
 *     mapping?: string
 * }
 * @phpstan-type WireGuard string
 * @phpstan-type ExitPolicy array{
 *     probe_failures?: int,
 *     probe_successes?: int,
 *     probe_seconds?: int,
 *     retry_seconds?: int,
 *     dial_timeout_ms?: int,
 *     no_failback?: bool,
 *     publish_private?: bool,
 *     strategy: 'failover'|'round_robin'|'random'|'ip_hash'|'latency'|'reverse',
 *     reverse_address?: string,
 *     reverse_port?: int,
 *     exits?: list<string>
 * }
 * @phpstan-type Transport array{
 *     proxy_receive?: bool,
 *     proxy_trusted?: list<string>,
 *     proxy_send?: 'v1'|'v2',
 *     fast_open?: bool,
 *     tls_server_name?: string,
 *     websocket_path?: string
 * }
 * @phpstan-type Path array{
 *     entry: string,
 *     hops?: list<string>|null,
 *     hop_candidates?: list<list<string>|null>,
 *     mapping?: string
 * }
 * @phpstan-type Template array{
 *     fxp_v3_options?: FXPV3Options,
 *     listen_family?: AddressFamily,
 *     target_family?: AddressFamily,
 *     access_group?: string,
 *     stream_profile?: string,
 *     fxp_v3_transport?: FXPV3Transport,
 *     carrier?: Carrier,
 *     entry_group?: string,
 *     exit_group?: string,
 *     group_path?: GroupPath,
 *     external_profile?: string,
 *     wireguard?: WireGuard,
 *     policy?: ExitPolicy,
 *     transport?: Transport,
 *     id: string,
 *     name?: string,
 *     driver: Driver,
 *     protocol: Protocol,
 *     paths?: list<Path>,
 *     allow: list<string>,
 *     meter?: bool,
 *     transit_meter?: bool
 * }
 * @phpstan-type TargetPool array{
 *     probe_seconds?: int,
 *     fail_seconds?: int,
 *     recover_seconds?: int,
 *     no_failback?: bool,
 *     keep_sessions?: bool,
 *     strategy: 'failover'|'round_robin'|'random'|'ip_hash',
 *     addresses: list<string>
 * }
 * @phpstan-type BonusGrant array{
 *     id: string,
 *     bytes: int,
 *     expires: int
 * }
 * @phpstan-type BonusPolicy array{
 *     boundary?: int,
 *     grants: list<BonusGrant>|null
 * }
 * @phpstan-type ServiceLimits array{
 *     rate_mode?: 'entry'|'shared',
 *     rate_shares?: int,
 *     trigger_mbps?: int,
 *     limit_mbps?: int,
 *     release_mbps?: int,
 *     trigger_seconds?: int,
 *     release_seconds?: int,
 *     cooldown_seconds?: int,
 *     bonus?: BonusPolicy,
 *     max_ips?: int,
 *     max_connections?: int,
 *     expires_at?: string,
 *     quota_bytes?: int,
 *     direction?: 'total'|'upload'|'download'|'max',
 *     reset?: 'never'|'daily'|'weekly'|'monthly',
 *     reset_day?: int,
 *     multiplier_milli?: int
 * }
 * @phpstan-type SharedQuota array{
 *     bonus?: BonusPolicy,
 *     pool_id?: '',
 *     quota_bytes: int,
 *     direction?: 'upload'|'download'|'total'|'max',
 *     multiplier_milli?: int,
 *     reset?: 'never'|'daily'|'weekly'|'monthly',
 *     reset_day?: int,
 *     expires_at?: string,
 *     epoch?: string
 * }
 * @phpstan-type Service array{
 *     listen_family?: AddressFamily,
 *     target_family?: AddressFamily,
 *     next_stage?: string,
 *     id: string,
 *     name?: string,
 *     template_id: string,
 *     destination_id?: string,
 *     target?: string,
 *     targets?: TargetPool,
 *     groups?: list<string>,
 *     restart_token?: string,
 *     limits?: ServiceLimits,
 *     owner?: string,
 *     port: int,
 *     disabled?: bool,
 *     up_mbps?: int,
 *     down_mbps?: int,
 *     shared_quota?: SharedQuota,
 *     warn_bytes?: int
 * }
 * @phpstan-type Catalog array{
 *     access_groups?: list<AccessGroup>|null,
 *     entry_groups?: list<EntryGroup>|null,
 *     exit_groups?: list<ExitGroup>|null,
 *     destinations?: list<Destination>|null,
 *     nodes: list<Node>|null,
 *     mappings: list<Mapping>|null,
 *     templates: list<Template>|null,
 *     services: list<Service>|null
 * }
 * @phpstan-type BonusUse array{
 *     id: string,
 *     remaining: int,
 *     unconfirmed?: int
 * }
 * @phpstan-type BonusReport array{
 *     at: int,
 *     grants: list<BonusUse>|null
 * }
 * @phpstan-type StageEdge array{
 *     listener: string,
 *     endpoint: string
 * }
 * @phpstan-type ExitBranch array{
 *     mapping?: string,
 *     expires_at?: int,
 *     listener_ids?: list<string>,
 *     via?: list<string>,
 *     node_id: string,
 *     endpoint: string,
 *     listener_id: string
 * }
 * @phpstan-type NativeRoute array{
 *     branches?: list<ExitBranch>,
 *     probe_failures?: int,
 *     probe_successes?: int,
 *     probe_seconds?: int,
 *     retry_seconds?: int,
 *     dial_timeout_ms?: int,
 *     no_failback?: bool
 * }
 * @phpstan-type StreamLink array{
 *     ref: string,
 *     branches?: list<ExitBranch>
 * }
 * @phpstan-type FXPLink array{
 *     v3_options?: FXPV3Options,
 *     routed?: bool,
 *     next?: string,
 *     v3_transport?: 'http'|'ws',
 *     link_id: string,
 *     protocol: Protocol,
 *     endpoint?: string
 * }
 * @phpstan-type Tunnel array{
 *     carrier?: Carrier,
 *     relay_id: string,
 *     protocol: Protocol,
 *     endpoint?: string,
 *     targets?: list<string>
 * }
 * @phpstan-type RelayPath array{
 *     relay_chain: list<Tunnel>,
 *     exits: list<Tunnel>
 * }
 * @phpstan-type Listener array{
 *     listen_family?: AddressFamily,
 *     target_family?: AddressFamily,
 *     fxp_relay_next?: string,
 *     group_receiver?: bool,
 *     stage_edges?: list<StageEdge>,
 *     drain_service?: string,
 *     access_group?: string,
 *     access_revision?: string,
 *     id: string,
 *     node_id: string,
 *     driver: Driver,
 *     bind: string,
 *     target: string,
 *     protocol: Protocol,
 *     port: int,
 *     allow: list<string>|null,
 *     meter: bool,
 *     service_id: string,
 *     role: 'entry'|'transit',
 *     native_route?: NativeRoute,
 *     stream?: StreamLink,
 *     fxp?: FXPLink,
 *     fxp_alternates?: list<FXPLink>,
 *     targets?: TargetPool,
 *     tunnel?: Tunnel,
 *     strategy?: 'failover'|'round_robin'|'random'|'ip_hash'|'latency'|'chain-failover'|'chain-round_robin'|'chain-random'|'chain-ip_hash'|'chain-latency'|'chain-fixed'|'chain-backup-fixed'|'chain-backup-failover'|'chain-backup-round_robin'|'chain-backup-random'|'chain-backup-ip_hash'|'chain-backup-latency'|'reverse'|'reverse-accept'|'reverse-exit',
 *     relay_hop?: bool,
 *     relay_chain?: list<Tunnel>,
 *     relay_paths?: list<RelayPath>,
 *     alternatives?: list<Tunnel>,
 *     external_profile?: string,
 *     wireguard?: WireGuard,
 *     wireguard_revision?: int,
 *     transport?: Transport,
 *     restart_token?: string,
 *     node_limits?: NodeLimits,
 *     limits?: ServiceLimits,
 *     up_mbps?: int,
 *     down_mbps?: int,
 *     node_up_mbps?: int,
 *     node_down_mbps?: int
 * }
 * @phpstan-type RelayBranch array{
 *     listener_ids: list<string>|null,
 *     via: list<string>|null,
 *     exits?: list<ExitBranch>
 * }
 * @phpstan-type Route array{
 *     service_id: string,
 *     entry: string,
 *     port: int,
 *     endpoint: string,
 *     via: list<string>|null,
 *     target: string,
 *     listener_ids: list<string>|null,
 *     exits?: list<ExitBranch>,
 *     relay_paths?: list<RelayBranch>
 * }
 * @phpstan-type Plan array{
 *     listeners: list<Listener>|null,
 *     routes: list<Route>|null,
 *     order: list<string>|null,
 *     changes: list<string>|null
 * }
 * @phpstan-type Preview array{
 *     id: string,
 *     plan: Plan
 * }
 * @phpstan-type PublishedEndpoint array{
 *     entry: string,
 *     endpoint: string
 * }
 * @phpstan-type Endpoints array{
 *     service_id: string,
 *     revision: int,
 *     endpoints: list<PublishedEndpoint>
 * }
 * @phpstan-type NICLimitReport array{
 *     interface: string,
 *     direction: NICDirection,
 *     rx_rate: int,
 *     tx_rate: int,
 *     cap_mbps: int,
 *     burst_bytes: int,
 *     state: 'sampling'|'normal'|'reducing'|'limited'|'recovering'|'degraded',
 *     error?: string
 * }
 * @phpstan-type LimitUsage array{
 *     product_limited?: bool,
 *     product_bps?: int,
 *     bonus?: BonusReport,
 *     service_id: string,
 *     connections: int,
 *     ips: int,
 *     used_bytes: int,
 *     paused?: 'expired'|'quota'|'storage'|'shared',
 *     next_reset?: string
 * }
 * @phpstan-type LimitReport array{
 *     reply_denied?: int,
 *     nic?: NICLimitReport,
 *     http_denied?: int,
 *     tls_denied?: int,
 *     socks_denied?: int,
 *     unclassified?: int,
 *     upload_limited: bool,
 *     download_limited: bool,
 *     connections: int,
 *     ips: int,
 *     entries?: list<LimitUsage>,
 *     error?: string
 * }
 * @phpstan-type ExitStatus array{
 *     preferred_target?: int,
 *     failed_targets?: int,
 *     checked_targets?: int,
 *     listener_id: string,
 *     service_id: string,
 *     connected: bool,
 *     branch: int,
 *     state?: 'waiting'|'connecting'|'unreachable'|'authenticating'|'connected'|'reconnecting'|'native_tcp_down',
 *     retried?: bool,
 *     relay_path?: int,
 *     latency_ms: int
 * }
 * @phpstan-type NodeStatus array{
 *     id: string,
 *     enrolled: bool,
 *     online: bool,
 *     last_seen: string|null,
 *     version: string,
 *     drivers: list<string>|null,
 *     revision: int,
 *     error: string,
 *     diverged?: bool,
 *     meter_error?: string,
 *     limits?: LimitReport,
 *     exits?: list<ExitStatus>,
 *     interfaces: list<string>|null,
 *     rx_rate: int,
 *     tx_rate: int
 * }
 * @phpstan-type Job array{
 *     id: string,
 *     revision: int,
 *     status: 'pending'|'rolling_back'|'failed'|'succeeded',
 *     nodes: list<string>|null,
 *     completed: int,
 *     error: string,
 *     created_at: string,
 *     updated_at: string,
 *     actor: string,
 *     changes: list<string>|null
 * }
 * @phpstan-type Usage array{
 *     day: string,
 *     node_id: string,
 *     role: 'host'|'entry'|'transit',
 *     service_id: string,
 *     listener_id: string,
 *     rx: int,
 *     tx: int,
 *     incomplete: bool
 * }
 * @phpstan-type History array{
 *     revision: int,
 *     created_at: string,
 *     actor: string,
 *     changes: list<string>|null
 * }
 * @phpstan-type State array{
 *     version: string,
 *     revision: int,
 *     catalog: Catalog,
 *     plan: Plan,
 *     nodes: list<NodeStatus>|null,
 *     jobs: list<Job>|null,
 *     usage: list<Usage>|null,
 *     history: list<History>|null,
 *     fingerprint: '',
 *     controller: '',
 *     keys: null
 * }
 */
final class Client
{
    private string $base;

    public function __construct(
        string $origin,
        private readonly string $token,
        private readonly ?string $caFile = null,
        private readonly int $timeout = 15,
    ) {
        $parts = parse_url($origin);
        if (!$parts || ($parts['scheme'] ?? '') !== 'https' || empty($parts['host'])
            || isset($parts['user']) || isset($parts['query']) || isset($parts['fragment'])
            || !in_array($parts['path'] ?? '', ['', '/'], true)
            || str_contains($origin, '\\') || preg_match('/[\x00-\x20\x7f]/', $origin)) {
            throw new InvalidArgumentException('Expected an HTTPS origin');
        }
        if (!preg_match('/\A[A-Za-z0-9_-]+\z/', $token) || $timeout < 1) {
            throw new InvalidArgumentException('Invalid API key or timeout');
        }
        $this->base = rtrim($origin, '/') . '/api/v2/';
    }

    private static function id(string $id): string
    {
        if (!preg_match('/\A[A-Za-z0-9][A-Za-z0-9_.-]{0,63}\z/', $id)) {
            throw new InvalidArgumentException('Invalid HopAxis ID');
        }
        return $id;
    }

    private function request(string $path, ?array $body = null): array
    {
        $h = curl_init($this->base . $path);
        $options = [
            CURLOPT_HTTPHEADER => [
                'Authorization: Bearer ' . $this->token,
                'Accept: application/json', 'Content-Type: application/json',
            ],
            CURLOPT_FOLLOWLOCATION => false,
            CURLOPT_RETURNTRANSFER => true,
            CURLOPT_SSL_VERIFYPEER => true,
            CURLOPT_SSL_VERIFYHOST => 2,
            CURLOPT_TIMEOUT => $this->timeout,
        ];
        if ($this->caFile !== null) {
            $options[CURLOPT_CAINFO] = $this->caFile;
        }
        if ($body !== null) {
            $options[CURLOPT_POSTFIELDS] = json_encode((object)$body, JSON_THROW_ON_ERROR);
        }
        if (!curl_setopt_array($h, $options)) {
            throw new RuntimeException('Cannot configure HTTPS client');
        }
        $raw = curl_exec($h);
        if ($raw === false) {
            throw new RuntimeException(curl_error($h), curl_errno($h));
        }
        $status = (int)curl_getinfo($h, CURLINFO_RESPONSE_CODE);
        $value = json_decode($raw, true);
        if (!is_array($value) || $status !== 200) {
            throw new APIError($value['error'] ?? 'Invalid HopAxis response', $status);
        }
        // Keep Node credentials out of public plans even on a nonconforming response.
        foreach ($value['catalog']['services'] ?? [] as $index => $_) {
            unset($value['catalog']['services'][$index]['self'], $value['catalog']['services'][$index]['grant_quota']);
        }
        foreach ($value['plan']['listeners'] ?? [] as $index => $listener) {
            $public = &$value['plan']['listeners'][$index];
            unset($public['native_route']['checks'], $public['fxp']['key'], $public['stream']['material'], $public['self_targets'], $public['shared']);
            foreach ($listener['fxp_alternates'] ?? [] as $i => $_) {
                unset($public['fxp_alternates'][$i]['key']);
            }
            if (isset($listener['tunnel'])) {
                $public['tunnel'] = self::publicTunnel($listener['tunnel']);
            }
            foreach (['relay_chain', 'alternatives'] as $field) {
                if (isset($listener[$field])) {
                    $public[$field] = array_map(self::publicTunnel(...), $listener[$field]);
                }
            }
            foreach ($listener['relay_paths'] ?? [] as $i => $path) {
                foreach (['relay_chain', 'exits'] as $field) {
                    if (isset($path[$field])) {
                        $public['relay_paths'][$i][$field] = array_map(self::publicTunnel(...), $path[$field]);
                    }
                }
            }
            unset($public);
        }
        return $value;
    }

    private static function publicTunnel(array $tunnel): array
    {
        unset($tunnel['username'], $tunnel['password'], $tunnel['ca'], $tunnel['cert'],
              $tunnel['key'], $tunnel['server_name']);
        return $tunnel;
    }

    /** @return State */
    public function state(): array
    {
        // Keep only Bearer status fields. Preserve the full editable catalog.
        $state = array_intersect_key($this->request('state'), array_flip([
            'version', 'revision', 'catalog', 'plan', 'nodes', 'jobs', 'usage', 'history',
        ]));
        $state += ['keys' => null, 'controller' => '', 'fingerprint' => ''];
        $fields = array_flip([
            'id', 'enrolled', 'online', 'last_seen', 'version', 'drivers', 'revision', 'error',
            'diverged', 'meter_error', 'limits', 'exits', 'interfaces', 'rx_rate', 'tx_rate',
        ]);
        foreach ($state['nodes'] ?? [] as $index => $node) {
            $state['nodes'][$index] = array_intersect_key($node, $fields);
            if (isset($node['drivers'])) {
                $state['nodes'][$index]['drivers'] = array_values(
                    array_filter($node['drivers'], static fn ($d) =>
                        !str_starts_with($d, 'bbr-') && !str_starts_with($d, 'host-net-') && !str_starts_with($d, 'node-auth-') && !str_starts_with($d, 'mimic-needs-') && !str_starts_with($d, 'forwardxwg-needs-') &&
                        !in_array($d, ['plugins-v1',
                                       'self-target-v1', 'management-relay-v1', 'management-relay-front-v1',
                                       'kernels-v1', 'power-off-v1', 'support-pack-v1',
                                       'ingress-v1', 'ingress-nft-v1', 'ingress-iptables-v1', 'ingress-managed-v1',
                                       'lifecycle-v1', 'external-services-v1',
                                       'local-address-v1', 'source-stats-v1', 'source-conntrack-v1',
                                       'wg-managed-v1', 'forwardxwg-v1', 'mimic-0.7.1',
                                       'health-probes-v1', 'carrier-check-v1'], true))
                );
            }
        }
        return $state;
    }

    /**
     * @param Catalog $catalog
     * @return Preview
     */
    public function preview(int $revision, array $catalog): array
    {
        $optional = array_intersect(['entry_groups', 'exit_groups', 'destinations'], array_keys($catalog));
        foreach (['nodes', 'mappings', 'templates', 'services', ...$optional] as $key) {
            if (!array_key_exists($key, $catalog) || ($catalog[$key] !== null
                && (!is_array($catalog[$key]) || !array_is_list($catalog[$key])))) {
                throw new InvalidArgumentException('Full catalog required');
            }
        }
        // Associative decoding loses the distinction between {} and [] and
        // between a map keyed by numeric Node IDs and a JSON array.
        foreach (['nodes' => ['reachable_from', 'limits'], 'services' => ['limits', 'targets', 'shared_quota'],
                  'templates' => ['transport', 'policy', 'group_path']] as $group => $objects) {
            foreach ($catalog[$group] ?? [] as $index => $item) {
                foreach ($objects as $field) {
                    if (isset($item[$field]) && is_array($item[$field])) {
                        $catalog[$group][$index][$field] = (object)$item[$field];
                    }
                }
            }
        }
        return $this->request('plans', compact('revision', 'catalog'));
    }

    /** @return Job */
    public function apply(string $id): array
    {
        return $this->request('plans/' . self::id($id) . '/apply', [])['job'];
    }

    /** @return Job */
    public function job(string $id): array { return $this->request('jobs/' . self::id($id)); }

    /** @return array{ok: true} */
    public function cancel(string $id): array
    {
        return $this->request('jobs/' . self::id($id) . '/cancel', []);
    }

    /** @return Preview */
    public function rollbackPreview(int $revision): array
    {
        return $this->request("history/$revision/preview", []);
    }

    /** @return Endpoints */
    public function endpoints(string $serviceId): array
    {
        return $this->request('services/' . self::id($serviceId) . '/endpoints');
    }
}
