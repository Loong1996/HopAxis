// Client-side checks improve row-level feedback. Only the controller planner
// can authorize a draft and allocate actual Node / IX ports.
import {ruleV2, exportV2, exportNY} from './batch-transfer.js'
import {availablePorts, readNY} from './ny.js'
import {makeID} from './ui.js'
import {managedBy} from './service-index.js'

const capacity = 12000
const importLimit = 5000
export const fileLimit = 4 * 1024 * 1024
const invalidText = /[\u0000-\u001f\u007f-\u009f]/u

function ensure(ok, reason) {
  if (!ok) throw new Error(reason)
}
export const managers = {
  'forward-groups': {type: '转发组子规则', label: '转发链与主备组'},
  commerce: {type: '订阅线路', label: '订阅管理'},
  selfservice: {type: '自助线路', label: '自助转发'},
  metered: {type: '按量线路', label: '按流量计费'},
}
function requireEditable(item) {
  const section = managedBy(item)
  if (section) {
    const {type, label} = managers[section]
    throw new Error(
      type + '不支持批量操作，请前往「' + (section === 'commerce' ? '订阅与订单' : label) + '」处理。',
    )
  }
}
function lineValue(s, max) {
  return typeof s === 'string' && !invalidText.test(s) && s === s.trim() && Array.from(s).length <= max
}

export function parseGroups(raw) {
  const values = Array.isArray(raw)
    ? raw
    : raw
        .split(/[,，\n]/u)
        .map(v => v.trim())
        .filter(Boolean)
  const groups = [...new Set(values)]
  ensure(groups.length <= 16, '一条线路最多加入 16 个分组。')
  for (const g of groups) ensure(g && lineValue(g, 32), '请填写 1 至 32 字的分组名。')
  return groups
}

function ports(raw, limit = capacity, reason = '展开后的线路数量超过上限，请缩小端口范围。') {
  const result = []
  const parts = raw.split(/[,，]/)
  for (const part of parts) {
    const pair = part.trim().split('-')
    ensure(
      pair.length <= 2 && pair.every(v => /^\d{1,5}$/.test(v)),
      '端口应为数字或连续范围，例如 10001-10005。',
    )
    const lo = Number(pair[0]),
      hi = Number(pair.at(-1))
    ensure(lo >= 1 && hi <= 65535 && hi >= lo, '端口范围应递增且位于 1 至 65535 之间。')
    ensure(hi - lo + 1 <= limit - result.length, reason)
    for (let i = lo; i <= hi; i++) result.push(i)
  }
  return result
}

// The final allocation remains subject to the planner and to the ticket.
export function mixedPorts(text, items, catalog, assigned, listeners) {
  const values = []
  for (const part of text.split(/[,，]/)) {
    if (part.trim() === '*') values.push(0)
    else values.push(...ports(part, items.length - values.length))
    ensure(values.length <= items.length, '端口数量不能超过待分配行数。')
  }
  ensure(values.length === items.length, '端口数量应等于待分配行数。')
  const free = new Map(),
    used = new Set(values)
  for (const s of catalog.services) if (s.port) used.add(s.port)
  return values.map((port, i) => {
    if (port) return port
    const id = items[i].template_id
    if (!free.has(id)) {
      const t = catalog.templates.find(t => t.id === id)
      ensure(t, '请核对模板。')
      const pool = availablePorts(t, catalog, assigned, listeners)
      ensure(pool.automatic, '随机选号需要所有入口配置可用端口池。')
      const options = []
      for (let p = 1; p <= 65535; p++) if (pool.free[p] && !used.has(p)) options.push(p)
      free.set(id, options)
    }
    const options = free.get(id)
    while (options.length) {
      const j = crypto.getRandomValues(new Uint32Array(1))[0] % options.length
      const chosen = options[j]
      options[j] = options.at(-1)
      options.pop()
      if (!used.has(chosen)) {
        used.add(chosen)
        return chosen
      }
    }
    throw new Error('所有入口的公共空闲端口不足。')
  })
}

function splitTarget(raw) {
  const match = /^(\[[0-9A-Fa-f:.]+\]|[a-zA-Z0-9.-]+):(\d{1,5}(?:-\d{1,5})?)$/.exec(raw)
  ensure(match, '请填写主机和端口。IPv6 地址请加方括号，例如 [::1]:443。')
  return match.slice(1)
}
function endpoint(raw) {
  const [host, port] = splitTarget(raw)
  return host + ':' + ports(port, 1)[0]
}

