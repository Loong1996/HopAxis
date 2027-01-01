import {mountRegion} from './react-root.js'
import {$, title, button, notice, check, select, details, status, size, stamp} from './ui.js'
import {ui, request, name, usageSum} from './state.js'
import {open, close, notify} from './sheet.js'
import {english} from './i18n-en.js'
import {t} from './console-preferences.js'
import {editOffline, queueTag, queueDetails} from './continuity.js'
import {trafficLabels} from './management-traffic-en.js'

Object.assign(english, trafficLabels)
const path = '/management-traffic'
const modes = {
  adaptive: '自适应',
  realtime: '实时',
  balanced: '均衡',
  save: '省流',
  custom: '自定义',
  legacy: '旧协议',
}
const fields = [
  ['heartbeat', '默认心跳', 2, 10],
  ['idle', '空闲心跳', 2, 10],
  ['idle_after', '转为空闲前等待', 15, 600],
  ['reconcile', '完整核对', 30, 300],
  ['inventory', '静态刷新', 60, 600],
  ['resources', '资源指标', 2, 60],
  ['meter', '活跃计量', 5, 60],
  ['usage', '普通用量', 5, 60],
  ['idle_usage', '空闲网卡', 5, 300],
]
const reasons = {
  policy: '策略指定轮询',
  closed: '连接中断',
  timeout: '连接超时或代理缓冲',
  unsupported: '当前服务不支持事件流',
  frame: '事件格式无效',
  connect: '连接失败',
  origin: '连接失败',
}
const pair = x => (x ? size(x.rx) + ' / ' + size(x.tx) : '—')
const amount = x => (x?.wire ? x.wire.rx + x.wire.tx : 0)
const policyName = p => t(modes[p?.mode] || '状态待确认')
const interval = n => (Number.isFinite(n) ? n + ' ' + t('秒') : '—')
const alias = id => <strong data-i18n-skip="">{name('nodes', id)}</strong>
const msg = label => <span data-i18n="">{label}</span>
let page = 0,
  sequence = 0,
  filter = '',
  data
const selected = new Set()
const pageSize = 25

