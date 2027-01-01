import {mountRegion} from './react-root.js'
import {$, $$, icon, status, notice, button} from './ui.js'
import {ui, name, request, protocolName} from './state.js'
import {t} from './i18n.js'
import {paint} from './live-dom.js'

const reasons = {
  fixed: '指定出站源',
  literal: '上游 IP',
  dns: '域名解析',
  tcp: 'TCP 实测',
  udp: 'UDP 实测',
  observed: '下一跳实测',
  private: '专网来源',
  entry: '入口策略',
  policy: '监听策略',
}
const labels = {
  applied: ['已生效', 'ok'],
  pending: ['等待确认', 'warn'],
  offline: ['离线 · 上次配置', 'muted'],
  outbound: ['主动回连', 'muted'],
}
const roles = {entry: '入口', transit: '中转', reverse: '回连承载'}
const text = s => <span data-i18n-skip="">{s}</span>
const group = id => ui.state.catalog.access_groups?.find(x => x.id === id)
function rules(id) {
  const g = group(id)
  if (!g) return <small>{t('未找到规则组')}</small>
  return (
    <details className="acl-rules">
      <summary>
        {t('规则组')}
        {' · '}
        {text(g.name)}
      </summary>
      {(g.rules || []).map((r, i) => (
        <div key={i}>
          {i + 1}
          {'. '}
          {t(r.action === 'allow' ? '允许' : '拒绝')}
          {' · '}
          {text(
            [
              ...(r.sources || []),
              ...(r.regions || []),
              ...(r.operators || []),
              ...(r.asns || []).map(x => 'AS' + x),
            ].join(' · ') || t('全部来源'),
          )}
        </div>
      ))}
      <small>{t(g.default === 'allow' ? '未匹配时允许' : '未匹配时拒绝')}</small>
    </details>
  )
}

function origins(p, compact) {
  if (p.state === 'outbound') return <small>{t('出口主动连接入口，请看入口回连承载。')}</small>
  if (p.group) return rules(p.group)
  const items = p.allow || []
  const row = ip => (
    <div className="acl-addr">
      <code data-i18n-skip="">{ip}</code>
      <small>{(p.reasons?.[ip] || []).map(k => t(reasons[k] || '监听策略')).join(' · ')}</small>
    </div>
  )
  if (!items.length) return <small>{t('未列出静态来源')}</small>
  const limit = compact ? 3 : 8
  return (
    <>
      {' '}
      {items.slice(0, limit).map(row)}
      {items.length > limit && (
        <details>
          <summary>
            {t('其余来源')}
            {' · '}
            {items.length - limit}
          </summary>
          {items.slice(limit).map(row)}
        </details>
      )}
    </>
  )
}
function portCard(p, compact, names) {
  return (
    <section className="acl-port" data-row-key={p.id ?? ''}>
      <div className="acl-heading">
        <b>
          {t(roles[p.role] || '监听')}
          {' · '}
          {protocolName(p.protocol)}
          {' / '}
          {p.port}
        </b>
        {status(t(labels[p.state][0]), labels[p.state][1])}
      </div>
      {p.upstream?.length > 0 && (
        <small>
          {t('上一跳')}
          {' · '}
          {text(p.upstream.map(x => name('nodes', x)).join('、'))}
        </small>
      )}
      {origins(p, compact)}
      {!compact && p.services?.length > 0 && (
        <details>
          <summary>
            {t('关联线路')}
            {' · '}
            {p.services.length}
          </summary>
          <div className="related">
            {p.services.map(id => button('show-line', names.get(id) || id, 'route', 'plain', id))}
          </div>
        </details>
      )}
    </section>
  )
}

