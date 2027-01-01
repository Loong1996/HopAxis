import {mountRegion, emptyRegion} from './react-root.js'
import {$, title, input, select, size, stamp, notice, status} from './ui.js'
import {ui, request} from './state.js'

const date = offset => new Date(Date.now() - offset * 86400000).toISOString().slice(0, 10)
const volume = r => (r.missing ? '≥ ' : '') + size(r.total, 2)
const empty = <small>所选范围暂无记录</small>

function trend(v) {
  const high = Math.max(1, ...v.days.map(r => r.total))
  const sum = v.days.reduce((n, d) => n + d.total, 0)
  return (
    <section className="host-trend">
      <div className="between">
        <h2>入口流量</h2>
        <strong>{volume(v)}</strong>
      </div>
      <div className="between">
        <small>
          {'接收 '}
          {size(v.rx)}
          {'　发送 '}
          {size(v.tx)}
        </small>
        <small>按 UTC 日统计 · 点选日期查看当天</small>
      </div>
      {v.missing && notice('用量缺失或历史归属不完整，统计为已知值。', 'warn')}
      <div className="host-bars">
        {v.days.map((d, index) => {
          const rx = (100 * d.rx) / high,
            tx = (100 * d.tx) / high
          const label = d.day + ' · ' + volume(d)
          return (
            <button
              key={index}
              type="button"
              title={label ?? ''}
              aria-label={label ?? ''}
              data-day={d.day ?? ''}
            >
              <svg viewBox="0 0 10 101" preserveAspectRatio="none" aria-hidden="true">
                <rect x="0" width="10" y={100 - rx} height={rx} fill="var(--accent)" />
                <rect x="0" width="10" y={100 - rx - tx} height={tx} fill="var(--teal)" />
                <rect x="0" width="10" y="100" height="1" fill="currentColor" />
              </svg>
            </button>
          )
        })}
      </div>
      <div className="between">
        <small>{v.from}</small>
        <small>
          {sum ? '' : '尚无流量'}
          {v.until !== v.from && v.until}
        </small>
      </div>
      <details className="fold">
        <summary>每日收发明细</summary>
        {v.days.map((d, index) => (
          <div key={index} className="between">
            <button type="button" className="btn plain small" data-day={d.day ?? ''}>
              {d.day}
            </button>
            <span>
              {'↓ '}
              {size(d.rx)}
              {'　↑ '}
              {size(d.tx)}
              {'　'}
              {volume(d)}
            </span>
          </div>
        ))}
      </details>
    </section>
  )
}
function ranking(label, rows, user = false) {
  return (
    <section>
      <h3>{label}</h3>
      {rows?.length
        ? rows.map((r, index) => (
            <div key={r.id ?? index} className="host-rank">
              {user ? (
                <button type="button" className="btn small plain" data-user={r.id ?? ''} translate="no">
                  {r.id}
                </button>
              ) : (
                <span translate="no">{r.label || r.id}</span>
              )}
              <strong>{volume(r)}</strong>
              <progress
                max={rows[0].total || 1}
                value={r.total ?? ''}
                aria-label={(r.label || r.id) ?? ''}
              ></progress>
            </div>
          ))
        : empty}
    </section>
  )
}
function revenue(v) {
  const list = v.receipts || []
  const tags = {'kind/topup': '充值', 'kind/subscription': '订阅'}
  return (
    <section>
      <h3>按币种实收</h3>
      <small>仅含已结算的真实支付，按收款日归集，未折算汇率。</small>
      {!v.finance
        ? '需启用用户、经营及支付应用。'
        : list.length
          ? list
              .filter(r => r.type === 'total')
              .map((r, index) => (
                <article key={index}>
                  <div className="between">
                    <strong translate="no">
                      {r.currency} {r.amount}
                    </strong>
                    <small>
                      {r.count}
                      {' 笔'}
                    </small>
                  </div>
                  {['kind', 'channel', 'day'].map((part, i) => {
                    const split = list.filter(n => n.currency === r.currency && n.type.startsWith(part + '/'))
                    return (
                      <details key={i} className="fold" open={!!(i === 0)}>
                        <summary>{['收入构成', '收款渠道', '每日实收'][i]}</summary>
                        {split.map((n, index) => (
                          <div key={index} className="between">
                            <span>{tags[n.type] || n.type.split('/')[1]}</span>
                            <span>
                              {n.amount}
                              {' · '}
                              {n.count}
                              {' 笔'}
                            </span>
                          </div>
                        ))}
                      </details>
                    )
                  })}
                </article>
              ))
          : empty}
    </section>
  )
}
function render(v) {
  const places = {private: '私有网络', reserved: '保留地址', unknown: '未知', unavailable: '地址库不可用'}
  return (
    <div className="host-dimensions">
      {trend(v)}
      {revenue(v)}
      {ranking('用户流量排行', v.users, true)}
      {ranking('线路流量排行', v.services)}
      <section>
        <h3>来源地域</h3>
        {v.source_state === 'disabled' ? (
          <small>来源采集未授权或未启用</small>
        ) : (
          <>
            {' '}
            <small>
              {v.source_state === 'partial' ? '采样不完整 · ' : ''}
              {'可用窗口始于 '}
              {stamp(v.source_from)}，按来源流量取前 20。
            </small>
            {v.areas?.length
              ? v.areas.map((a, index) => (
                  <div key={index} className="host-line">
                    <span>
                      {a.custom ||
                        [a.country, a.province].filter(Boolean).join(' / ') ||
                        places[a.kind] ||
                        '未知'}
                    </span>
                    <small>
                      {a.clients}
                      {' 个来源'}
                    </small>
                    <strong>{size(a.rx + a.tx)}</strong>
                  </div>
                ))
              : empty}
          </>
        )}
      </section>
      <section>
        <h3>
          {'主机 · '}
          {v.hosts?.length || 0}
        </h3>
        <small>当前管理状态与所选日期的入口用量</small>
        <div className="host-scroll">
          {v.hosts?.length
            ? v.hosts.map((n, index) => (
                <div key={index} className="host-line">
                  <span translate="no">{n.label || n.id}</span>
                  {!n.enrolled
                    ? status('待接入', 'muted')
                    : n.online
                      ? status('在线', 'ok')
                      : status('离线', 'warn')}
                  <strong>{volume(n)}</strong>
                </div>
              ))
            : empty}
        </div>
      </section>
      <section>
        <h3>管理连接与告警事件</h3>
        <small>
          {v.alerts ? '最多显示最近 100 条，按用户筛选时只列当天有该用户计量记录的主机。' : '通知应用未启用'}
        </small>
        <div className="host-scroll">
          {v.events?.length
            ? v.events.map((ev, index) => (
                <div key={index} className="host-line">
                  <span translate="no">{ev.id}</span>
                  <span>{ev.kind}</span>
                  <small>{stamp(ev.at * 1000)}</small>
                </div>
              ))
            : empty}
        </div>
      </section>
    </div>
  )
}

