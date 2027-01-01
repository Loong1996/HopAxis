// Import is a projection into customer-visible fields. Never forward a
// parsed object verbatim or accept a catalog, account or billing record.
import {ruleV2} from './batch-transfer.js'
const format = 'hopaxis.selfservice'
const maxUTF8 = 4 * 1024 * 1024
const maxRows = 5000
export const partSize = 500
const limited = (ok, why) => {
  if (!ok) throw new Error(why)
}
const literal = host => (host.includes(':') ? '[' + host + ']' : host)
const tuple = (host, port) => literal(host) + ':' + port
const strategies = {round: 'round_robin', random: 'random', ip_hash: 'ip_hash', failover: 'failover'}
const proxy = {0: 'off', 1: 'v1', 3: 'v2'}
const positive = n => Number.isInteger(n) && n >= 1 && n <= 65535
function keys(value, accepted) {
  limited(
    value &&
      typeof value === 'object' &&
      !Array.isArray(value) &&
      Object.keys(value).every(k => accepted.includes(k)),
    '文件含未知字段、管理参数或身份信息。',
  )
}
function parseJSON(text) {
  let value
  try {
    value = JSON.parse(text)
  } catch {
    throw new Error('无法读取 JSON，请核对格式。')
  }
  const pending = [value]
  let count = 0
  while (pending.length) {
    const obj = pending.pop()
    if (!obj || typeof obj !== 'object') continue
    const entries = Object.values(obj)
    if (!Array.isArray(obj)) count += entries.length
    for (const item of entries) pending.push(item)
  }
  let tokens = 0
  for (const token of text.matchAll(/"(?:[^"\\]|\\.)*"(\s*:)?/g)) if (token[1]) tokens++
  limited(tokens === count, 'JSON 中存在重复字段。')
  return value
}

function parseAddress(value) {
  const parts =
    typeof value === 'string' && /^(\[[0-9A-Fa-f:.]+\]|[a-zA-Z0-9.-]+):([1-9]\d{0,4})$/.exec(value)
  limited(parts && positive(Number(parts[2])), '目标需要 IP 或域名和端口，IPv6 请加方括号。')
  return {host: parts[1].replace(/^\[|\]$/g, ''), port: Number(parts[2])}
}

export function fromRule(row) {
  limited(!row.readonly, '只读规则不能导出或复制。')
  const item = {
    name: row.name,
    source: row.source,
    template: row.template,
    port: row.port,
    protocol: row.protocol,
    destination_mode: row.destination_mode,
    proxy: row.proxy || 'inherit',
  }
  if (row.listen_family) item.listen_family = row.listen_family
  if (row.target_family) item.target_family = row.target_family
  if (item.destination_mode === 'fixed') item.destination = row.destination
  else if (item.destination_mode === 'multi')
    item.targets = {
      version: 1,
      strategy: row.targets.strategy,
      items: row.targets.items.map(({host, port}) => ({host, port})),
    }
  else {
    item.target_host = row.target_host
    item.target_port = row.target_port
  }
  return item
}

function readExportRow(row, line) {
  keys(row, [
    'name',
    'source',
    'template',
    'port',
    'protocol',
    'destination_mode',
    'destination',
    'target_host',
    'target_port',
    'listen_family',
    'target_family',
    'random',
    'auto',
    'targets',
    'proxy',
    'groups',
    'paused',
    'destination_label',
    'template_label',
  ])
  const {groups = [], paused = false, destination_label, template_label, ...rule} = row
  limited(
    Array.isArray(groups) &&
      groups.length <= 32 &&
      groups.every(v => typeof v === 'string') &&
      typeof paused === 'boolean',
    '无效的分组或初始状态。',
  )
  if (rule.targets) {
    keys(rule.targets, ['version', 'strategy', 'items'])
    limited(Array.isArray(rule.targets.items) && rule.targets.items.length <= 11, '目标组过大或格式错误。')
    for (const item of rule.targets.items) keys(item, ['host', 'port'])
  }
  return {line, groups, paused, rule: {action: 'create', ...rule}}
}

