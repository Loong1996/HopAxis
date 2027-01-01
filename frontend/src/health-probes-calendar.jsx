import {mountRegion} from './react-root.js'
import {$, select, input, notice} from './ui.js'
import {request, ui, name} from './state.js'
import {open, ask, close} from './sheet.js'

const api = '/observe/calendar'
const clock = m => String(Math.floor(m / 60)).padStart(2, '0') + ':' + String(m % 60).padStart(2, '0')
const rate = v => (v.ok + v.failed ? ((100 * v.ok) / (v.ok + v.failed)).toFixed(1) + '%' : '—')
const latency = v => (v.ok ? (v.sum_ms / v.ok).toFixed(1) + ' ms' : '—')
function graph(points, host) {
  const valid = points.filter(x => (host ? x.ok + x.failed : x.ok))
  if (!valid.length) return ''
  const max = host ? 100 : Math.max(1, ...valid.map(x => x.sum_ms / x.ok))
  let path = '',
    prev = -1
  const dots = valid.map((p, index) => {
    const v = host ? (100 * p.ok) / (p.ok + p.failed) : p.sum_ms / p.ok
    const x = 6 + (p.minute / 1435) * 708,
      y = 95 - (84 * v) / max
    path += (prev >= 0 && p.minute - prev === 5 ? 'L' : 'M') + x + ' ' + y
    prev = p.minute
    return (
      <circle key={index} cx={x} cy={y} r="2.5">
        <title>
          {clock(p.minute)}
          {' · '}
          {host ? rate(p) : latency(p)}
        </title>
      </circle>
    )
  })
  return (
    <div className="quality-graph">
      <small>
        {host ? '在线率' : '成功样本平均延迟'}
        {' · 0 – '}
        {host ? '100%' : max.toFixed(1) + ' ms'}
      </small>
      <svg viewBox="0 0 720 106" role="img" aria-label="当天五分钟趋势">
        <path d="M6 11H714 M6 53H714 M6 95H714" stroke="currentColor" opacity=".18" fill="none" />
        <path d={path} stroke="currentColor" fill="none" strokeWidth="2" />
        {dots}
      </svg>
      <small className="between">
        <span>00:00 UTC</span>
        <span>12:00</span>
        <span>24:00</span>
      </small>
    </div>
  )
}
function calendar(d, host) {
  const day = d.dates.find(v => v.date === d.date)
  const points = d.points || [],
    offline = d.offline || []
  return (
    <>
      {' '}
      <div className="between">
        <strong>
          {host ? '在线率' : '成功率与延迟'}
          {' · UTC'}
        </strong>
        <div className="inline">
          <button className="btn small" type="button" data-reload="">
            刷新
          </button>
          <button className="btn small" type="button" data-keep="">
            {'保留 '}
            {d.policy.days}
            {' 天'}
          </button>
        </div>
      </div>
      <div className="between">
        <strong>
          {d.date}
          {' · '}
          {rate(day)} {!host && latency(day)}
        </strong>
        <span>
          {host
            ? '在线 ' + day.ok + ' 分钟 · 离线 ' + day.failed + ' 分钟'
            : '成功 ' + day.ok + ' · 失败 ' + day.failed + ' · 未知 ' + day.unknown}
        </span>
      </div>
      <div className="quality-grid">
        {d.dates.map((v, index) => (
          <button
            key={index}
            type="button"
            data-date={v.date ?? ''}
            aria-pressed={String(v === day) ?? ''}
            className={(v.failed ? 'loss' : v.ok ? 'good' : '') ?? ''}
          >
            <small>{v.date.slice(5)}</small>
            <strong>{rate(v)}</strong>
            {!host && <small>{latency(v)}</small>}
          </button>
        ))}
      </div>
      {host && offline.length > 0 && (
        <div className="observe-leg">
          <strong>离线时段 · UTC</strong>
          <span>{offline.map(([a, b]) => clock(a) + ' – ' + clock(b)).join('、')}</span>
        </div>
      )}
      {points.length ? (
        <>
          {' '}
          {graph(points, host)}
          <details>
            <summary>查看五分钟明细（{points.length}）</summary>
            <div className="quality-list">
              {points.map((p, index) => (
                <div key={index} className="between">
                  <time>
                    {clock(p.minute)}
                    {' – '}
                    {clock(p.minute + 5)}
                  </time>
                  <strong>{rate(p)}</strong>
                  <span>
                    {host
                      ? p.ok + ' 分钟在线 · ' + p.failed + ' 分钟离线'
                      : latency(p) + ' · 失败 ' + p.failed + ' · 未知 ' + p.unknown}
                  </span>
                </div>
              ))}
            </div>
          </details>
        </>
      ) : (
        notice('当天没有记录。没有采样的时段保留为空。')
      )}
      <small>
        {host
          ? '每分钟按登记身份采样。缺测不计入离线，重新登记后重新统计。'
          : '仅统计实际探测，未知结果不计入成功率。服务检查不含手动复测，线路按各段成功次数加权。'}
        {' 图中断开处没有连续有效样本。'}
      </small>
    </>
  )
}
export async function openCalendar({node, route, kind, check}) {
  const svc = route && ui.state.catalog.services.find(v => v.id === route.service_id)
  const scopes = [
    ['path', '所选路径'],
    ['service', '线路全部入口'],
    ['template', '同一模板下的线路'],
  ]
  if (svc?.owner?.startsWith('forward-group/') && svc.id.startsWith('ha-fg-'))
    scopes.push(['group', '转发组全部子规则'])
  if (route)
    route.listener_ids.forEach((lid, i) => {
      const l = ui.state.plan.listeners.find(v => v.id === lid)
      scopes.push(['segment-' + i, '第 ' + (i + 1) + ' 段 · ' + name('nodes', l?.node_id)])
    })
  const label = route
    ? name('services', route.service_id) + ' · ' + name('nodes', route.entry)
    : [name('nodes', node), check?.alias].filter(Boolean).join(' · ')
  open({
    title: '质量日历',
    wide: true,
    body: (
      <div id="quality-calendar" className="observe-panel">
        <strong translate="no">{label}</strong>
        {route && (
          <div className="fields">
            {select('统计范围', 'q_scope', scopes, 'path')}
            {select(
              '检查方式',
              'q_kind',
              [
                ['tcp', 'TCPing'],
                ['ping', 'Ping'],
              ],
              kind,
            )}
          </div>
        )}
        <div data-calendar-body="" className="observe-panel" aria-live="polite"></div>
      </div>
    ),
  })
  const box = $('#quality-calendar'),
    body = $('[data-calendar-body]', box)
  let turn = 0,
    date = '',
    policy
  async function load() {
    const token = ++turn
    const params = new URLSearchParams()
    if (date) params.set('date', date)
    if (route) {
      const [scope, index] = $('[name=q_scope]', box).value.split('-')
      params.set('scope', scope)
      if (index != null) params.set('index', index)
      params.set('kind', $('[name=q_kind]', box).value)
      params.set('service_id', route.service_id)
      params.set('entry', route.entry)
    } else {
      params.set('node', node)
      params.set('scope', check ? 'check' : 'host')
      if (check) params.set('check', check.id)
    }
    if (!body.firstElementChild) mountRegion(body, <small>正在读取日历…</small>)
    body.setAttribute('aria-busy', 'true')
    try {
      const d = await request(api + '?' + params)
      if (token !== turn || !box.isConnected) return
      policy = d.policy
      date = d.date
      mountRegion(body, calendar(d, !route && !check))
    } catch (e) {
      if (token === turn && box.isConnected) mountRegion(body, notice(e.message, 'warn'))
    } finally {
      if (token === turn) body.removeAttribute('aria-busy')
    }
  }
  box.onchange = load
  box.onclick = e => {
    const day = e.target.closest('[data-date]')
    if (day) {
      date = day.dataset.date
      load()
      return
    }
    if (e.target.closest('[data-reload]')) {
      load()
      return
    }
    if (!e.target.closest('[data-keep]') || !policy) return
    ask(
      '调整质量日历保留时间',
      <>
        {' '}
        {input('保留天数（1–30）', 'keep_days', policy.days, {
          type: 'number',
          required: true,
          min: '1',
          max: '30',
          step: '1',
        })}
        {notice(
          '影响所有主机、服务和线路的质量日历。缩短后超期历史无法恢复。原始资源和分段明细的保留期不变。',
          'warn',
        )}
      </>,
      '确认保存',
      async data => {
        await request(api, {days: +data.get('keep_days'), version: policy.version, confirm: true})
        close()
        await openCalendar({node, route, kind, check})
      },
    )
  }
  await load()
}
