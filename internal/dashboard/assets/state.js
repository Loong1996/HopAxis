import { html, stamp, status, size, icon } from './ui.js'

export const ui = {
  page: 'routes', current: '', resource: 'nodes', traffic: 'host',
  period: 'month', activity: 'nodes', search: '', nodeFilter: '', serviceFilter: '',
  state: null, busy: false, editing: false, theme: 'system', updated: 0,
}

export const labels = { nodes: '节点', mappings: '商家映射', templates: '线路模板', services: '线路' }
export const drivers = { native: '内置转发', realm: 'Realm', gost: 'GOST', nftables: 'nftables' }
export const protocols = { both: 'TCP + UDP', tcp: 'TCP', udp: 'UDP' }
export const activeJob = () => ui.state.jobs.find(j => ['pending', 'rolling_back'].includes(j.status))
export const catalog = () => ui.state.catalog
export const find = (kind, id) => catalog()[kind].find(item => item.id === id)
export const name = (kind, id) => find(kind, id)?.name || id
export const node = id => ui.state.nodes.find(n => n.id === id) || {}
export const driverName = key => drivers[key] || key
export const protocolName = key => protocols[key] || key
export const currentRoutes = id => ui.state.plan.routes.filter(r => r.service_id === id)

export function normalize(data) {
  for (const key of ['history','nodes','jobs','keys','usage']) data[key] ??= []
  for (const key in labels) data.catalog[key] ??= []
  data.plan = normalizePlan(data.plan)
  data.jobs.sort((a,b) => +new Date(b.created_at) - +new Date(a.created_at))
  data.history.sort((a,b) => b.revision - a.revision)
  return data
}

export function normalizePlan(plan) {
  return { listeners: plan?.listeners || [], routes: plan?.routes || [],
    changes: plan?.changes || [], order: plan?.order || [] }
}

export function nodeStatus(n) {
  if (!n.enrolled) return status('待接入','muted')
  if (!n.online) return status('离线','warn')
  if (n.error) return status('异常','bad')
  return status('在线','ok')
}
export function jobStatus(job) {
  const values = { pending: ['下发中','warn'], rolling_back: ['回退中','warn'], failed: ['失败','bad'], succeeded: ['已完成','ok'] }
  return status(...(values[job.status] ?? [job.status, 'muted']))
}
export function routeStatus(service) {
  if (service.disabled) return status('已停用','muted')
  const template = find('templates', service.template_id)
  if (!template?.paths?.length) return status('缺少路径', 'bad')
  const ids = template.paths.flatMap(path => [path.entry, ...path.hops || []])
  if (ids.some(id => node(id).error)) return status('有异常', 'bad')
  if (ids.some(id => !node(id).enrolled)) return status('待接入', 'muted')
  if (ids.some(id => !node(id).online)) return status('节点离线','warn')
  if (ids.some(id => activeJob()?.nodes?.includes(id))) return status('变更中', 'warn')
  return status('已启用', 'ok')
}

export const isoDay = date => new Date(date).toISOString().slice(0,10)
export function usageSum(values) {
  const rx = values.reduce((n, v) => n + v.rx, 0), tx = values.reduce((n, v) => n + v.tx, 0)
  return { rx, tx, total: rx + tx, missing: values.some(v => v.incomplete), count: values.length }
}
export function monthlyEntry(id) {
  const month = isoDay(Date.now()).slice(0, 7)
  return usageSum(ui.state.usage.filter(v => v.service_id === id && v.role === 'entry' && v.day.startsWith(month)))
}

export function limitText(item) {
  if (!item?.up_mbps && !item?.down_mbps) return '不限速'
  return ['上行','下行'].map((label, i) => {
    const value = [item.up_mbps, item.down_mbps][i]
    return label + (value ? ' ' + value + ' Mbit/s' : '不限')
  }).join('，')
}
export function serviceUsage(item) {
  const value = monthlyEntry(item.id)
  if (!value.count) return '—'
  return html`<span class="${item.warn_bytes && value.total >= item.warn_bytes ? 'warn' : ''}">${value.missing ? '≥ ' : ''}${size(value.total)}</span>`
}
export function rate(value) {
  const mbps = value * 8 / 1e6
  return mbps && mbps < .01 ? '< 0.01 Mbit/s' : Number(mbps.toFixed(2)) + ' Mbit/s'
}
export function speed(n) {
  return n.online ? html`<span class="speed"><span>${icon('down')}${rate(n.rx_rate || 0)}</span><span>${icon('up')}${rate(n.tx_rate || 0)}</span></span>` : '—'
}
export const lastSeen = n => n.last_seen ? stamp(n.last_seen) : '尚未上报'

export async function request(path, payload, method = payload === undefined ? 'GET' : 'POST') {
  const abort = new AbortController()
  const timeout = setTimeout(() => abort.abort(), 30000)
  let result, data
  try {
    result = await fetch('/api/v2' + path, {
      method, cache: 'no-store', signal: abort.signal, credentials: 'same-origin', redirect: 'error',
      headers: { 'Content-Type': 'application/json', Accept: 'application/json' },
      body: payload === undefined ? undefined : JSON.stringify(payload),
    })
    data = result.status === 204 ? {} : await result.json()
  } catch {
    throw new Error(abort.signal.aborted
      ? '控制器响应超时。请刷新状态核对结果，再决定是否重试。'
      : '无法读取控制器响应。请检查网络、控制器地址和证书。')
  } finally { clearTimeout(timeout) }
  if (!result.ok) {
    const error = new Error(data.error || '操作失败，HTTP ' + result.status)
    error.status = result.status
    throw error
  }
  return data
}
