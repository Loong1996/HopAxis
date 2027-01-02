import {mountRegion, emptyRegion} from './react-root.js'
import {stamp, status, size, icon} from './ui.js'

export const ui = {
  page: 'routes',
  current: '',
  resource: 'nodes',
  traffic: 'host',
  period: 'month',
  activity: 'nodes',
  search: '',
  nodeFilter: '',
  serviceFilter: '',
  state: null,
  busy: false,
  editing: false,
  theme: 'system',
  updated: 0,
  routeFilter: 'all',
  routeView: 'map',
  sort: 'name',
  descending: false,
  routePager: null,
}

export const labels = {
  nodes: '节点',
  destinations: '落地资源',
  mappings: '商家映射',
  templates: '线路模板',
  services: '线路',
}
export const drivers = {
  native: '内置转发',
  realm: 'Realm',
  gost: 'GOST',
  'fxp-v1': 'FXP V1',
  'fxp-v2udp': 'FXP V2 · UDP FEC',
  'fxp-v3': 'FXP V3',
  nftables: 'nftables',
  iptables: 'iptables',
  'nftables-managed': 'nftables · 计费转发',
  'iptables-managed': 'iptables · 计费转发',
  nginx: 'Nginx Stream',
  socat: 'socat',
  external: '本机传输服务',
}
export const protocols = {both: 'TCP + UDP', tcp: 'TCP', udp: 'UDP'}
export const activeJob = () => ui.state.jobs.find(j => ['pending', 'rolling_back'].includes(j.status))
export const catalog = () => ui.state.catalog
export const find = (kind, id) => catalog()[kind].find(item => item.id === id)
export const name = (kind, id) =>
  kind === 'nodes' && id?.startsWith('@') ? '商家池 · ' + id.slice(1) : find(kind, id)?.name || id
export function vendorInventory() {
  const used = new Map(),
    pools = new Map(),
    now = Date.now() / 1000
  for (const r of ui.state.plan?.routes || [])
    for (const b of r.exits || []) if (b.mapping) used.set(b.mapping, r.service_id)
  for (const m of catalog().mappings || []) {
    if (!m.pool) continue
    const id = '@' + m.pool
    if (!pools.has(id)) pools.set(id, {id, name: name('nodes', id), free: 0, total: 0, expired: 0})
    const group = pools.get(id)
    group.total++
    if (m.expires_at && m.expires_at <= now) group.expired++
    else if (m.confirmed && !used.has(m.id)) group.free++
  }
  return {used, pools: [...pools.values()]}
}
export const node = id => ui.state.nodes.find(n => n.id === id) || {}
export const driverName = key => drivers[key] || key
export const protocolName = key => protocols[key] || key
export const currentRoutes = id => ui.state.plan.routes.filter(r => r.service_id === id)

export function normalize(data) {
  for (const key of ['history', 'nodes', 'jobs', 'keys', 'usage']) data[key] ??= []
  for (const key in labels) data.catalog[key] ??= []
  data.plan = normalizePlan(data.plan)
  data.jobs.sort((a, b) => +new Date(b.created_at) - +new Date(a.created_at))
  data.history.sort((a, b) => b.revision - a.revision)
  return data
}

export function normalizePlan(plan) {
  return {
    listeners: plan?.listeners || [],
    routes: plan?.routes || [],
    changes: plan?.changes || [],
    order: plan?.order || [],
  }
}

