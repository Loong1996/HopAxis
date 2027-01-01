// Only translate fields whose semantics can be reproduced by the selected
// local template. Unknown or active transport switches must not be discarded.
const allowed = new Set([
  'name',
  'sourcePort',
  'targetIp',
  'targetPort',
  'protocol',
  'isEnabled',
  'forwardType',
  'proxyProtocolOverride',
  'proxyProtocolVersion',
  'proxyProtocolReceive',
  'proxyProtocolSend',
  'proxyProtocolExitReceive',
  'proxyProtocolExitSend',
  'tcpFastOpen',
  'udpOverTcp',
  'udpOverTcpPort',
  'failoverEnabled',
  'failoverTargets',
  'failoverSeconds',
  'recoverSeconds',
  'failoverStrategy',
  'autoFailback',
  'telegramErrorNotifyEnabled',
  'policy',
  'trafficLimit',
  'trafficMode',
  'rateLimitMbps',
  'expiresAt',
  'adminManaged',
])
const unsupported = [
  'proxyProtocolReceive',
  'proxyProtocolSend',
  'proxyProtocolExitReceive',
  'proxyProtocolExitSend',
  'proxyProtocolOverride',
  'tcpFastOpen',
  'udpOverTcp',
  'udpOverTcpPort',
  'failoverEnabled',
  'telegramErrorNotifyEnabled',
]
function check(ok, why) {
  if (!ok) throw new Error(why)
}
export function ruleV2(row, protocol, admin = false, entries = 1) {
  check(
    row && typeof row === 'object' && Object.keys(row).every(k => allowed.has(k)),
    '含未知管理策略或身份字段。',
  )
  check(
    !unsupported.some(k => row[k]) &&
      (!row.failoverTargets || (Array.isArray(row.failoverTargets) && !row.failoverTargets.length)),
    '无法保留原转发或通知策略，请先单独核对。',
  )
  check(
    protocol === row.protocol && ['tcp', 'udp', 'both'].includes(protocol),
    '请选择与导入行协议一致的本地模板。',
  )
  check(
    Number.isInteger(row.sourcePort) &&
      row.sourcePort >= 0 &&
      row.sourcePort <= 65535 &&
      Number.isInteger(row.targetPort) &&
      row.targetPort > 0 &&
      row.targetPort <= 65535 &&
      typeof row.targetIp === 'string' &&
      typeof row.isEnabled === 'boolean',
    '请核对入口、目标和启用状态。',
  )
  const managed = ['adminManaged', 'rateLimitMbps', 'trafficLimit', 'trafficMode', 'expiresAt'].some(k =>
    Object.hasOwn(row, k),
  )
  check(admin || (!Object.hasOwn(row, 'policy') && !managed), '客户不能导入管理员策略。')
  check(!managed || !Object.hasOwn(row, 'policy'), '不能叠加两种管理策略。')
  const host = row.targetIp.replace(/^\[|\]$/g, '')
  const target = (host.includes(':') ? '[' + host + ']' : host) + ':' + row.targetPort
  if (!admin)
    return {
      name: row.name || target,
      port: row.sourcePort || undefined,
      target_host: host,
      target_port: row.targetPort,
      destination_mode: 'custom',
    }
  const policy = row.policy || {}
  if (managed) {
    const {rateLimitMbps = 0, trafficLimit = 0, trafficMode = 'both', expiresAt} = row
    const directions = {outbound: 'download', max: 'max', both: 'total'}
    check(
      Number.isSafeInteger(rateLimitMbps) &&
        rateLimitMbps >= 0 &&
        rateLimitMbps <= 1000000 &&
        Number.isSafeInteger(trafficLimit) &&
        trafficLimit >= 0 &&
        Object.hasOwn(directions, trafficMode),
      '限速、流量字节数或计量方向不支持。',
    )
    check(
      entries === 1 || (!rateLimitMbps && !trafficLimit),
      '多入口独立计量可能改变原规则总限额，请改用单入口模板并核对。',
    )
    if (rateLimitMbps) policy.up_mbps = policy.down_mbps = rateLimitMbps
    if (trafficLimit)
      policy.limits = {
        quota_bytes: trafficLimit,
        direction: directions[trafficMode],
        multiplier_milli: 1000,
        reset: 'never',
      }
    if (expiresAt != null) {
      check(
        typeof expiresAt === 'string' &&
          /(?:Z|[+-]\d\d:\d\d)$/.test(expiresAt) &&
          Number.isFinite(Date.parse(expiresAt)),
        '到期时间需要明确时区。',
      )
      policy.limits = {...policy.limits, expires_at: new Date(expiresAt).toISOString()}
    }
  }
  check(
    typeof policy === 'object' &&
      Object.keys(policy).every(k =>
        ['up_mbps', 'down_mbps', 'limits', 'groups', 'warn_bytes', 'listen_family', 'target_family'].includes(
          k,
        ),
      ),
    '管理员策略只允许限速、额度、分组和地址族。',
  )
  if (policy.limits)
    check(
      Object.keys(policy.limits).every(k =>
        [
          'max_ips',
          'max_connections',
          'quota_bytes',
          'expires_at',
          'direction',
          'reset',
          'reset_day',
          'multiplier_milli',
        ].includes(k),
      ),
      '不支持导入计费归属或动态限速。',
    )
  for (const n of [policy.warn_bytes, policy.limits?.quota_bytes])
    check(n === undefined || Number.isSafeInteger(n), '额度数值超出安全精度。')
  return {name: row.name || target, target, port: row.sourcePort, disabled: !row.isEnabled, ...policy}
}