export function inboundDetails() {
  if (ui.state.staff) return ''
  return (
    <details className="fold acl-inbound" data-inbound="">
      <summary>{t('入站访问控制')}</summary>
      <div className="acl-toolbar">
        <label className="search">
          {icon('search')}
          <input
            type="search"
            aria-label={t('搜索端口或来源') ?? ''}
            placeholder={t('搜索端口或来源') ?? ''}
          />
        </label>
        <button type="button" className="btn small" data-reload="">
          {t('刷新数据')}
        </button>
      </div>
      <div data-port-list=""></div>
    </details>
  )
}
async function read(kind, id, revision) {
  const data = await request('/inbound-access?' + new URLSearchParams({[kind]: id, revision}))
  if (data.revision !== revision || ui.state?.revision !== revision || ui.state.staff)
    throw new Error(t('配置已变化，请刷新后重试。'))
  return data.ports
}
function fail(e) {
  if (e.status === 401) window.dispatchEvent(new Event('session-expired'))
  return notice(e.message, 'warn')
}
export function bindInbound(id) {
  const host = $('#sheet [data-inbound]')
  if (!host || ui.state.staff) return
  const box = $('[data-port-list]', host),
    filter = $('input', host),
    reload = $('[data-reload]', host)
  const revision = ui.state.revision,
    names = new Map(ui.state.catalog.services.map(s => [s.id, s.name || s.target]))
  let ports = [],
    limit = 30
  function draw() {
    const q = filter.value.toLowerCase().trim()
    const rows = q
      ? ports.filter(p =>
          [
            p.port,
            p.protocol,
            group(p.group)?.name,
            ...(p.allow || []),
            ...(p.upstream || []).map(x => name('nodes', x)),
            ...(p.services || []).map(x => names.get(x)),
          ].some(x =>
            String(x || '')
              .toLowerCase()
              .includes(q),
          ),
        )
      : ports
    paint(
      box,
      <>
        {' '}
        <div className="acl-total">
          {t('匹配监听')}
          {' · '}
          {rows.length}
          {' / '}
          {ports.length}
        </div>
        {rows.slice(0, limit).map(p => portCard(p, false, names))}
        {rows.length > limit && (
          <button type="button" className="btn plain small" data-more="">
            {t('加载更多')}
          </button>
        )}
      </>,
    )
  }
  async function load() {
    if (!host.open || reload.disabled) return
    reload.disabled = true
    try {
      const items = await read('node', id, revision)
      if (!host.isConnected) return
      ports = items.sort((a, b) => a.port - b.port || a.protocol.localeCompare(b.protocol))
      draw()
    } catch (e) {
      ports = []
      if (host.isConnected) mountRegion(box, fail(e))
    } finally {
      reload.disabled = false
    }
  }
  filter.oninput = () => {
    limit = 30
    draw()
  }
  box.onclick = e => {
    if (e.target.closest('[data-more]')) {
      limit += 30
      draw()
    }
  }
  host.ontoggle = load
  reload.onclick = load
}

export function allowSwitch() {
  if (ui.state.staff) return ''
  return (
    <div className="acl-toolbar">
      <button
        type="button"
        className="btn small"
        data-do="map-access"
        aria-pressed={String(!!ui.mapAccess) ?? ''}
      >
        {icon('lock')}
        {t(ui.mapAccess ? '收起白名单' : '显示白名单')}
      </button>
      {ui.mapAccess && <small>{t('按节点监听显示，外部落地由对方管理。')}</small>}
    </div>
  )
}
export function stationAccess(item, card) {
  if (!ui.mapAccess || ui.state.staff || item.role === 'pass') return card
  const managed = item.kind === 'nodes' && item.id
  return (
    <div className="acl-station">
      {card}
      {managed ? (
        <div
          className="acl-slot"
          data-ports={JSON.stringify([...item.listeners]) ?? ''}
          data-node={item.id ?? ''}
        >
          <small>{t('正在核对监听回执…')}</small>
        </div>
      ) : (
        <small className="acl-external">{t(item.role === 'target' ? '外部落地' : '外部映射')}</small>
      )}
    </div>
  )
}
export async function showMapAccess(map) {
  if (!map.dataset.service || !ui.mapAccess || ui.state.staff) return
  const slots = $$('[data-ports]', map)
  if (!slots.length) return
  const generation = Symbol()
  map.inboundTurn = generation
  const current = () => map.isConnected && map.inboundTurn === generation && ui.mapAccess && !ui.state?.staff
  try {
    const rows = await read('service', map.dataset.service, ui.state.revision)
    if (!current()) return
    const byID = new Map(rows.map(r => [r.id, r]))
    for (const slot of slots) {
      const ports = JSON.parse(slot.dataset.ports)
        .map(id => byID.get(id))
        .filter(p => p && p.node === slot.dataset.node)
      paint(slot, ports.length ? ports.map(p => portCard(p, true)) : <small>{t('监听尚未确认')}</small>)
    }
  } catch (e) {
    if (current()) for (const slot of slots) mountRegion(slot, fail(e))
  }
}