export function nodeStatus(n) {
  if (!n.enrolled) return status('待接入', 'muted')
  if (!n.online) return status('离线', 'warn')
  if (n.error) return status('异常', 'bad')
  return status('在线', 'ok')
}
export function jobStatus(job) {
  const values = {
    pending: ['下发中', 'warn'],
    rolling_back: ['回退中', 'warn'],
    failed: ['失败', 'bad'],
    succeeded: ['已完成', 'ok'],
  }
  return status(...(values[job.status] ?? [job.status, 'muted']))
}
export const strategyNames = {
  random: '随机',
  ip_hash: '来源 IP 哈希',
  round_robin: '轮询',
  latency: '低延迟优先',
  failover: '故障备用',
  reverse: '出口主动回连',
}
export const pathNodes = template => (template?.paths || []).flatMap(p => [p.entry, ...(p.hops || [])])
const exitsByEntry = new WeakMap()
export function exitReport(service, entry, route) {
  if (!entry.exits?.length) return
  let reports = exitsByEntry.get(entry.exits)
  if (!reports) {
    reports = new Map()
    for (const report of entry.exits) {
      if (!reports.has(report.service_id)) reports.set(report.service_id, [])
      reports.get(report.service_id).push(report)
    }
    exitsByEntry.set(entry.exits, reports)
  }
  const listener = route?.listener_ids?.[0]
  return reports.get(service.id)?.find(x => !listener || x.listener_id === listener)
}

const admissionIndex = new WeakMap()
export function entryReasons(template, r) {
  const snapshot = ui.state?.entry_visibility
  if (!snapshot || !template || !r) return []
  if (!admissionIndex.has(snapshot)) {
    admissionIndex.set(snapshot, {
      groups: new Set(snapshot.groups || []),
      entries: new Set(snapshot.entries || []),
      exits: new Set(snapshot.exits || []),
      applied: new Set(snapshot.applied || []),
    })
  }
  const data = admissionIndex.get(snapshot),
    reasons = []
  if (data.groups.has(template.entry_group)) reasons.push('入口组已停用')
  if (
    data.entries.has(r.entry) &&
    (template.entry_group || template.paths?.length > 1) &&
    !template.paths?.find(p => p.entry === r.entry)?.mapping
  )
    reasons.push('入口达到调度阈值')
  if (!reasons.length && data.applied.has(r.listener_ids?.[0])) reasons.push('等待入口恢复回执')
  if (
    r.exits?.length > 1 &&
    r.exits.every(b => data.exits.has(b.node_id) || (b.expires_at > 0 && b.expires_at * 1000 <= Date.now()))
  )
    reasons.push('无可用调度出口')
  return reasons
}
export function routeHealth(
  service,
  template = find('templates', service.template_id),
  getNode = node,
  routes,
  changing = activeJob()?.nodes,
) {
  if (service.disabled) return ['已停用', 'muted', 'disabled']
  if (!template?.paths?.length) return ['缺少路径', 'bad', 'attention']
  if (ui.state?.entry_visibility) {
    const paths = routes || currentRoutes(service.id)
    const held = paths.map(r => entryReasons(template, r)).filter(v => v.length)
    if (held.length) return [held.length === paths.length ? held[0][0] : '部分入口受限', 'warn', 'attention']
  }
  const ids = pathNodes(template)
  const exits = template.policy?.exits || []
  if (ids.some(id => getNode(id).diverged)) return ['版本分歧', 'warn', 'attention']
  if (ids.some(id => getNode(id).error)) return ['有异常', 'bad', 'attention']
  if (ids.some(id => !getNode(id).enrolled)) return ['待接入', 'muted', 'attention']
  if (ids.some(id => !getNode(id).online)) return ['节点离线', 'warn', 'attention']
  const byProtocol = ui.state?.flow_protocol_issues
  if (byProtocol) {
    const found = new Set()
    for (const r of routes || currentRoutes(service.id)) {
      for (const p of [r, ...(r.relay_paths || [])]) {
        const ids = [
          ...(p.listener_ids || []),
          ...(p.exits || []).flatMap(b => [b.listener_id, ...(b.listener_ids || [])]),
        ]
        for (const id of ids)
          for (const proto of ['tcp', 'udp']) if (byProtocol[id]?.[proto]) found.add(proto)
      }
    }
    if (found.size)
      return [
        found.size > 1 ? 'TCP 与 UDP 异常' : found.has('tcp') ? 'TCP 异常' : 'UDP 异常',
        'warn',
        'attention',
      ]
  }
  const issues = ui.state?.flow_issues
  if (issues) {
    const affected = (routes || currentRoutes(service.id))
      .flatMap(r => r.listener_ids || [])
      .map(id => issues[id])
      .find(Boolean)
    if (affected)
      return [
        affected === 'oneway' ? '持续无回传' : affected === 'acl' ? '来源未放行' : '转发异常',
        'warn',
        'attention',
      ]
  }
  if (exits.length) {
    // Management reachability is independent from any particular user session.
    const managed = exits.filter(id => !id.startsWith('@'))
    if (managed.length !== exits.length) {
      const active = routes || currentRoutes(service.id)
      if (active.some(r => r.exits?.some(b => b.expires_at > 0 && b.expires_at * 1000 <= Date.now())))
        return ['商家端口已到期', 'warn', 'attention']
    }
    const issues = managed.map(getNode).filter(n => !n.online || !n.enrolled || n.error || n.diverged)
    const offline = issues.filter(n => !n.online || !n.enrolled)
    if (offline.length === exits.length) return ['出口离线', 'bad', 'attention']
    if (issues.length === exits.length) return ['出口异常', 'bad', 'attention']
    if (issues.length)
      return [offline.length === issues.length ? '部分出口离线' : '部分出口异常', 'warn', 'attention']
  }
  if (changing && [...ids, ...exits].some(id => changing.includes(id))) return ['变更中', 'warn', 'changing']
  const pause = pauseSummary(service)
  if (pause) return [pause, 'warn', 'attention']
  if (template.policy?.strategy === 'reverse') {
    const report = exitReport(service, getNode(ids[0]), (routes || currentRoutes(service.id))[0])
    if (!report?.connected) return [report ? '等待回连' : '等待上报', 'warn', 'attention']
  }
  return ['已启用', 'ok', 'enabled']
}
export function routeStatus(service) {
  return status(...routeHealth(service))
}