function view() {
  // Carry the controls across /state refreshes only while this admin page
  // stays mounted. A new login or another page starts with an empty filter.
  const previous = $('#host-overview')
  const ctx = previous?.context || {from: date(6), until: date(0), account: '', period: '30'}
  const open = [...(previous?.querySelectorAll('details') || [])].map(d => d.open)
  queueMicrotask(() => {
    const root = $('#host-overview')
    if (root && root !== previous) mount(root, ctx, open)
  })
  const attrs = {type: 'date', min: date(34), max: date(0), required: true}
  return (
    <>
      {' '}
      {title('运维总览', '统一筛选最近 35 天的入口用量、来源地域、主机事件和实收。')}
      <section id="host-overview" className="surface block">
        <form className="host-toolbar">
          {input('开始日期 (UTC)', 'from', ctx.from, attrs)}
          {input('结束日期 (UTC)', 'until', ctx.until, attrs)}
          {input('用户 ID 或完整邮箱', 'account', ctx.account, {placeholder: '全部用户', maxLength: '320'})}
          {select(
            '刷新频率',
            'period',
            [
              ['0', '手动'],
              ['15', '15 秒'],
              ['30', '30 秒'],
              ['60', '1 分钟'],
              ['300', '5 分钟'],
            ],
            ctx.period,
          )}
          <button type="submit" className="btn primary">
            刷新总览
          </button>
        </form>
        <div className="host-toolbar">
          <button type="button" className="btn small plain" data-range="0">
            今天
          </button>
          <button type="button" className="btn small plain" data-range="6">
            近 7 天
          </button>
          <button type="button" className="btn small plain" data-range="29">
            近 30 天
          </button>
          <button type="button" className="btn small" data-user="">
            全部用户
          </button>
          <small role="status"></small>
        </div>
        <div id="host-summary">{ctx.value && render(ctx.value)}</div>
      </section>
    </>
  )
}
function mount(root, ctx, open) {
  root.context = ctx
  const form = $('form', root),
    fields = form.elements,
    box = $('#host-summary', root),
    msg = $('small[role=status]', root)
  const active = () => root.isConnected && ui.state && !ui.state.staff
  const summary = v => {
    msg.textContent =
      (v.account || '全部用户') + ' · ' + v.from + ' – ' + v.until + ' · 更新于 ' + stamp(v.at * 1000)
  }
  if (ctx.value) summary(ctx.value)
  box.querySelectorAll('details').forEach((d, i) => {
    if (i < open.length) d.open = open[i]
  })
  function schedule() {
    clearTimeout(ctx.timer)
    if (ctx.period !== '0' && active()) {
      ctx.timer = setTimeout(
        () => {
          if (active() && !document.hidden && !ui.editing && !ctx.loading) refresh()
          else if (active()) schedule()
        },
        Math.max(1000, (ctx.last || 0) + Number(ctx.period) * 1000 - Date.now()),
      )
    }
  }
  async function refresh() {
    if (!active()) return
    clearTimeout(ctx.timer)
    ctx.abort?.abort()
    const controller = new AbortController()
    ctx.abort = controller
    ctx.loading = true
    const {from, until, account} = ctx
    msg.textContent = '正在更新…'
    try {
      const v = await request('/hosts/overview', {from, until, account}, 'POST', {signal: controller.signal})
      if (!active() || controller.signal.aborted) return
      const old = [...box.querySelectorAll('details')].map(d => d.open)
      ctx.value = v
      mountRegion(box, render(v))
      box.querySelectorAll('details').forEach((d, i) => {
        if (i < old.length) d.open = old[i]
      })
      summary(v)
    } catch (e) {
      if (!active() || controller.signal.aborted) return
      if (e.status === 401) window.dispatchEvent(new Event('session-expired'))
      else {
        ctx.value = null
        mountRegion(box, notice(e.message, 'bad'))
        msg.textContent = '未能刷新，请核对筛选条件'
      }
    } finally {
      if (active() && !controller.signal.aborted) {
        ctx.last = Date.now()
        ctx.loading = false
        schedule()
      }
    }
  }
  function apply() {
    if (!form.reportValidity()) return
    Object.assign(ctx, {
      from: fields.from.value,
      until: fields.until.value,
      account: fields.account.value.trim(),
      value: null,
    })
    emptyRegion(box)
    refresh()
  }
  form.onsubmit = e => {
    e.preventDefault()
    apply()
  }
  fields.period.onchange = () => {
    ctx.period = fields.period.value
    schedule()
  }
  root.onclick = e => {
    const el = e.target.closest('[data-user],[data-day],[data-range]')
    if (!el) return
    if (el.hasAttribute('data-user')) fields.account.value = el.dataset.user
    if (el.dataset.day) fields.until.value = fields.from.value = el.dataset.day
    if (el.dataset.range) {
      fields.until.value = date(0)
      fields.from.value = date(Number(el.dataset.range))
    }
    apply()
  }
  if (!ctx.last || ctx.loading) refresh()
  else schedule()
}
export default {id: 'host-overview', label: '运维总览', group: '运行监控', icon: 'pulse', view, actions: {}}