export function exportParts(rows, type, sources = [], transfer = Date.now().toString(36)) {
  limited(rows.length > 0 && rows.length <= maxRows, '请选中 1–5000 条本人可编辑的规则。')
  const out = []
  const count = Math.ceil(rows.length / partSize)
  for (let part = 1; part <= count; part++) {
    const data = rows.slice((part - 1) * partSize, part * partSize).map(row => {
      const item = fromRule(row)
      const src = sources.find(v => v.id === row.source)
      if (type === 'txt') {
        limited(item.destination_mode === 'custom', 'TXT 只支持单个自定义目标。固定或多目标规则请使用 JSON。')
        return item.port + ':' + tuple(item.target_host, item.target_port)
      }
      if (type === 'ny') {
        limited(item.destination_mode !== 'fixed', '固定落地请使用 JSON 导出别名与本人引用。')
        const dest = item.targets
          ? item.targets.items.map(x => tuple(x.host, x.port))
          : tuple(item.target_host, item.target_port)
        const value = {name: item.name, listen_port: item.port, dest}
        if (item.targets)
          value.dest_policy = Object.keys(strategies).find(k => strategies[k] === item.targets.strategy)
        if (item.proxy !== 'inherit')
          value.proxy_protocol = Number(Object.keys(proxy).find(k => proxy[k] === item.proxy))
        return value
      }
      item.groups = row.groups || []
      item.paused = !!row.disabled
      item.template_label = src?.templates?.find(t => t.id === row.template)?.label
      if (item.destination_mode === 'fixed')
        item.destination_label = src?.grant?.destinations?.find(d => d.id === row.destination)?.label
      return item
    })
    if (type === 'json2') {
      for (const item of data)
        limited(
          item.destination_mode === 'custom' &&
            item.proxy === 'inherit' &&
            !item.listen_family &&
            !item.target_family,
          'JSON v2 只支持普通单目标，请改用原生 JSON。',
        )
    }
    const body =
      type === 'json2'
        ? JSON.stringify(
            {
              version: 2,
              rules: data.map(v => ({
                name: v.name,
                sourcePort: v.port,
                targetIp: v.target_host,
                targetPort: v.target_port,
                protocol: v.protocol,
                isEnabled: !v.paused,
              })),
            },
            null,
            2,
          )
        : type === 'txt'
          ? data.join('\n') + '\n'
          : JSON.stringify(
              type === 'ny' ? data : {format, version: 1, transfer, part, parts: count, rows: data},
              null,
              2,
            ) + '\n'
    limited(new TextEncoder().encode(body).length <= maxUTF8, '单片文件过大，请缩小导出范围。')
    out.push({
      name: 'hopaxis-' + type + '-' + part + '-of-' + count + (type === 'txt' ? '.txt' : '.json'),
      body,
    })
  }
  return out
}

function readNY(text, cfg) {
  let rows
  try {
    rows = JSON.parse(text)
  } catch {
    return text
      .split(/\r?\n/)
      .map((s, i) => (s.trim() ? mapNY(parseJSON(s), cfg, i + 1) : null))
      .filter(Boolean)
  }
  rows = parseJSON(text)
  return (Array.isArray(rows) ? rows : [rows]).map((value, i) => mapNY(value, cfg, i + 1))
}
function mapNY(row, cfg, line) {
  keys(row, [
    'name',
    'listen_port',
    'dest',
    'dest_policy',
    'proxy_protocol',
    'accept_proxy_protocol',
    'speed_limit',
    'ip_limit',
    'connection_limit',
  ])
  limited(
    !['speed_limit', 'ip_limit', 'connection_limit', 'accept_proxy_protocol'].some(
      k => k in row && row[k] !== 0,
    ),
    'ny 用户规则不能设置入口 PROXY 信任、速率或会话上限。',
  )
  limited(row.listen_port === 0 || positive(row.listen_port), 'ny 的入口端口无效。')
  const values = Array.isArray(row.dest) ? row.dest : [row.dest]
  limited(values.length >= 1 && values.length <= 11, 'ny 每条规则仅允许 1–11 个最终目标。')
  const items = values.map(parseAddress)
  const rule = {...cfg, name: row.name || 'ny ' + line, action: 'create', port: row.listen_port || undefined}
  if (row.proxy_protocol !== undefined) {
    limited(
      Number.isInteger(row.proxy_protocol) && Object.hasOwn(proxy, row.proxy_protocol),
      '不支持此 ny PROXY 发送方式。',
    )
    rule.proxy = proxy[row.proxy_protocol]
    if (rule.proxy === 'off' && cfg.protocol !== 'tcp') rule.proxy = 'inherit'
  }
  if (items.length === 1) {
    limited(!row.dest_policy || Object.hasOwn(strategies, row.dest_policy), 'ny 目标策略无效。')
    Object.assign(rule, {destination_mode: 'custom', target_host: items[0].host, target_port: items[0].port})
  } else {
    limited(Object.hasOwn(strategies, row.dest_policy), 'ny 多目标需要明确的切换策略。')
    Object.assign(rule, {
      destination_mode: 'multi',
      targets: {version: 1, strategy: strategies[row.dest_policy], items},
    })
  }
  return {line, paused: true, rule}
}