export const isoDay = date => new Date(date).toISOString().slice(0, 10)
export function usageSum(values) {
  const rx = values.reduce((n, v) => n + v.rx, 0),
    tx = values.reduce((n, v) => n + v.tx, 0)
  return {rx, tx, total: rx + tx, missing: values.some(v => v.incomplete), count: values.length}
}
export function monthlyEntry(id) {
  const month = isoDay(Date.now()).slice(0, 7)
  return usageSum(
    ui.state.usage.filter(v => v.service_id === id && v.role === 'entry' && v.day.startsWith(month)),
  )
}

export function limitText(item) {
  if (!item?.up_mbps && !item?.down_mbps) return '不限速'
  return ['上行', '下行']
    .map((label, i) => {
      const value = [item.up_mbps, item.down_mbps][i]
      return label + (value ? ' ' + value + ' Mbit/s' : '不限')
    })
    .join('，')
}
export function serviceUsage(item, value = monthlyEntry(item.id)) {
  if (!value.count) return '—'
  return (
    <span className={(item.warn_bytes && value.total >= item.warn_bytes ? 'warn' : '') ?? ''}>
      {value.missing ? '≥ ' : ''}
      {size(value.total)}
    </span>
  )
}
export function rate(value) {
  const mbps = (value * 8) / 1e6
  return mbps && mbps < 0.01 ? '< 0.01 Mbit/s' : Number(mbps.toFixed(2)) + ' Mbit/s'
}
export function speed(n) {
  return n.online ? (
    <span className="speed">
      <span>
        {icon('down')}
        {rate(n.rx_rate || 0)}
      </span>
      <span>
        {icon('up')}
        {rate(n.tx_rate || 0)}
      </span>
    </span>
  ) : (
    '—'
  )
}
export const lastSeen = n => (n.last_seen ? stamp(n.last_seen) : '尚未上报')