function expandLine(line, limit, reason) {
  // A bare target uses the intersection of entry port pools.
  const match = /^(?:(\d[\d,，-]*)(?:\s*(?:->|=>|→|=)\s*|\s+))?(\S+)(?:\s+(.+))?$/u.exec(line)
  ensure(match, '格式应为「入口端口 → 落地:端口 名称」。')
  const [, listen, remote, name] = match
  const [host, span] = splitTarget(remote)
  const targets = ports(span, limit, reason)
  const explicit = listen && listen !== '0' ? ports(listen, limit, reason) : null
  const count = explicit?.length || targets.length
  ensure(targets.length === 1 || targets.length === count, '两侧范围数量应一致，或使用单个落地端口。')
  return Array.from({length: count}, (_, i) => {
    const target = host + ':' + targets[i % targets.length]
    const port = explicit?.[i] || 0
    const label = count === 1 ? name || target : (name || target) + ' · ' + (port || targets[i])
    return {name: label, port, target, disabled: false}
  })
}

function normalizeItem(record, config, templates, destinations) {
  ensure(record && typeof record === 'object' && !Array.isArray(record), '需要一条线路对象。')
  // Reject case variants which encoding/json would otherwise match to
  // id or restart_token after the explicit field removal below.
  ensure(
    Object.keys(record).every(k => /^[a-z][a-z0-9_]*$/.test(k)),
    '字段名称请使用小写和下划线。',
  )
  const item = {...record}
  requireEditable(item)
  // Imported rows never replace existing IDs or replay a previous restart.
  delete item.id
  delete item.restart_token
  if (config.template) item.template_id = config.template
  ensure(templates.has(item.template_id), '模板不存在，请选择当前控制器中的模板。')
  ensure(
    item.port === undefined || (Number.isInteger(item.port) && item.port >= 0 && item.port <= 65535),
    '入口端口应为 0 至 65535 的整数。',
  )
  if (item.destination_id) {
    const d = destinations.get(item.destination_id)
    ensure(d, '落地资源不存在，请核对 destination_id 或改用固定地址。')
    ensure(!item.target || item.target === d.target, '引用的落地资源地址已变化，请核对后重新导入。')
    item.target = d.target
  }
  ensure(typeof item.target === 'string', '请提供落地地址和端口。')
  item.target = endpoint(item.target)
  if (item.targets != null) {
    ensure(
      Array.isArray(item.targets.addresses) && item.targets.addresses.every(v => typeof v === 'string'),
      '多目标线路的 targets.addresses 须为地址数组。',
    )
  }
  item.port ??= 0
  item.name = item.name ?? item.target
  ensure(lineValue(item.name, 128), '线路名不得超过 128 字，且不能有首尾空格或控制字符。')
  if (item.groups != null) {
    ensure(Array.isArray(item.groups), '分组应为字符串数组。')
    item.groups = parseGroups(item.groups)
  }
  ensure(item.disabled === undefined || typeof item.disabled === 'boolean', '停用状态必须是布尔值。')
  if (config.state !== 'keep') item.disabled = config.state === 'disabled'
  return item
}

function parseJSON(text, templates, config) {
  let value
  try {
    value = JSON.parse(text)
  } catch {
    throw new Error('JSON 格式有误，请检查引号、逗号和括号。')
  }
  if (!Array.isArray(value)) {
    if (value?.version === 2 && Array.isArray(value.rules)) {
      ensure(value.rules.length <= importLimit, '导入超过 5000 项。')
      const t = templates.find(t => t.id === config.template)
      return value.rules.map((r, i) => {
        try {
          return ruleV2(r, t?.protocol, true, t?.paths?.length)
        } catch (e) {
          throw new Error('第 ' + (i + 1) + ' 项，' + e.message)
        }
      })
    }
    ensure(
      value?.format === 'hopaxis-services' && value.version === 1,
      '只支持 HopAxis 线路导出文件或线路数组。',
    )
    value = value.services
  }
  ensure(
    Array.isArray(value) && value.length <= importLimit,
    '线路数据须为不超过 ' + importLimit + ' 项的数组。',
  )
  return value
}