export function importParts(texts, type, config = {}) {
  const sources = Array.isArray(texts) ? texts : [texts]
  limited(
    sources.length > 0 &&
      sources.length <= 10 &&
      sources.every(s => typeof s === 'string') &&
      sources.reduce((n, s) => n + new TextEncoder().encode(s).length, 0) <= maxUTF8,
    '文件总计最多 4 MiB，最多 10 片。',
  )
  const cfg = {source: config.source, template: config.template, protocol: config.protocol}
  let rows = []
  if (type === 'json' || type === 'json2') {
    const pieces = sources.map(parseJSON)
    if (pieces.length === 1 && pieces[0]?.version === 2 && Array.isArray(pieces[0].rules)) {
      const rules = pieces[0].rules
      limited(rules.length > 0 && rules.length <= maxRows, '请导入 1–5000 条规则。')
      const chunks = []
      for (let i = 0; i < rules.length; i += partSize)
        chunks.push(
          rules.slice(i, i + partSize).map((r, j) => {
            try {
              return {
                line: i + j + 1,
                paused: !r.isEnabled,
                rule: {...cfg, ...ruleV2(r, cfg.protocol), action: 'create'},
              }
            } catch (e) {
              throw new Error('第 ' + (i + j + 1) + ' 项，' + e.message)
            }
          }),
        )
      return chunks
    }
    const seen = new Set()
    for (const p of pieces) {
      keys(p, ['format', 'version', 'part', 'parts', 'transfer', 'rows'])
      limited(
        p.format === format &&
          p.version === 1 &&
          Array.isArray(p.rows) &&
          p.rows.length <= partSize &&
          typeof p.transfer === 'string' &&
          p.transfer === pieces[0].transfer &&
          Number.isInteger(p.parts) &&
          p.parts <= 10 &&
          p.parts === pieces[0].parts &&
          Number.isInteger(p.part) &&
          p.part > 0 &&
          p.part <= p.parts &&
          !seen.has(p.part),
        '文件版本、分片编号或导出批次不一致。',
      )
      seen.add(p.part)
    }
    pieces.sort((a, b) => a.part - b.part)
    for (const p of pieces)
      rows.push(...p.rows.map((row, i) => readExportRow(row, (p.part - 1) * partSize + i + 1)))
  } else {
    const raw = sources.join('\n')
    if (type === 'ny') rows = readNY(raw, cfg)
    else if (type === 'txt') {
      for (const [i, line] of raw.split(/\r?\n/).entries()) {
        if (!line.trim()) continue
        const parts = /^(?:([1-9]\d{0,4}):)?(\[[0-9a-fA-F:.]+\]:\d+|[a-zA-Z0-9.-]+:\d+)$/.exec(line.trim())
        limited(
          parts && (!parts[1] || positive(Number(parts[1]))),
          'TXT 请按 入口端口:主机:目标端口 逐行填写，IPv6 请加方括号。',
        )
        const {host, port} = parseAddress(parts[2])
        rows.push({
          line: i + 1,
          rule: {
            ...cfg,
            action: 'create',
            name: 'TXT ' + (i + 1),
            port: parts[1] ? Number(parts[1]) : undefined,
            destination_mode: 'custom',
            target_host: host,
            target_port: port,
          },
        })
      }
    } else throw new Error('未知的导入格式。')
  }
  limited(rows.length > 0 && rows.length <= maxRows, '请导入 1–5000 条规则。')
  const chunks = []
  for (let i = 0; i < rows.length; i += partSize) chunks.push(rows.slice(i, i + partSize))
  return chunks
}