// A cursor lives only as long as the successfully rendered state. Capturing
// the base before fetch also isolates overlapping refreshes and tab changes.
const stateCursors = new WeakMap()
export async function loadState(background = false) {
  const base = background ? ui.state : null
  const known = base && stateCursors.get(base)
  const empty =
    base &&
    !base.catalog?.nodes?.length &&
    !base.nodes?.length &&
    !base.usage?.length &&
    base.history?.length <= 1
  const opt = known ? 'pulse-v1 ' + known : empty ? '' : 'pulse-v1'
  const next = await request('/state', undefined, 'GET', opt)
  const sync = next.refresh
  if (!sync) return normalize(next) // Older controller, staff or full API response.
  delete next.refresh
  if (sync.mode !== 'full') {
    if (
      !known ||
      !sync.token ||
      base.revision !== next.revision ||
      next.staff ||
      known.split('.')[0] !== sync.token.split('.')[0] ||
      !['unchanged', 'today'].includes(sync.mode) ||
      (sync.mode === 'unchanged' && known !== sync.token) ||
      (sync.mode === 'today' && (!sync.day || (next.usage || []).some(v => v.day !== sync.day)))
    ) {
      // A stale intermediary or a changed account cannot produce a partial view.
      return normalize(await request('/state'))
    }
    next.catalog = base.catalog
    next.plan = base.plan
    next.history = base.history
    next.usage =
      sync.mode === 'unchanged'
        ? base.usage
        : [...(next.usage || []), ...base.usage.filter(row => row.day !== sync.day)]
  }
  const state = normalize(next)
  if (sync.token) stateCursors.set(state, sync.token)
  return state
}

export async function request(
  path,
  payload,
  method = payload === undefined ? 'GET' : 'POST',
  opt = '',
  retried = false,
) {
  const abort = new AbortController()
  const signal = opt?.signal
  const cancel = () => abort.abort()
  if (signal?.aborted) cancel()
  else signal?.addEventListener('abort', cancel, {once: true})
  const timeout = setTimeout(
    () => abort.abort(),
    path === '/database/review'
      ? 300000
      : path === '/ssh-installs/preview' || path.startsWith('/maintenance/preflight/')
        ? 100000
        : path === '/apps/native'
          ? 55000
          : 30000,
  )
  let result, data
  try {
    result = await fetch('/api/v2' + path, {
      method,
      cache: 'no-store',
      signal: abort.signal,
      credentials: 'same-origin',
      redirect: 'error',
      headers: {
        'Content-Type': 'application/json',
        Accept: 'application/json',
        'X-HopAxis-Approval': 'session',
        ...(ui.supportTab && path.startsWith('/portal/') ? {'X-HopAxis-Support': ui.supportTab} : {}),
        ...(opt && path === '/state' ? {'X-HopAxis-State': opt} : {}),
      },
      body: payload === undefined ? undefined : JSON.stringify(payload),
    })
    if (path === '/state' || path === '/logout') {
      const portal = result.headers?.get?.('X-HopAxis-Portal')
      if (portal === 'enabled' || portal === 'disabled') ui.portal = portal === 'enabled'
    }
    data = result.status === 204 ? {} : await result.json()
    if (path === '/state' && result.ok) {
      ui.themePreferences = result.headers?.get?.('X-HopAxis-Appearance') || ''
      ui.releaseState = result.headers?.get?.('X-HopAxis-Release') || ''
      ui.hasPanelSetup = result.headers?.get?.('X-HopAxis-Setup') === 'v1'
      ui.requiresSetup = result.headers?.get?.('X-HopAxis-Setup-Required') === '1'
      const zone = result.headers?.get?.('X-HopAxis-Time-Zone')
      if (typeof document !== 'undefined') {
        if (zone) document.documentElement.dataset.panelZone = zone
        else delete document.documentElement.dataset.panelZone
      }
      ui.hasPluginPages = result.headers?.get?.('X-HopAxis-Plugin-Pages') === 'enabled'
    }
    if (
      result.ok &&
      method === 'GET' &&
      (path === '/portal/state' || path === '/pay' || path.startsWith('/pay?'))
    ) {
      const supported = result.headers?.get?.('X-HopAxis-Appearance') === 'portal-v1'
      ui.themeCustomer =
        supported && !data.support
          ? (path === '/portal/state' ? data.accounts?.[0]?.id : data.account) || ''
          : ''
    }
  } catch {
    throw new Error(
      abort.signal.aborted
        ? '控制器响应超时。请刷新状态核对结果，再决定是否重试。'
        : '无法读取控制器响应。请检查网络、控制器地址和证书。',
    )
  } finally {
    clearTimeout(timeout)
    signal?.removeEventListener('abort', cancel)
  }
  if (!result.ok) {
    if (!retried && result.status === 428 && result.headers?.get?.('X-HopAxis-Verify') === 'required') {
      await verifyAdmin()
      return request(path, payload, method, opt, true)
    }
    const error = new Error(data.error || '操作失败，HTTP ' + result.status)
    error.status = result.status
    throw error
  }
  return data
}

