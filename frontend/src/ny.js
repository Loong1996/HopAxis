// Nyanpass exports are untrusted input. Project each supported field explicitly.
// Do not send an enabled "trial" plan to the server, even for port checking.
const fields = new Set([
  'name',
  'listen_port',
  'dest',
  'dest_policy',
  'speed_limit',
  'accept_proxy_protocol',
  'proxy_protocol',
  'ip_limit',
  'connection_limit',
])

function requireNY(ok, message) {
  if (!ok) throw new Error(message)
}

// JSON.parse keeps the last duplicate key. The supported schema contains no
// nested objects, so each row must have exactly as many key tokens as own keys.
// Never allow a repeated setting to silently remove a port or policy.
function checkKeys(text, rows) {
  let count = 0
  for (const match of text.matchAll(/"(?:[^"\\]|\\.)*"(\s*:)?/g)) if (match[1]) count++
  requireNY(
    count === rows.reduce((n, {value}) => n + Object.keys(value).length, 0),
    'ny 规则存在重复字段，请核对原始 JSON。',
  )
}

function records(text, limit) {
  let data
  try {
    data = JSON.parse(text)
  } catch {
    const rows = []
    for (const [index, line] of text.split(/\r?\n/).entries()) {
      if (!line.trim()) continue
      const ref = '第 ' + (index + 1) + ' 行'
      requireNY(rows.length < limit, 'ny 导入最多支持 ' + limit + ' 条记录。')
      try {
        rows.push({ref, value: JSON.parse(line)})
      } catch {
        throw new Error(ref + '，请填写逐行 JSON 对象或完整的 JSON 数组。')
      }
    }
    return rows
  }
  const items = Array.isArray(data) ? data : [data]
  requireNY(items.length <= limit, 'ny 导入最多支持 ' + limit + ' 条记录。')
  return items.map((value, i) => ({ref: '第 ' + (i + 1) + ' 项', value}))
}

// The server skips allocation for disabled services. Check current reservations
// and the shared local pool here. The planner re-checks on explicit activation.
export function availablePorts(template, catalog, assigned, listeners) {
  const entries = new Set(template.paths.map(p => p.entry))
  const intersects = proto => proto === 'both' || template.protocol === 'both' || proto === template.protocol
  const free = new Uint8Array(65536).fill(1, 1)
  let automatic = true
  for (const n of catalog.nodes) {
    if (!entries.has(n.id)) continue
    if (n.pool) {
      const allowed = new Uint8Array(65536)
      for (const range of n.pool.split(',')) {
        const [first, last = first] = range.split('-').map(Number)
        allowed.fill(1, first, last + 1)
      }
      for (let port = 1; port < free.length; port++) free[port] &= allowed[port]
    } else automatic = false
    for (const port of n.excluded || []) free[port] = 0
    const local = new Set((n.nat || []).map(m => m.port))
    for (const m of n.nat || []) if (!local.has(m.external)) free[m.external] = 0
  }
  for (const l of listeners) {
    if (entries.has(l.node_id) && intersects(l.protocol) && l.strategy !== 'reverse-exit') free[l.port] = 0
  }
  // Keep existing disabled fixed ports available for their original owners.
  const overlaps = new Set(
    catalog.templates
      .filter(t => intersects(t.protocol) && t.paths.some(p => entries.has(p.entry)))
      .map(t => t.id),
  )
  for (const s of catalog.services) {
    if (overlaps.has(s.template_id)) free[assigned?.get(s.id) || s.port || 0] = 0
  }
  return {free, automatic}
}

const strategies = new Map([
  ['round', 'round_robin'],
  ['random', 'random'],
  ['ip_hash', 'ip_hash'],
  ['failover', 'failover'],
])

