import {mountRegion, textPart} from './react-root.js'
import {$, size, notice, button, tabs, title, status} from './ui.js'
import {request, ui} from './state.js'
import {row, empty, words} from './commerce-view.js'

const periods = {7: '近 7 天', 30: '近 30 天'}
let period = '7'
function view() {
  return (
    <>
      {' '}
      {title('经营概览', '按 UTC 自然日汇总，包含今天。', tabs('biz-period', periods, period, '统计周期'))}
      <div id="biz-report" className="biz-summary" aria-live="polite"></div>
    </>
  )
}
function currency(n) {
  const v = n < 0n ? -n : n
  return (
    (n < 0n ? '−' : '') + '¥' + (v / 100n).toLocaleString('en-US') + '.' + String(v % 100n).padStart(2, '0')
  )
}
function movementChart(series) {
  const peak = series.reduce((m, d) => [m, d.payment, d.debit].reduce((a, b) => (a > b ? a : b)), 0n)
  const height = n => (n === 0n ? 0 : Math.max(1, Number((n * 96n) / peak)))
  const columns = series.length * 24
  return (
    <>
      {' '}
      <div className="between">
        <h2 data-i18n="">每日变动</h2>
        <span className="biz-legend">
          <span data-i18n="">在线充值</span>
          <span data-i18n="">余额扣款</span>
        </span>
      </div>
      <svg
        className="biz-trend"
        role="img"
        aria-label="每日在线充值与余额扣款"
        viewBox={'0 0 ' + textPart(columns) + ' 100'}
        preserveAspectRatio="none"
      >
        {[2, 34, 66, 98].map((y, index) => (
          <line key={index} x1="0" y1={y} x2={columns} y2={y} />
        ))}
        {series.map((d, i) => (
          <g key={i}>
            <title>
              {d.day}
              {' · '}
              {currency(d.payment)}
              {' / '}
              {currency(d.debit)}
            </title>
            {[d.payment, d.debit].map((v, j) => (
              <rect
                key={j}
                className={(j ? 'debit' : 'paid') ?? ''}
                x={i * 24 + 4 + j * 8}
                y={98 - height(v)}
                width="7"
                height={height(v)}
                rx="1.4"
              />
            ))}
          </g>
        ))}
      </svg>
      <div className="between">
        <small>{series[0].day}</small>
        <small>{series.at(-1).day}</small>
      </div>
      <details>
        <summary data-i18n="">每日明细</summary>
        <table>
          <thead>
            <tr>
              <th data-i18n="">日期</th>
              <th data-i18n="">在线充值</th>
              <th data-i18n="">余额扣款</th>
            </tr>
          </thead>
          <tbody>
            {series
              .slice()
              .reverse()
              .map((d, index) => (
                <tr key={index}>
                  <td>{d.day}</td>
                  <td>{currency(d.payment)}</td>
                  <td>{currency(d.debit)}</td>
                </tr>
              ))}
          </tbody>
        </table>
      </details>
    </>
  )
}
function report(data) {
  const daily = new Map(data.days.map(day => [day, {day, payment: 0n, debit: 0n}]))
  const totals = new Map()
  for (const {day, kind, cents, count} of data.movements) {
    const record = daily.get(day),
      amount = BigInt(cents)
    const group = totals.get(kind) || {value: 0n, count: 0}
    group.value += amount
    group.count += count
    totals.set(kind, group)
    if (kind === 'payment') record.payment += amount
    if (['order', 'metered'].includes(kind)) record.debit -= amount
  }
  const sum = key => totals.get(key)?.value || 0n
  const services = new Map(ui.state.catalog.services.map(s => [s.id, s.name || s.id]))
  return (
    <>
      {' '}
      <section className="surface block biz-totals">
        {[
          ['在线充值', sum('payment')],
          ['订单预扣', -sum('order')],
          ['按流量计费', -sum('metered')],
          ['回退返还', sum('refund')],
        ].map(([name, value], index) => (
          <div key={index}>
            <span data-i18n="">{name}</span>
            <strong>{currency(value)}</strong>
          </div>
        ))}
      </section>
      <section className="surface block biz-series">
        {movementChart([...daily.values()])}
        <p data-i18n="">余额扣款包含订单预扣和按量扣费。退款在实际返还日单独记账。</p>
      </section>
      <div className="biz-breakdown">
        <section className="surface block">
          <h2 data-i18n="">余额变动分类</h2>
          {[...totals].map(([kind, v]) =>
            row(
              <span data-i18n="">{words[kind] || kind}</span>,
              <>
                {' '}
                {v.count} <span data-i18n="">笔</span>
              </>,
              currency(v.value),
            ),
          )}
          {!totals.size && empty('暂无余额变动。')}
        </section>
        <section className="surface block">
          <h2 data-i18n="">入口用量前十</h2>
          {data.top.map(d =>
            row(
              <>
                {' '}
                <span translate="no">{services.get(d.service) || d.service}</span>{' '}
                {d.incomplete && status('计量不完整', 'warn')}
              </>,
              '↑ ' + size(Number(d.rx)) + ' · ↓ ' + size(Number(d.tx)),
              size(Number(BigInt(d.rx) + BigInt(d.tx))),
            ),
          )}
          {!data.top.length && empty('暂无入口用量。')}
        </section>
      </div>
    </>
  )
}
async function mount() {
  const box = $('#biz-report')
  if (!box) return
  mountRegion(
    box,
    <p role="status" data-i18n="">
      正在汇总账目…
    </p>,
  )
  const pending = box.firstChild
  try {
    const result = await request('/commerce/overview?days=' + period)
    if (pending.isConnected) mountRegion(box, report(result))
  } catch (e) {
    if (!pending.isConnected) return
    if (e.status === 401) throw e
    mountRegion(
      box,
      <>
        {' '}
        {notice(e.message, 'warn')}
        {button('biz-period', '重试', 'refresh', '', period)}
      </>,
    )
  }
}
export default {
  id: 'accounting',
  label: '经营概览',
  group: '账户与计费',
  icon: 'flow',
  view,
  mount,
  actions: {
    'biz-period': id => {
      if (!Object.hasOwn(periods, id)) return
      period = id
      document
        .querySelectorAll('[data-do="biz-period"][aria-pressed]')
        .forEach(b => b.setAttribute('aria-pressed', String(b.dataset.id === id)))
      return mount()
    },
  },
}
