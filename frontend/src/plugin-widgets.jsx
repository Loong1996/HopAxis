import {details, notice, size, status, stamp} from './ui.js'
import {ui, name, node, nodeStatus, jobStatus} from './state.js'
import {open} from './sheet.js'

// A manifest may select and order these native widgets, never execute code,
// supply markup, read individual records, provide URLs, or call the network.
const labels = {
  'nodes.health': '节点健康',
  'nodes.throughput': '网卡速率',
  'routes.ix': '中转引用',
  'routes.disabled': '停用线路',
  'traffic.entries': '入口流量',
  'jobs.recent': '最近变更',
}
export const widgetNames = p => (p.widgets || []).map(k => labels[k]).join('、')
const row = (label, value) => (
  <div className="record between">
    <strong translate="no">{label}</strong>
    <div>{value}</div>
  </div>
)
function render(key, s) {
  switch (key) {
    case 'nodes.health': {
      const issues = s.nodes.filter(n => !n.online || n.error || n.diverged || n.meter_error)
      return (
        <>
          {' '}
          {details([
            ['已连接', s.nodes.filter(n => n.online).length + ' / ' + s.nodes.length],
            ['需关注', issues.length],
          ])}
          {issues
            .slice(0, 10)
            .map(n =>
              row(
                name('nodes', n.id),
                n.diverged || n.meter_error ? status('需关注', 'warn') : nodeStatus(n),
              ),
            )}
        </>
      )
    }
    case 'nodes.throughput':
      return s.nodes
        .filter(n => n.online)
        .sort((a, b) => b.rx_rate + b.tx_rate - (a.rx_rate + a.tx_rate))
        .slice(0, 10)
        .map(n => row(name('nodes', n.id), '↑ ' + size(n.tx_rate) + '/s　↓ ' + size(n.rx_rate) + '/s'))
    case 'routes.ix': {
      const lookup = new Map(s.plan.listeners.filter(l => l.role === 'transit').map(l => [l.id, l.node_id]))
      const counts = new Map()
      for (const route of s.plan.routes) {
        for (const branch of [route, ...(route.relay_paths || [])]) {
          for (const id of [
            ...(branch.listener_ids || []),
            ...(branch.exits || []).map(b => b.listener_id),
          ]) {
            const target = lookup.get(id)
            if (!target) continue
            if (!counts.has(target)) counts.set(target, new Set())
            counts.get(target).add(route.service_id)
          }
        }
      }
      return [...counts]
        .sort((a, b) => b[1].size - a[1].size)
        .slice(0, 10)
        .map(([id, refs]) =>
          row(
            name('nodes', id),
            <>
              {' '}
              {refs.size} <span data-i18n="">条线路</span>
              {'　'}
              {nodeStatus(node(id))}
            </>,
          ),
        )
    }
    case 'routes.disabled':
      return s.catalog.services
        .filter(r => r.disabled)
        .slice(0, 10)
        .map(r => row(r.name || r.id, status('已停用', 'muted')))
    case 'traffic.entries': {
      const totals = new Map(),
        today = new Date().toISOString().slice(0, 10)
      for (const r of s.usage)
        if (r.role === 'entry' && r.day === today) {
          const v = totals.get(r.service_id) || {total: 0}
          v.total += r.rx + r.tx
          v.gap = v.gap || r.incomplete
          totals.set(r.service_id, v)
        }
      return [...totals]
        .sort((a, b) => b[1].total - a[1].total)
        .slice(0, 10)
        .map(([id, v]) =>
          row(
            name('services', id),
            <>
              {' '}
              {size(v.total)} {v.gap && status('计量不完整', 'warn')}
            </>,
          ),
        )
    }
    case 'jobs.recent':
      return s.jobs.slice(0, 8).map(j => row('#' + j.revision + ' · ' + stamp(j.created_at), jobStatus(j)))
  }
}
export function showWidgets(plugin) {
  if (!plugin?.enabled || plugin.installed?.blocked || !plugin.installed?.widgets?.length)
    throw new Error('请先启用插件')
  const p = plugin.installed
  open({
    title: p.name,
    wide: true,
    body: (
      <>
        {' '}
        <p translate="no">
          {p.source}
          {' · v'}
          {p.version}
        </p>
        {renderWidgets(p.widgets)}
      </>
    ),
  })
}
export function renderWidgets(keys) {
  return (
    <>
      {' '}
      {notice('使用当前控制器快照。流量仅统计 UTC 当天的入口用量，每项最多显示前十条。')}
      {keys.map((k, index) => {
        const content = render(k, ui.state)
        return (
          <section key={index} className="block">
            <h3 data-i18n="">{labels[k]}</h3>
            {content?.length === 0 ? <p data-i18n="">暂无记录</p> : content}
          </section>
        )
      })}
    </>
  )
}