// Compare normalized endpoints before merging fixed ports. Never resolve DNS.
function destination(raw, index) {
  const error = '第 ' + (index + 1) + ' 个 dest 无效，请填写域名、IPv4 或 [IPv6] 和 1 至 65535 的端口。'
  const match = typeof raw === 'string' && /^(\[[\da-fA-F:.]+\]|[a-zA-Z0-9.-]+):(\d{1,5})$/.exec(raw)
  requireNY(match && +match[2] > 0 && +match[2] <= 65535, error)
  let host = match[1].toLowerCase()
  if (host.startsWith('[')) {
    try {
      host = new URL('http://' + host).hostname
    } catch {
      throw new Error(error)
    }
    requireNY(host !== '[::]' && !/^\[(?:ff[\da-f]{2}:|::ffff:[\da-f]+:[\da-f]+\])/.test(host), error)
  } else if (/^[.\d]+$/.test(host)) {
    const octets = host.split('.')
    requireNY(
      octets.length === 4 &&
        octets.every(n => String(+n) === n && +n <= 255) &&
        host !== '0.0.0.0' &&
        host !== '255.255.255.255' &&
        (+octets[0] < 224 || +octets[0] > 239),
      error,
    )
  } else {
    host = host.replace(/\.$/, '')
    requireNY(
      host.length <= 253 &&
        host.split('.').every(label => /^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$/.test(label)),
      error,
    )
  }
  return host + ':' + Number(match[2])
}

function checkProxy({accept_proxy_protocol: receive = 0, proxy_protocol: send = 0}, template) {
  const t = template.transport || {}
  requireNY(receive === 0 || receive === 1, 'accept_proxy_protocol 仅支持 0（关闭）或 1（接收 TCP PROXY）。')
  requireNY(
    [0, 1, 3].includes(send),
    'proxy_protocol 仅支持 0（关闭）、1（v1）或 3（v2），不支持 UDP PROXY。',
  )
  const version = send === 3 ? 'v2' : send === 1 ? 'v1' : ''
  requireNY(
    !(receive || send || t.proxy_receive || t.proxy_send) || template.protocol === 'tcp',
    'PROXY 仅适用于 TCP 模板，不支持 UDP 或双协议。',
  )
  requireNY(
    (receive === 1) === (t.proxy_receive ?? false),
    'accept_proxy_protocol 与模板不符，规则要求' + (receive ? '开启' : '关闭') + ' PROXY 接收。',
  )
  requireNY(
    version === (t.proxy_send ?? ''),
    'proxy_protocol 与模板不符，规则要求' + (version ? '发送 PROXY ' + version : '关闭 PROXY 发送') + '。',
  )
  requireNY(
    !receive ||
      (Array.isArray(t.proxy_trusted) && t.proxy_trusted.length > 0 && t.proxy_trusted.length <= 64),
    'PROXY 接收模板须已配置可信代理，导入不会修改来源限制。',
  )
  return !!(receive || send)
}