function readImport(text, config, catalog, assigned, listeners) {
  const raw = text.trim()
  ensure(raw, '请粘贴内容或选择文件。')
  ensure(new Blob([raw]).size <= fileLimit, '文件不能超过 4 MiB，请分批导入。')
  // [IPv6]:port is valid text and is not the start of a JSON array.
  const json = raw[0] === '{' || /^\[\s*(?:\{|\])/.test(raw)
  const templates = new Set(catalog.templates.map(v => v.id))
  const destinations = new Map((catalog.destinations || []).map(v => [v.id, v]))
  const added = [],
    labels = new Map(),
    issues = []
  const remaining = capacity - catalog.services.length
  ensure(remaining > 0, '目录已达到 ' + capacity + ' 条线路上限。')
  const quota = '目录最多 ' + capacity + ' 条线路，剩余 ' + remaining + ' 条名额。'
  if (config.addFormat === 'ny') {
    const {items, merged} = readNY(text, config, catalog, assigned, listeners, importLimit, row =>
      normalizeItem(row, {template: config.template, state: 'disabled'}, templates, destinations),
    )
    ensure(items.length <= remaining, quota)
    for (const {ref, item} of items) {
      item.id = makeID('s')
      added.push(item)
      labels.set(item.id, ref)
    }
    return {added, labels, merged}
  }
  const rows = json ? parseJSON(raw, catalog.templates, config) : text.split(/\r?\n/)
  const limit = Math.min(importLimit, remaining)
  const limitMessage =
    remaining < importLimit ? quota : '单次导入最多 ' + importLimit + ' 条线路，请分批导入。'
  for (const [index, value] of rows.entries()) {
    if (!json && (!value.trim() || value.trim().startsWith('#'))) continue
    const ref = json ? '第 ' + (index + 1) + ' 项' : '第 ' + (index + 1) + ' 行'
    try {
      ensure(added.length < limit, limitMessage)
      if (json && value && typeof value === 'object' && ('listen_port' in value || 'dest' in value)) {
        throw new Error('请将导入格式切换为 ny / Nyanpass。')
      }
      const parsed = json
        ? [value]
        : expandLine(
            value.trim().replace(/^(\d{1,5}):(?=\[|[a-zA-Z0-9.-]+:\d)/, '$1 → '),
            limit - added.length,
            limitMessage,
          )
      for (const row of parsed) {
        const item = normalizeItem(row, config, templates, destinations)
        item.id = makeID('s')
        added.push(item)
        labels.set(item.id, ref)
      }
    } catch (e) {
      issues.push(ref + '，' + e.message)
      if (issues.length === 5) break
    }
  }
  ensure(!issues.length, issues.join(' '))
  ensure(added.length, '没有可导入的线路。')
  if (config.addPorts?.trim()) {
    const blank = added.filter(v => !v.port)
    const mixed = mixedPorts(
      config.addPorts,
      blank,
      {...catalog, services: [...catalog.services, ...added]},
      assigned,
      listeners,
    )
    blank.forEach((v, i) => {
      v.port = mixed[i]
    })
  }
  return {added, labels}
}

export function exportPayload(selected, format, assigned, templates = []) {
  ensure(selected.length, '请先选择要导出的线路。')
  selected.forEach(requireEditable)
  if (format === 'txt') {
    ensure(!selected.some(s => s.targets), 'TXT 无法保留多目标和调度策略，请选择 JSON 导出。')
    return (
      selected
        .map(s => (assigned.get(s.id) || s.port || 0) + ' → ' + s.target + (s.name ? ' ' + s.name : ''))
        .join('\n') + '\n'
    )
  }
  if (format === 'ny' || format === 'json2') {
    const convert = format === 'ny' ? exportNY : exportV2
    const rules = selected.map((s, i) => {
      try {
        return convert(
          s,
          templates.find(t => t.id === s.template_id),
          assigned.get(s.id) || s.port || 0,
        )
      } catch (e) {
        throw new Error('第 ' + (i + 1) + ' 项，' + e.message)
      }
    })
    return (
      JSON.stringify(format === 'ny' ? rules : {format: 'hopaxis-services', version: 2, rules}, null, 2) +
      '\n'
    )
  }
  const services = selected.map(s => {
    const copy = {...s}
    delete copy.id
    delete copy.restart_token
    return copy
  })
  return JSON.stringify({format: 'hopaxis-services', version: 1, services}, null, 2) + '\n'
}

function modifyTarget(item, config, destinations) {
  const mode = config.targetMode
  if (mode === 'keep') return
  ensure(!item.targets, '多落地线路请在编辑页单独核对整个目标组。')
  if (mode === 'ref') {
    const d = destinations?.find(entry => entry.id === config.destination)
    ensure(d, '请选择已登记的落地资源。')
    item.destination_id = d.id
    item.target = d.target
    return
  }
  delete item.destination_id
  const [host, port] = splitTarget(item.target)
  const target = config.target.trim()
  if (mode === 'port') item.target = endpoint(host + ':' + target)
  else if (mode === 'host') item.target = endpoint(target + ':' + port)
  else item.target = endpoint(target)
}

function updateGroups(item, config) {
  const value = parseGroups([...config.checked, ...parseGroups(config.groups)])
  const old = item.groups || []
  ensure(value.length || config.groupMode === 'replace', '请选择或填写分组。')
  const next =
    config.groupMode === 'add'
      ? parseGroups([...old, ...value])
      : config.groupMode === 'remove'
        ? old.filter(g => !value.includes(g))
        : value
  if (next.length) item.groups = next
  else delete item.groups
}

function conflictCheck(draft, labels) {
  const templates = new Map(draft.templates.map(t => [t.id, t]))
  const nodes = new Map(draft.nodes.map(n => [n.id, n]))
  const used = new Map()
  for (const s of draft.services) {
    if (s.disabled || !s.port) continue
    const t = templates.get(s.template_id)
    if (!t) continue
    for (const path of t.paths) {
      for (const proto of t.protocol === 'both' ? ['tcp', 'udp'] : [t.protocol]) {
        const key = path.entry + '/' + proto + '/' + s.port
        const prev = used.get(key)
        const label = labels.get(s.id) || '「' + (s.name || s.target) + '」'
        ensure(
          !prev,
          label +
            ' 与' +
            prev +
            ' 共用 ' +
            (nodes.get(path.entry)?.name || path.entry) +
            ' 的 ' +
            proto.toUpperCase() +
            ' 端口 ' +
            s.port +
            '，请修改端口或模板。',
        )
        used.set(key, label)
      }
    }
  }
}

// Return a complete desired catalog. Failure at any row discards the whole
// draft, while input and selections stay in the editor for correction.
export function buildBatch(catalog, selected, config, assigned, listeners = []) {
  const draft = structuredClone(catalog)
  const changed = []
  let ignored = 0
  let labels = new Map()
  if (config.op === 'add') {
    const result = readImport(config.text, config, catalog, assigned, listeners)
    ignored = result.merged || 0
    draft.services.push(...result.added)
    changed.push(...result.added)
    labels = result.labels
  } else {
    ensure(selected.length > 0, '请勾选至少一条线路。')
    const chosen = new Set(selected.map(s => s.id))
    const copies = config.op === 'copy'
    if (copies)
      ensure(
        draft.services.length + chosen.size <= capacity,
        '复制后超过 ' + capacity + ' 条线路上限，请减少选择。',
      )
    const trial = config.op === 'trial'
    const assignedPorts =
      copies && config.copyMode === 'list'
        ? mixedPorts(
            config.copyPorts,
            selected.map(s => ({...s, template_id: config.template || s.template_id})),
            catalog,
            assigned,
            listeners,
          )
        : trial && config.trialPorts?.trim()
          ? mixedPorts(config.trialPorts, selected, catalog, assigned, listeners)
          : []
    if (assignedPorts.length) ensure(assignedPorts.length === selected.length, '端口数量应等于已选线路数量。')
    const next = []
    for (const s of draft.services) {
      if (!chosen.has(s.id)) {
        next.push(s)
        continue
      }
      requireEditable(s)
      if (config.op === 'delete') {
        changed.push(s)
        continue
      }
      const item = {...s}
      switch (config.op) {
        case 'trial':
          if (assignedPorts.length) item.port = assignedPorts[changed.length]
          modifyTarget(item, config, draft.destinations)
          break
        case 'edit':
        case 'copy':
          if (config.template) {
            ensure(
              draft.templates.some(t => t.id === config.template),
              '请选择可用的模板。',
            )
            item.template_id = config.template
          }
          modifyTarget(item, config, draft.destinations)
          if (copies) {
            item.id = makeID('s')
            item.name =
              Array.from(item.name || item.target)
                .slice(0, 125)
                .join('') + ' 副本'
            item.port =
              config.copyMode === 'preserve'
                ? assigned.get(s.id) || s.port || 0
                : config.copyMode === 'list'
                  ? assignedPorts[changed.length]
                  : 0
            delete item.restart_token
            next.push(s)
          }
          break
        case 'enable':
          item.disabled = false
          break
        case 'pause':
          item.disabled = true
          break
        case 'restart':
          if (!item.disabled) item.restart_token = makeID('r')
          break
        case 'group':
          updateGroups(item, config)
          break
        default:
          throw new Error('请选择操作。')
      }
      if (JSON.stringify(item) === JSON.stringify(s)) ignored++
      else changed.push(item)
      next.push(item)
    }
    draft.services = next
  }
  if (config.execution !== 'background') {
    ensure(
      changed.length > 0,
      config.op === 'restart'
        ? '所选线路均已停用，没有可重启的入口。'
        : '所选线路均无变化，请调整输入或选择范围。',
    )
    conflictCheck(draft, labels)
  }
  return {draft, changed, ignored}
}