function transport(row) {
  if (!row.enrolled) return status(t('待接入'), 'muted')
  if (!row.online) return status(t('离线'), 'warn')
  if (row.mode === 'legacy') return status(t('旧协议'), 'muted')
  if (row.policy.poll_only) return status(t('策略指定轮询'), 'muted')
  if (row.stream && row.traffic?.stream === 'sse') return status(t('SSE 已连接'), 'ok')
  if (row.traffic?.stream === 'connecting') return status(t('正在连接事件流'), 'muted')
  return status(t('轮询降级'), 'warn')
}
function scope() {
  return (
    <details className="fold">
      <summary>{msg('流量口径')}</summary>
      <p>
        {msg(
          '这是应用请求和 SSE 事件的合计。TLS 字节包含握手与重试。网卡另含 TCP/IP 开销及其他业务，不与管理字节相加。',
        )}
      </p>
      <p>{msg('仅统计本节点到管理端点的一段。中继的下一段另计，控制器出站与节点接收属于同一段。')}</p>
      <p>{msg('月估算按本月已观测秒数折算 30 天，1 GB 为十亿字节。')}</p>
    </details>
  )
}
function readout(row) {
  const sample = row.traffic,
    totals = sample?.month
  const total = totals?.batches || 0
  const day = sample?.day || new Date().toISOString().slice(0, 10)
  const host = usageSum(
    (ui.state?.usage || []).filter(x => x.node_id === row.id && x.role === 'host' && x.day === day),
  )
  return (
    <>
      {' '}
      <div className="between">
        <h3>{msg('节点管理连接')}</h3>
        {transport(row)}
      </div>
      {!row.capable && notice(t('等待节点升级'))}
      {row.stale && sample && status(t('报告过期'), 'warn')}
      {row.live && status(t('监控提频中'), 'ok')}
      {!sample && msg('尚无通信样本')}
      {details([
        [t('期望策略'), policyName(row.policy)],
        [t('生效策略'), row.mode === 'legacy' ? t('旧协议') : policyName(sample)],
        [t('实际心跳周期'), interval(sample?.interval)],
        [t('管理协议'), row.stream_protocol || sample?.protocol || '—'],
        [t('CPU 型号'), row.cpu_model || '—'],
        [
          t('整机当日网卡收 / 发'),
          host.count ? pair(host) + (host.missing ? ' · ' + t('采样缺口') : '') : '—',
        ],
        ...Object.entries(sample?.relays || {}).map(([id, x]) => [t('前置到控制器') + ' · ' + id, pair(x)]),
        [t('本日 TLS 收 / 发'), pair(sample?.today?.wire)],
        [t('本月 TLS 收 / 发'), pair(totals?.wire)],
        [t('本月应用收 / 发'), pair(totals?.application)],
        [t('预计 30 天'), row.projected_gb ? row.projected_gb.toFixed(3) + ' GB' : '—'],
        [t('请求数'), totals?.requests],
        [t('本月上报批次'), total],
        [t('平均批次大小'), total ? size(totals.meter_bytes / total) : '—'],
        [t('保活和通知'), size(totals?.sse_bytes)],
        [t('事件流重连'), totals?.reconnects],
        [t('管理请求重试'), totals?.retries],
        [t('最近重连耗时'), sample?.reconnect_ms ? sample.reconnect_ms + ' ms' : '—'],
        [t('回退原因'), reasons[sample?.reason] ? t(reasons[sample.reason]) : '—'],
        [t('采样时刻'), stamp(sample?.at * 1000)],
      ])}
      <small>{msg('业务可达性需另做链路测试。')}</small>
      {queueDetails(row)}
    </>
  )
}
function receipts(row) {
  const rows = (row.delivery || []).slice(-8).reverse()
  return (
    <>
      {' '}
      <h3>{msg('配置回执')}</h3>
      {rows.length ? (
        <>
          {' '}
          <small>{msg('通知 / 拉取 / 生效 / 确认')}</small>
          {rows.map((x, index) => (
            <div key={index} className="between mt-trace">
              <strong>#{x.revision}</strong>
              <span>
                {[x.notified_ms, x.fetched_ms, x.applied_ms, x.ack_ms]
                  .map(v => (v ? String(v - x.ready_ms) : '—'))
                  .join(' / ')}
                {' ms'}
              </span>
            </div>
          ))}
          <small>{msg('回执各阶段显示自可下发时起的累计毫秒数，跨机计时需要同步时钟。')}</small>
        </>
      ) : (
        msg('暂未观测到完整回执。')
      )}
    </>
  )
}
async function showNode(id) {
  const row = await request(path + '?node=' + encodeURIComponent(id))
  if (!$('#management-traffic')) return
  open({
    title: t('通信明细'),
    body: (
      <section className="mt-details">
        {alias(id)}
        <div data-live-node={id ?? ''} data-traffic-card="">
          {readout(row)}
        </div>
        {receipts(row)}
        {scope()}
      </section>
    ),
    secondary: button('traffic-override', t('单独设置'), 'settings', '', id),
  })
  startNodeUsage()
}
function toolbar() {
  return (
    <>
      {' '}
      <div className="between mt-commands">
        <label className="field">
          <span>{msg('筛选节点')}</span>
          <input type="search" id="mt-filter" defaultValue={filter ?? ''} />
        </label>
        <div className="actions">
          {button('traffic-override', t('批量应用'), 'settings', 'small')}
          {button('traffic-reset', t('恢复默认'), 'refresh', 'small')}
          {button('traffic-offline', t('失联保护'), 'settings', 'small')}
        </div>
      </div>
      <div className="between">
        <label className="check">
          <input type="checkbox" id="mt-all" />
          <span>{msg('选择当前页')}</span>
        </label>
        <small>
          {msg('已选择节点')} <strong id="mt-count">{selected.size}</strong>
        </small>
      </div>
      <div id="mt-list"></div>
    </>
  )
}
function rowContent(v) {
  const m = v.traffic?.month
  return (
    <article className="mt-node">
      <label className="check">
        <input
          type="checkbox"
          defaultValue={v.id ?? ''}
          data-mt-node=""
          defaultChecked={!!selected.has(v.id)}
        />
        <span>
          {alias(v.id)}
          <small data-i18n-skip="">{v.id}</small>
        </span>
      </label>
      <div className="mt-cell">
        {transport(v)}
        <small>{v.stale ? t('报告过期') : interval(v.traffic?.interval)}</small>
      </div>
      <div className="mt-cell">
        <strong>{policyName(v.policy)}</strong>
        <small>{msg(v.override ? '已单独设置' : '跟随默认')}</small>
      </div>
      <div className="mt-cell">
        <strong>{m ? size(amount(m)) : '—'}</strong>
        <small>{msg('本月管理流量')}</small>
        {queueTag(v)}
      </div>
      <div className="actions">
        {button('traffic-info', t('查看通信明细'), 'pulse', 'small plain', v.id)}
        {button('traffic-override', t('单独设置'), 'settings', 'small', v.id)}
        {v.offline_capable && button('traffic-offline', t('失联保护'), 'settings', 'small', v.id)}
      </div>
    </article>
  )
}
function selection() {
  const all = $('#mt-all')
  if (!all) return
  const boxes = [...document.querySelectorAll('[data-mt-node]')]
  const count = boxes.filter(el => el.checked).length
  all.disabled = !boxes.length
  all.indeterminate = count > 0 && count < boxes.length
  all.checked = Boolean(count) && count === boxes.length
  $('#mt-count').textContent = selected.size
}
function drawRows() {
  const term = filter.trim().toLowerCase()
  const nodes = data.nodes.filter(
    v => !term || (v.id + ' ' + name('nodes', v.id)).toLowerCase().includes(term),
  )
  const pages = Math.max(1, Math.ceil(nodes.length / pageSize))
  page = Math.min(Math.max(0, page), pages - 1)
  mountRegion(
    $('#mt-list'),
    <>
      {' '}
      {nodes.length
        ? nodes.slice(page * pageSize, page * pageSize + pageSize).map(rowContent)
        : notice(t('暂无匹配节点'))}
      {pages > 1 && (
        <div className="between mt-pages">
          <span>
            {msg('当前页')} {page + 1}
            {' / '}
            {pages}
          </span>
          <div className="actions">
            {page > 0 && button('traffic-prev', t('上页'))}
            {page + 1 < pages && button('traffic-next', t('下页'))}
          </div>
        </div>
      )}
    </>,
  )
  selection()
}
function summary(item) {
  const f = data.nodes.filter(v => v.traffic?.month)
  const total = f.reduce((acc, v) => acc + amount(v.traffic.month), 0)
  const cards = [
    ['全局默认', policyName(item)],
    ['已连接事件流', data.nodes.filter(v => v.stream).length + ' / ' + data.nodes.length],
    ['本月管理流量', f.length ? size(total) : '—'],
    ['报告过期', f.filter(v => v.stale).length],
  ]
  return (
    <section className="surface block mt-summary">
      {cards.map(([k, v], index) => (
        <div key={index}>
          <small>{msg(k)}</small>
          <strong>{v}</strong>
        </div>
      ))}
    </section>
  )
}
async function refresh() {
  const root = $('#management-traffic')
  if (!root) return
  const turn = ++sequence
  const result = await request(path)
  if (!root.isConnected || turn !== sequence) return
  data = result
  const valid = new Set(data.nodes.map(x => x.id))
  for (const id of selected) if (!valid.has(id)) selected.delete(id)
  mountRegion(
    root,
    <>
      {' '}
      {summary(result.config.default)}
      <section className="surface block mt-body">
        <div className="between">
          <h2>{msg('按节点设置')}</h2>
          {button('traffic-refresh', t('刷新'), 'refresh', 'small plain')}
        </div>
        <small>
          {result.offline_after_seconds && (
            <>
              {' '}
              {msg('心跳超时判离线')}
              {' · '}
              {interval(result.offline_after_seconds)}
              {'　'}
            </>
          )}
          {msg('查看该列表不会开启实时采集。')}
        </small>
        {toolbar()}
        {scope()}
      </section>
    </>,
  )
  drawRows()
  $('#mt-filter').oninput = e => {
    filter = e.target.value
    page = 0
    drawRows()
  }
  root.onchange = e => {
    const el = e.target
    if (el.id === 'mt-all')
      for (const box of root.querySelectorAll('[data-mt-node]')) {
        box.checked = el.checked
        el.checked ? selected.add(box.value) : selected.delete(box.value)
      }
    else if (el.hasAttribute('data-mt-node')) el.checked ? selected.add(el.value) : selected.delete(el.value)
    selection()
  }
}
function edit(action, id) {
  if (!data) return
  const ids = action === 'default' ? [] : id ? [id] : [...selected]
  if (action !== 'default' && !ids.length) throw new Error(t('至少选择一个节点。'))
  const {config, presets} = data
  const old = ids.length === 1 ? config.nodes[ids[0]] || config.default : config.default
  const reset = action === 'reset'
  const choices = Object.entries(modes).map(([key, v]) => [key, t(v)])
  const body = (
    <div className="mt-editor">
      {action === 'default' ? (
        msg('全局设置不覆盖单独指定的节点。')
      ) : (
        <div>
          {msg('已选择节点')}
          {' · '}
          {ids.length}
          <div className="mt-aliases">{ids.map(alias)}</div>
        </div>
      )}
      {reset ? (
        <strong>
          {msg('全局默认')}
          {' · '}
          {policyName(config.default)}
        </strong>
      ) : (
        <>
          {' '}
          {select(t('节点通信策略'), 'trafficMode', choices, old.mode)}
          {check(t('关闭事件流，仅使用轮询'), 'pollOnly', old.poll_only)}
          <small>{msg('周期单位为秒。计费、限速、授权和回执优先。')}</small>
          <div className="mt-intervals">
            {fields.map(([key, label, min, max]) => (
              <label key={key} className="field">
                <span>{msg(label)}</span>
                <input
                  name={key}
                  type="number"
                  inputMode="numeric"
                  min={min}
                  max={max}
                  required
                  defaultValue={old[key] ?? ''}
                />
                <small>
                  {min}–{max} {msg('秒')}
                </small>
              </label>
            ))}
          </div>
        </>
      )}
      {notice(t('已确认的业务继续运行。新策略在下一次有效上报后生效。'))}
    </div>
  )
  open({
    title: t(reset ? '恢复默认' : action === 'default' ? '更改默认策略' : '按节点设置'),
    body,
    apply: t('确认应用'),
    confirm: async values => {
      const payload = {action, nodes: ids, revision: config.revision}
      if (!reset) {
        const mode = values.get('trafficMode')
        payload.policy = {mode, poll_only: values.has('pollOnly')}
        if (mode === 'custom') for (const [key] of fields) payload.policy[key] = Number(values.get(key))
      }
      await request(path, payload)
      selected.clear()
      close()
      notify(t('已保存通信策略。'))
      await refresh()
    },
  })
  if (reset) return
  const mode = $('[name=trafficMode]')
  const update = () => {
    const preset = presets[mode.value]
    const poll = $('[name=pollOnly]')
    if (mode.value === 'legacy') poll.checked = true
    else if (poll.disabled) poll.checked = false
    poll.disabled = mode.value === 'legacy'
    for (const [key] of fields) {
      const el = $('.mt-editor [name="' + key + '"]')
      el.readOnly = Boolean(preset)
      if (preset) el.value = preset[key]
    }
  }
  mode.onchange = update
  update()
}