function convert(r, template) {
  requireNY(r && typeof r === 'object' && !Array.isArray(r), '需要一条 ny 规则对象。')
  for (const key of Object.keys(r)) {
    requireNY(fields.has(key), '暂不支持 ny 字段「' + key.slice(0, 64) + '」，不会自动忽略。')
  }
  const port = r.listen_port
  requireNY(Number.isInteger(port) && port >= 0 && port <= 65535, 'listen_port 必须是 0 至 65535 的整数。')
  const dest = Array.isArray(r.dest) ? r.dest : [r.dest]
  requireNY(dest.length >= 1 && dest.length <= 11, 'dest 需要 1 至 11 个目标。')
  const addresses = dest.map(destination)
  requireNY(new Set(addresses).size === addresses.length, 'dest 目标地址重复，请核对主机与端口。')
  requireNY(!Object.hasOwn(r, 'name') || typeof r.name === 'string', 'name 须为字符串。')
  const strategy = strategies.get(r.dest_policy)
  requireNY(
    strategy || (addresses.length === 1 && (!Object.hasOwn(r, 'dest_policy') || r.dest_policy === '')),
    'dest_policy 仅支持 round、random、ip_hash 或 failover，多目标必须明确选择。',
  )
  const proxy = checkProxy(r, template)
  if (addresses.length > 1 || proxy) {
    const hops = template.driver === 'native' ? 0 : template.driver === 'gost' ? 1 : -1
    requireNY(
      !template.wireguard &&
        !template.policy &&
        template.paths.length &&
        template.paths.every(p => !p.mapping && (p.hops?.length || 0) === hops),
      'ny 多目标或 PROXY 仅支持 native 直连或每个入口经一个自管 IX 的 GOST 模板，不支持商家映射、WireGuard 或多出口。',
    )
  }
  for (const key of ['ip_limit', 'connection_limit']) {
    requireNY(!Object.hasOwn(r, key) || r[key] === 0, '无法无损转换非零 ' + key + '，请单独核对并配置。')
  }
  const speed = Object.hasOwn(r, 'speed_limit') ? r.speed_limit : 0
  requireNY(
    Number.isSafeInteger(speed) && speed >= 0 && speed % 125000 === 0 && speed <= 125000 * 1000000,
    'speed_limit 必须能精确换算为 0 至 1000000 的整数 Mbit/s。',
  )
  requireNY(!speed || !['nftables', 'iptables'].includes(template.driver), '内核 NAT 模板不支持 ny 限速。')
  const target = addresses[0]
  const item = {
    port,
    target,
    name: r.name || target,
    disabled: true,
    up_mbps: speed / 125000,
    down_mbps: speed / 125000,
  }
  if (addresses.length > 1) item.targets = {strategy, addresses}
  return item
}

export function readNY(text, config, catalog, assigned, listeners, limit, normalize) {
  const template = catalog.templates.find(t => t.id === config.template)
  requireNY(template, '请选择已有的线路模板。')
  requireNY(config.nyProtocol === template.protocol, '请选择与模板一致的协议。')
  const t = template.transport
  requireNY(!t?.tls_server_name && !t?.websocket_path, 'ny 导入暂不支持带 TLS 或 WSS 的模板，请单独配置。')
  requireNY(config.nyConfirm === 'on', '请核对所选模板与导入限制，并确认全部停用导入。')
  const {free, automatic} = availablePorts(template, catalog, assigned, listeners)
  const fixed = new Map(),
    items = []
  let merged = 0,
    auto = 0
  const rows = records(text, limit)
  const mappings = new Map((catalog.mappings || []).map(m => [m.id, m]))
  const targets = new Set(
    template.paths
      .filter(p => p.mapping)
      .map(p => {
        const m = mappings.get(p.mapping)
        return m?.confirmed ? m.target : null
      }),
  )
  for (const {ref, value} of rows) {
    try {
      const item = normalize(convert(value, template))
      const {port, target, up_mbps} = item
      requireNY(!targets.size || (targets.size === 1 && targets.has(target)), '商家映射未确认或与落地不符。')
      if (port) {
        const first = fixed.get(port)
        if (first) {
          requireNY(
            first.item.target === target &&
              first.item.up_mbps === up_mbps &&
              JSON.stringify(first.item.targets) === JSON.stringify(item.targets),
            '与' + first.ref + ' 的固定入口端口 ' + port + ' 冲突，请核对全部目标、顺序、策略和限速。',
          )
          merged++
          continue
        }
        requireNY(free[port], '入口端口 ' + port + ' 已占用、已排除或不在所有入口的端口池内。')
        fixed.set(port, {ref, item})
        free[port] = 0
      } else {
        requireNY(automatic, 'listen_port 为 0 时，每个入口都需要配置端口池。')
        auto++
      }
      items.push({ref, item})
    } catch (err) {
      throw new Error(ref + '，' + err.message)
    }
  }
  requireNY(items.length, '没有可导入的 ny 规则。')
  requireNY(!auto || free.reduce((n, x) => n + x, 0) >= auto, '入口的公共空闲端口不足，请核对端口池。')
  checkKeys(text, rows)
  return {items, merged}
}
