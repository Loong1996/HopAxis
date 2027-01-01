import {mountRegion, textPart} from './react-root.js'
import {$, title, button, check, input, notice, empty, status, size, stamp} from './ui.js'
import {ui, request, catalog} from './state.js'
import {open, close, notify} from './sheet.js'
import {metricsActions} from './metrics-editor.js'
import {historyList} from './statusboard-common.js'

let selected = 'node'
let windowDays = 1
let page = 0
const titles = {node: '节点', service: '线路'}
function resources() {
  return [
    ...catalog().nodes.map(n => ({kind: 'node', id: n.id, label: n.name || n.id})),
    ...catalog().services.map(s => ({kind: 'service', id: s.id, label: s.name || s.id})),
  ]
}
function view() {
  return (
    <>
      {' '}
      {title(
        '状态看板',
        '汇总管理连接的在线样本。实际业务是否可用，请另行检测。',
        <div className="inline">
          {button('metrics-config', '公开主机监控', 'pulse')}
          {button('sb-config', '公开状态页', 'globe')}
        </div>,
      )}
      <div className="sb-root" id="sb-content">
        <p>正在获取在线率…</p>
      </div>
    </>
  )
}
function counters() {
  const {nodes, plan} = ui.state
  const entry = plan.listeners.filter(l => l.role === 'entry').length
  const transit = plan.listeners.filter(l => l.role === 'transit' && l.port > 0).length
  const refs = new Map()
  for (const route of plan.routes)
    for (const id of new Set([
      ...(route.listener_ids || []).slice(1),
      ...(route.exits || []).map(e => e.listener_id),
    ]))
      refs.set(id, (refs.get(id) || 0) + 1)
  return (
    <div className="sb-summary">
      {[
        ['节点在线', nodes.filter(n => n.online).length + ' / ' + nodes.length],
        ['入口监听', entry],
        ['中转监听', transit],
        ['共享中转', [...refs.values()].filter(v => v > 1).length],
      ].map(([k, v], index) => (
        <div key={index}>
          <small>{k}</small>
          <strong>{v}</strong>
        </div>
      ))}
    </div>
  )
}
function ranking() {
  const start = new Date(Date.now() - (windowDays - 1) * 86400000).toISOString().slice(0, 10)
  const map = new Map()
  let rx = 0,
    tx = 0,
    gaps = false
  for (const u of ui.state.usage) {
    if (u.role !== 'entry' || u.day < start) continue
    rx += u.rx
    tx += u.tx
    gaps ||= u.incomplete
    map.set(u.service_id, (map.get(u.service_id) || 0) + u.rx + u.tx)
  }
  const names = new Map(catalog().services.map(s => [s.id, s.name || s.id]))
  const list = [...map].sort((a, b) => b[1] - a[1]).slice(0, 10)
  return (
    <>
      {' '}
      <div className="between">
        <h2>入口流量排行</h2>
        <div className="tabs">
          {[1, 7, 30].map((n, index) => (
            <button
              key={index}
              type="button"
              data-do="sb-window"
              data-id={n ?? ''}
              aria-pressed={n === windowDays}
            >
              {n === 1 ? '今日' : n + ' 天'}
            </button>
          ))}
        </div>
      </div>
      {list.length ? (
        <>
          {' '}
          <p>
            {'已上报上传 '}
            {size(rx)}
            {'，下载 '}
            {size(tx)}。{gaps ? '部分记录存在缺口。' : ''}
          </p>
          {list.map(([id, bytes], i) => (
            <div key={id} className="sb-row">
              <small>{i + 1}</small>
              {names.has(id) ? button('show-line', names.get(id), null, 'plain small', id) : '已移除线路'}
              <strong>{size(bytes)}</strong>
            </div>
          ))}
        </>
      ) : (
        <p>尚无该时段的入口计量。按 UTC 汇总前十条线路。</p>
      )}
    </>
  )
}
function incidents(h) {
  const openIssues = Object.values(h.open || {})
  return (
    <>
      {' '}
      <div className="between">
        <h2>告警事件</h2>
        {status(openIssues.length + ' 项当前告警', openIssues.length ? 'warn' : 'ok')}
      </div>
      {openIssues.length > 0 && notice(openIssues.join('。'), 'warn')}
      {h.events?.length ? (
        <details className="fold">
          <summary>
            {'最近 '}
            {h.events.length}
            {' 条变化'}
          </summary>
          {h.events.map((ev, index) => (
            <div key={index} className="sb-event">
              <small>
                {stamp(ev.at)}
                {' · '}
                {ev.ended ? '离开告警列表' : '新增告警'}
              </small>
              <p>{ev.message}</p>
            </div>
          ))}
        </details>
      ) : (
        <p>暂无事件。通知是否开启不影响本页记录。</p>
      )}
    </>
  )
}
function history(h) {
  const all = resources().filter(r => r.kind === selected && h.resources[r.kind + '/' + r.id])
  page = Math.min(page, Math.max(0, Math.ceil(all.length / 12) - 1))
  const items = all
    .slice(page * 12, page * 12 + 12)
    .map(r => ({...h.resources[r.kind + '/' + r.id], kind: r.kind, alias: r.label}))
  return (
    <>
      {' '}
      <div className="between">
        <h2>管理在线率</h2>
        <div className="tabs">
          {Object.entries(titles).map(([id, label]) => (
            <button key={id} data-do="sb-kind" data-id={id ?? ''} aria-pressed={id === selected}>
              {label}
            </button>
          ))}
        </div>
      </div>
      {items.length
        ? historyList(items, h.at)
        : empty('pulse', '暂无' + titles[selected], '接入节点并开通线路后可查看。')}
      {all.length > 12 && (
        <div className="between">
          {page > 0 && button('sb-page', '上一页', 'back', 'small', page - 1)}
          <small>
            {'第 '}
            {page + 1}
            {' / '}
            {Math.ceil(all.length / 12)}
            {' 页'}
          </small>
          {(page + 1) * 12 < all.length && button('sb-page', '下一页', 'next', 'small', page + 1)}
        </div>
      )}
    </>
  )
}
async function mount() {
  const box = $('#sb-content')
  if (!box) return
  const {config, history: h} = await request('/statusboard')
  if (!box.isConnected) return
  mountRegion(
    box,
    <>
      {' '}
      <section className="surface block">
        <div className="between">
          <h2>全局资源</h2>
          <div className="inline">
            {config.enabled ? (
              <>
                {' '}
                {status('公开 ' + config.items.length + ' 项', 'ok')}
                <a className="btn small" href="/status" target="_blank" rel="noopener">
                  打开公开页
                </a>
              </>
            ) : (
              status('未公开', 'muted')
            )}
            {button('page', '线路地图', 'globe', 'small', 'map')}
          </div>
        </div>
        {counters()}
      </section>
      <div className="sb-columns">
        <section className="surface block">{ranking()}</section>
        <section className="surface block">{incidents(h)}</section>
      </div>
      <section className="surface block">{history(h)}</section>
    </>,
  )
}
async function configure() {
  const {config} = await request('/statusboard')
  const choices = resources()
  const chosen = new Map((config.items || []).map(x => [x.kind + '/' + x.id, x.alias]))
  const rows = choices.map((r, i) => ({...r, i, alias: chosen.get(r.kind + '/' + r.id)}))
  open({
    title: '公开状态页',
    apply: '保存发布范围',
    wide: true,
    body: (
      <>
        {' '}
        {check(
          '允许匿名访问 /status',
          'enabled',
          config.enabled,
          '关闭后清空发布清单，历史数据仍保留在管理端。',
        )}
        {notice(
          '公开页只显示所选对象的别名、类型与最近七天的管理在线状态。请勿填写真实资源名称、地址或密钥。',
          'warn',
        )}
        {input('搜索资源', 'filter', '', {type: 'search', placeholder: '输入节点或线路名称'})}
        <div className="sb-choices" id="sb-choices"></div>
        <p id="sb-tally"></p>
        <small>请填写不同于资源 ID 的独立别名。限 1–32 个文字、数字、空格或短横线，至少含一个文字。</small>
      </>
    ),
    confirm: async data => {
      const enabled = data.has('enabled')
      const items = enabled
        ? rows.filter(r => r.alias !== undefined).map(r => ({kind: r.kind, id: r.id, alias: r.alias.trim()}))
        : []
      if (enabled && items.some(i => !i.alias)) throw new Error('所选项目均需填写公开别名。')
      await request('/statusboard', {enabled, items, revision: config.revision})
      close()
      notify(enabled ? '已发布 ' + items.length + ' 项状态' : '公开状态页已关闭')
      await mount()
    },
  })
  const box = $('#sb-choices'),
    search = $('#sheet [name=filter]')
  const display = () => {
    const q = search.value.toLowerCase().trim()
    const shown = rows
      .filter(r => r.label.toLowerCase().includes(q))
      .sort((a, b) => Number(b.alias !== undefined) - Number(a.alias !== undefined))
    mountRegion(
      box,
      <>
        {' '}
        {shown.slice(0, 100).map((r, index) => (
          <div key={index} className="sb-row">
            <label className="check">
              <input type="checkbox" data-choice={r.i ?? ''} defaultChecked={!!(r.alias !== undefined)} />
              {titles[r.kind]}
              {' · '}
              {r.label}
            </label>
            <input
              type="text"
              aria-label={textPart(r.label) + ' 的公开别名'}
              data-label={r.i ?? ''}
              maxLength="32"
              placeholder="公开别名"
              defaultValue={r.alias ?? ''}
              disabled={!!(r.alias === undefined)}
            />
          </div>
        ))}
        {shown.length > 100 && <small>显示前 100 项，请用搜索继续筛选。</small>}
      </>,
    )
  }
  const tally = () => {
    $('#sb-tally').textContent = '已选 ' + rows.filter(r => r.alias !== undefined).length + ' / 64 项'
  }
  box.onchange = e => {
    if (!e.target.hasAttribute('data-choice')) return
    const i = e.target.dataset.choice
    const el = $('[data-label="' + i + '"]', box)
    el.disabled = !e.target.checked
    rows[i].alias = el.disabled ? undefined : el.value
    if (!el.disabled) el.focus()
    tally()
  }
  box.oninput = e => {
    if (e.target.hasAttribute('data-label')) rows[e.target.dataset.label].alias = e.target.value
  }
  search.oninput = display
  display()
  tally()
}
export default {
  id: 'statusboard',
  label: '状态看板',
  group: '运行监控',
  icon: 'display',
  view,
  mount,
  actions: {
    ...metricsActions,
    'sb-config': configure,
    'sb-window': id => {
      windowDays = +id
      return mount()
    },
    'sb-kind': id => {
      selected = id
      page = 0
      return mount()
    },
    'sb-page': id => {
      page = +id
      return mount()
    },
  },
}