export default {
  id: 'management-traffic',
  label: '管理通信',
  group: '节点运维',
  icon: 'pulse',
  view: () => (
    <>
      {' '}
      {title(
        t('管理通信'),
        t('从节点上报的加密连接字节查看开销，按需调整同步频率。'),
        button('traffic-default', t('更改默认策略'), 'settings', 'primary'),
      )}
      <div id="management-traffic">
        <p role="status">{msg('读取通信数据…')}</p>
      </div>
    </>
  ),
  mount: refresh,
  actions: {
    'traffic-default': () => edit('default'),
    'traffic-override': id => edit('override', id),
    'traffic-reset': () => edit('reset'),
    'traffic-offline': id =>
      editOffline(data, id ? [id] : [...selected], () => {
        selected.clear()
        return refresh()
      }),
    'traffic-info': showNode,
    'traffic-refresh': refresh,
    'traffic-prev': () => {
      page--
      drawRows()
    },
    'traffic-next': () => {
      page++
      drawRows()
    },
  },
}

// One timer per document and authorization scope. A viewer renews only
// visible rows, never a background fleet or a previous account's selection.
const watchers = new Map()
function startVisible(scope) {
  if (watchers.has(scope)) {
    watchers.get(scope)()
    return
  }
  const services = scope === 'services'
  const selector = services ? '[data-live-service]' : '[data-live-node]'
  const key = services ? 'liveService' : 'liveNode'
  const waiting = new Map()
  let timer,
    active,
    generation = 0,
    previous = '',
    suspended = false
  function visible(el) {
    if (!el.isConnected || el.closest('[hidden],[inert],dialog:not([open])')) return false
    const dialog = document.querySelector('dialog[open]')
    if (dialog && !dialog.contains(el)) return false
    const rect = el.getBoundingClientRect()
    return (
      rect.width > 0 &&
      rect.height > 0 &&
      rect.bottom > 0 &&
      rect.top < innerHeight &&
      rect.right > 0 &&
      rect.left < innerWidth
    )
  }
  function groups() {
    const result = new Map()
    if (document.hidden || suspended) return result
    for (const el of document.querySelectorAll(selector)) {
      const id = el.dataset[key]
      if (!id || !visible(el)) continue
      if (!result.has(id)) {
        if (result.size === 32) continue
        result.set(id, [])
      }
      result.get(id).push(el)
    }
    return result
  }
  function update(el, v) {
    if (services) {
      const output = el.querySelector('[data-live-usage]')
      if (!output) return
      output.title = t('实时用量仅含当前入口实例，不参与计费。')
      output.textContent =
        v.state === 'live'
          ? t('实时读数') +
            ' · ↑ ' +
            size(v.rx) +
            ' ↓ ' +
            size(v.tx) +
            ' · ' +
            stamp(v.at) +
            (v.incomplete ? ' · ' + t('采样缺口') : '')
          : t(
              v.state === 'waiting'
                ? Date.now() - (waiting.get(v.service) || Date.now()) < 12000
                  ? '用量采样中'
                  : '暂未收到实时用量，将自动重试。'
                : '暂无实时计量',
            )
    } else {
      if (el.hasAttribute('data-traffic-card') && v.management) mountRegion(el, readout(v.management))
      el.dispatchEvent(new CustomEvent('management-live', {bubbles: true, detail: v}))
    }
  }
  function schedule(force = false) {
    const ids = JSON.stringify([...groups().keys()])
    if (!force && ids === previous) return
    previous = ids
    generation++
    active?.abort()
    clearTimeout(timer)
    if (ids !== '[]') timer = setTimeout(read, 40)
  }
  async function read() {
    const selected = groups()
    for (const id of waiting.keys()) if (!selected.has(id)) waiting.delete(id)
    if (!selected.size) {
      previous = '[]'
      return
    }
    const turn = ++generation
    active = new AbortController()
    let retry = 3000
    const ids = [...selected.keys()]
    try {
      const v = await request(services ? '/portal/service-live' : path + '/live', {[scope]: ids}, 'POST', {
        signal: active.signal,
      })
      if (turn !== generation || document.hidden) return
      const current = groups()
      if (services) {
        for (const row of v.services) {
          if (row.state !== 'waiting') waiting.delete(row.service)
          else if (!waiting.has(row.service)) waiting.set(row.service, Date.now())
        }
        if (
          v.services.every(
            row =>
              row.state === 'unavailable' ||
              (row.state === 'waiting' && Date.now() - waiting.get(row.service) >= 12000),
          )
        )
          retry = 6000
      }
      for (const row of v[scope]) {
        const id = services ? row.service : row.id
        for (const el of current.get(id) || []) if (selected.get(id)?.includes(el)) update(el, row)
      }
    } catch (error) {
      if (turn !== generation) return
      retry = [401, 403, 404].includes(error.status) ? 0 : 6000
      for (const items of selected.values())
        for (const el of items) {
          if (!el.isConnected) continue
          const out = services
            ? el.querySelector('[data-live-usage]')
            : el.hasAttribute('data-traffic-card') && el
          if (out) out.textContent = t(retry ? '读取通信状态失败，请重试。' : '已暂停实时订阅')
        }
    } finally {
      if (turn === generation && retry && !document.hidden) timer = setTimeout(read, retry)
    }
  }
  const touch = () => schedule()
  const reset = () => schedule(true)
  watchers.set(scope, reset)
  new MutationObserver(records => {
    for (const rec of records) {
      if (rec.type === 'attributes') {
        touch()
        return
      }
      for (const e of [...rec.addedNodes, ...rec.removedNodes]) {
        if (e.nodeType === 1 && (e.matches(selector) || e.querySelector(selector))) {
          reset()
          return
        }
      }
    }
  }).observe(document.body, {
    subtree: true,
    childList: true,
    attributes: true,
    attributeFilter: ['open', 'hidden', 'inert'],
  })
  let frame
  const scroll = () => {
    if (!frame)
      frame = requestAnimationFrame(() => {
        frame = 0
        touch()
      })
  }
  document.addEventListener('visibilitychange', reset)
  document.addEventListener('scroll', scroll, {capture: true, passive: true})
  window.addEventListener('resize', scroll, {passive: true})
  window.addEventListener('pagehide', () => {
    suspended = true
    reset()
  })
  window.addEventListener('pageshow', () => {
    suspended = false
    reset()
  })
  reset()
}
export const startServiceUsage = () => startVisible('services')
export const startNodeUsage = () => startVisible('nodes')