export const pauses = {
  shared: '等待共享份额',
  quota: '额度已耗尽',
  expired: '已到期',
  storage: '额度存储异常',
}
const reportsByState = new WeakMap()
export function reports(item) {
  let records = reportsByState.get(ui.state)
  if (!records) {
    records = new Map()
    for (const node of ui.state.nodes)
      for (const entry of node.limits?.entries || []) {
        if (!records.has(entry.service_id)) records.set(entry.service_id, [])
        records.get(entry.service_id).push({node, entry})
      }
    reportsByState.set(ui.state, records)
  }
  return records.get(item.id) || []
}
export function pauseSummary(item) {
  if (!item.limits && !item.shared_quota && !item.grant_quota) return ''
  const rows = reports(item).filter(({node, entry}) => node.online && entry.paused)
  if (!rows.length) return ''
  return rows.length > 1 ? rows.length + ' 个入口受限' : pauses[rows[0].entry.paused] || '入口暂停'
}

// Keep the original editor mounted. Only a server challenge sent before any
// mutation can resume a request, and only the challenged request is retried.
export async function verifyAdmin() {
  const tr = (a, b) => (document.documentElement.lang === 'en' ? b : a)
  const {enabled} = await request('/admin/factor')
  if (document.querySelector('#verify-admin'))
    throw Error(tr('请先完成正在进行的验证', 'Finish the active verification first.'))
  const dialog = document.createElement('dialog')
  dialog.id = 'verify-admin'
  dialog.setAttribute('aria-labelledby', 'verify-title')
  document.body.appendChild(dialog)
  try {
    await new Promise((resolve, reject) => {
      let accepted = false
      const send = async event => {
        event.preventDefault()
        const form = event.currentTarget
        if (form.submitProof.disabled) return
        form.submitProof.disabled = true
        try {
          await request('/admin/verify', Object.fromEntries(new FormData(form)))
          accepted = true
          dialog.close()
        } catch (e) {
          form.reset()
          form.querySelector('[role=alert]').textContent = e.message
          form.elements.password.focus()
        } finally {
          form.submitProof.disabled = false
        }
      }
      mountRegion(
        dialog,
        <form onSubmit={send} className="sheet-form">
          <header className="sheet-head">
            <h2 id="verify-title">{tr('验证管理员身份', 'Verify administrator')}</h2>
          </header>
          <div className="sheet-body">
            <p>
              {tr(
                '验证后，当前浏览器会话在 10 分钟内执行高风险操作无需再次验证。',
                'Verification covers sensitive actions in this browser session for 10 minutes.',
              )}
            </p>
            <label>
              {tr('管理密码', 'Admin password')}
              <input name="password" type="password" required autoComplete="current-password" />
            </label>
            {enabled && (
              <label>
                {tr('动态码或恢复码', 'Authenticator or recovery code')}
                <input name="otp" required autoComplete="one-time-code" />
              </label>
            )}
            <small className="bad" role="alert" />
          </div>
          <footer className="sheet-foot">
            <button type="button" className="btn" onClick={() => dialog.close()}>
              {tr('取消', 'Cancel')}
            </button>
            <button name="submitProof" type="submit" className="btn primary">
              {tr('验证并继续', 'Verify and continue')}
            </button>
          </footer>
        </form>,
      )
      dialog.onclose = () => (accepted ? resolve() : reject(Error(tr('已取消验证', 'Verification canceled'))))
      dialog.showModal()
      dialog.querySelector('input').focus()
    })
  } finally {
    emptyRegion(dialog)
    dialog.remove()
  }
}