export function exportV2(row, t, port) {
  check(
    t && !row.targets && !row.next_stage && !row.destination_id && !row.shared_quota && !row.grant_quota,
    '仅支持单目标、非业务托管的线路，其他线路请选原生 JSON。',
  )
  const target = /^(?:\[([^\]]+)\]|([^:]+)):(\d+)$/.exec(row.target)
  check(target, '目标地址格式无效。')
  const {up_mbps, down_mbps, limits, groups, warn_bytes, listen_family, target_family} = row
  const result = {
    name: row.name,
    sourcePort: port,
    targetIp: target[1] || target[2],
    targetPort: +target[3],
    protocol: t.protocol,
    isEnabled: !row.disabled,
    policy: {up_mbps, down_mbps, limits, groups, warn_bytes, listen_family, target_family},
  }
  const direction = {total: 'both', download: 'outbound', max: 'max'}[limits?.direction || 'total']
  if (
    t.paths?.length === 1 &&
    (up_mbps || 0) === (down_mbps || 0) &&
    !groups?.length &&
    !warn_bytes &&
    !listen_family &&
    !target_family &&
    direction &&
    (!limits?.multiplier_milli || limits.multiplier_milli === 1000) &&
    (!limits?.reset || limits.reset === 'never') &&
    Object.keys(limits || {}).every(k =>
      ['quota_bytes', 'direction', 'expires_at', 'reset', 'multiplier_milli'].includes(k),
    )
  ) {
    delete result.policy
    Object.assign(result, {
      adminManaged: true,
      rateLimitMbps: up_mbps || 0,
      trafficLimit: limits?.quota_bytes || 0,
      trafficMode: direction,
      expiresAt: limits?.expires_at,
    })
  }
  ruleV2(result, t.protocol, true, t.paths?.length)
  return result
}
export function exportNY(row, t, port) {
  check(
    t &&
      !row.next_stage &&
      !row.destination_id &&
      !row.limits &&
      !row.shared_quota &&
      !row.grant_quota &&
      !t.transport?.tls_server_name &&
      !t.transport?.websocket_path,
    'ny 无法保留额度、落地引用或承载策略，请选原生 JSON。',
  )
  check((row.up_mbps || 0) === (row.down_mbps || 0), 'ny 只支持对称限速。')
  const item = {
    name: row.name,
    listen_port: port,
    dest: row.targets?.addresses || row.target,
    speed_limit: (row.up_mbps || 0) * 125000,
    accept_proxy_protocol: t.transport?.proxy_receive ? 1 : 0,
    proxy_protocol: {v1: 1, v2: 3}[t.transport?.proxy_send] || 0,
  }
  if (row.targets) {
    item.dest_policy = {round_robin: 'round', ip_hash: 'ip_hash', random: 'random', failover: 'failover'}[
      row.targets.strategy
    ]
    check(
      item.dest_policy && Object.keys(row.targets).every(k => ['strategy', 'addresses'].includes(k)),
      'ny 无法保留此多目标策略。',
    )
  }
  return item
}

export function policySummary(row) {
  const l = row.limits
  return [
    row.up_mbps && '上行 ' + row.up_mbps + ' Mbit/s',
    row.down_mbps && '下行 ' + row.down_mbps + ' Mbit/s',
    l?.quota_bytes &&
      '每入口 ' +
        l.quota_bytes +
        ' 字节 · ' +
        ({total: '双向', download: '下载', max: '较大方向', upload: '上传'}[l.direction] || '双向') +
        ' · 倍率 ' +
        (l.multiplier_milli || 1000) / 1000 +
        ' · ' +
        ({daily: '每日', monthly: '每月', weekly: '每周'}[l.reset] || '不重置'),
    l?.expires_at && '到期 ' + l.expires_at,
    l?.max_ips && '来源 IP 上限 ' + l.max_ips,
    l?.max_connections && '并发上限 ' + l.max_connections,
  ]
    .filter(Boolean)
    .join(' · ')
}
