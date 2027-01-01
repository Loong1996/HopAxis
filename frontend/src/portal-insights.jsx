import {mountRegion, textPart} from './react-root.js'
import {$, button, icon, size, stamp, options, notice} from './ui.js'
import {request} from './commerce-request.js'
import {t} from './i18n.js'
import {attribution, provinceName} from './region-labels.js'
import './map-en.js'

const visible = data => data.insights_enabled === true && !data.support
const path = '/portal/insights'
const changed = () => Object.assign(new Error(t('登录账户已变化')), {status: 401})
const expire = () => window.dispatchEvent(new Event('session-expired'))
const caption = v => <span data-i18n="">{v}</span>
const approx = v =>
  Math.abs(v.latitude) +
  '°' +
  (v.latitude < 0 ? 'S' : 'N') +
  ' ' +
  Math.abs(v.longitude) +
  '°' +
  (v.longitude < 0 ? 'W' : 'E')
const label = v =>
  v.code === 'approx' ? '≈ ' + approx(v) : v.code.startsWith('CN-') ? provinceName(v.code.slice(3)) : v.code
const role = {entry: '入口', hop: '中转', destination: '落地'}
const clock = ms => new Date(ms).toISOString().slice(11, 19)
const iso = ms => new Date(ms).toISOString().slice(0, 10)
const total = v => (v.missing ? '≥ ' : '') + size(v.total, 1)
const measurements = v => (
  <>
    {' '}
    <span className="pi-in">
      {'↑ '}
      {size(v.rx, 1)}
    </span>{' '}
    <span className="pi-out">
      {'↓ '}
      {size(v.tx, 1)}
    </span>
  </>
)
const dailySeries = v => {
  const records = new Map((v.usage.days || []).map(d => [d.day, d]))
  const out = []
  for (let ms = Date.parse(v.from); ms <= Date.parse(v.to) && out.length < 30; ms += 86400000) {
    const day = iso(ms)
    out.push(records.get(day) || {day})
  }
  return out
}
function daily(v) {
  const days = dailySeries(v)
  const top = Math.max(1, ...days.map(d => d.total || 0)),
    step = 420 / days.length,
    w = Math.min(29, step * 0.69)
  return (
    <>
      {' '}
      <svg className="pi-days" viewBox="0 0 420 96" role="img" aria-label={t('每日入口流量') ?? ''}>
        {[6, 48, 90].map((y, index) => (
          <path key={index} className="pi-grid" d={'M0 ' + textPart(y) + 'H420'} />
        ))}
        {days.map(({day, rx, tx, total, missing}, i) => {
          const x = step * (i + 0.5) - w / 2
          if (total == null)
            return (
              <path className="pi-empty" d={'M' + textPart(x) + ' 90h' + textPart(w)}>
                <title>
                  {day}
                  {' · '}
                  {t('未上报')}
                </title>
              </path>
            )
          const up = (84 * rx) / top,
            down = (84 * tx) / top
          return (
            <g key={i}>
              <title>
                {day}
                {' ↑ '}
                {size(rx)}
                {' ↓ '}
                {size(tx)} {missing ? t('采样缺口') : ''}
              </title>
              <rect x={x} y={90 - up} width={w} height={up} rx="2" className="pi-up" />
              <rect x={x} y={90 - up - down} width={w} height={down} rx="2" className="pi-down" />
              {missing && <circle cx={x + w / 2} cy={86 - up - down} r="2" className="pi-lost" />}
            </g>
          )
        })}
      </svg>
      <div className="between">
        <small>{v.from.slice(5)}</small>
        <small>UTC</small>
        <small>{v.to.slice(5)}</small>
      </div>
    </>
  )
}
function distribution(v, limit) {
  const rows = v.usage.rows || []
  return (
    <div className="pi-ranks">
      {rows.slice(0, limit).map((row, i) => (
        <div key={i}>
          <div className="pi-title">
            <span translate="no">{row.name || t('未命名线路') + ' ' + (i + 1)}</span>
            <b>{total(row)}</b>
          </div>
          <progress
            max={v.usage.total || 1}
            value={row.total ?? ''}
            aria-label={(row.name || t('入口流量')) ?? ''}
          ></progress>
        </div>
      ))}
    </div>
  )
}
function preview(v) {
  const last = v.timing?.at(-1),
    current = v.usage.rows?.find(row => row.id === v.focus)
  return (
    <section className="pi-home">
      <div className="between">
        <h3>{caption('近 7 日线路概览')}</h3>
        {button('portal-jump', '线路地图与趋势', 'globe', 'small plain', 'insights')}
      </div>
      <div className="pi-columns">
        <div>
          <div className="between">
            <strong>{total(v.usage)}</strong>
            <small>{measurements(v.usage)}</small>
          </div>
          {daily(v)}
        </div>
        <div>
          {distribution(v, 3)}
          {last && (
            <small>
              {'TCPing · '}
              <span translate="no">{current?.name}</span>
              {' · '}
              {last.received ? last.average_ms + ' ms' : t('未收到响应')}
              {' · '}
              {stamp(last.at * 1000)}
            </small>
          )}
        </div>
      </div>
      {v.usage.missing && notice('用量存在缺口，显示已确认的部分。', 'warn')}
    </section>
  )
}
// A small supplementary view must not block subscriptions or order controls.
// Its rendering and request lifetime are bound to this specific account DOM.
export async function mountInsightsSummary(data, slot) {
  if (!slot || !visible(data)) {
    if (slot) slot.hidden = true
    return
  }
  const account = data.accounts[0].id
  if (slot.who === account && slot.until > Date.now()) return
  slot.who = account
  slot.until = Date.now() + 60000
  const turn = (slot.turn = (slot.turn || 0) + 1)
  try {
    const result = await request(path, {account, days: 7})
    if (!slot.isConnected || turn !== slot.turn) return
    if (result.account !== account) throw changed()
    slot.hidden = !result.usage.rules
    mountRegion(slot, slot.hidden ? '' : preview(result))
  } catch (e) {
    if (!slot.isConnected || turn !== slot.turn) return
    slot.hidden = true
    if (e.status === 401) expire()
  }
}
function trace(points, format, aria) {
  const x = i => (points.length === 1 ? 210 : 6 + (408 * i) / (points.length - 1))
  const max = Math.max(1, ...points.map(p => Math.max(p.a || 0, p.b || 0)))
  const y = n => 88 - (80 * n) / max
  return (
    <>
      {' '}
      <svg viewBox="0 0 420 96" className="pi-trace" role="img" aria-label={aria ?? ''}>
        {[8, 48, 88].map((row, index) => (
          <path key={index} className="pi-grid" d={'M0 ' + textPart(row) + 'H420'} />
        ))}
        {['a', 'b'].map((key, k) => (
          <g key={key} className={(k ? 'pi-b' : 'pi-a') ?? ''}>
            {points.map((p, i) => {
              if (p[key] == null)
                return key === 'a' ? (
                  <circle className="pi-lost" cx={x(i)} cy="88" r="3">
                    <title>
                      {p.at}
                      {' · '}
                      {t('未收到响应')}
                    </title>
                  </circle>
                ) : (
                  ''
                )
              const b = points[i - 1]
              return (
                <React.Fragment key={i}>
                  {' '}
                  {b?.[key] != null && (
                    <path
                      d={
                        'M' +
                        textPart(x(i - 1)) +
                        ' ' +
                        textPart(y(b[key])) +
                        'L' +
                        textPart(x(i)) +
                        ' ' +
                        textPart(y(p[key]))
                      }
                    />
                  )}
                  <circle cx={x(i)} cy={y(p[key])} r="3">
                    <title>
                      {p.at}
                      {' · '}
                      {format(p[key])}
                    </title>
                  </circle>
                </React.Fragment>
              )
            })}
          </g>
        ))}
      </svg>
      <div className="between">
        <small>{points[0].at}</small>
        <small>{points.at(-1).at}</small>
      </div>
    </>
  )
}
function timing(v) {
  const records = v.timing || []
  if (!records.length) return <small data-i18n="">近 7 日没有当前路径的 TCPing 样本。</small>
  const received = records.filter(r => r.received)
  const last = records.at(-1)
  const attempts = records.reduce((a, r) => a + r.attempts, 0)
  const count = received.reduce((a, r) => a + r.received, 0)
  return (
    <>
      {' '}
      <div className="between">
        <strong>{last.received ? last.average_ms + ' ms' : t('未收到响应')}</strong>
        <small>
          {caption('收到响应')} {count}
          {' / '}
          {attempts}
        </small>
      </div>
      {trace(
        records.map(r => ({at: stamp(r.at * 1000), a: r.received ? r.average_ms : null})),
        n => n + ' ms',
        'TCPing',
      )}
      <details>
        <summary>{caption('检测记录')}</summary>
        {records
          .slice()
          .reverse()
          .map((r, index) => (
            <div key={index} className="between">
              <small>{stamp(r.at * 1000)}</small>
              <b>{r.received ? r.average_ms + ' ms' : '—'}</b>
              {r.received}/{r.attempts}
            </div>
          ))}
      </details>
    </>
  )
}
function project(stages) {
  const points = [],
    links = []
  let previous = []
  for (const stage of stages) {
    const next = (stage.regions || []).slice(0, 64).map(location => {
      const point = {
        ...location,
        id: 'point' + points.length,
        label: t(role[stage.role]) + (location.code === 'approx' ? '' : ' · ' + label(location)),
        colour: stage.role === 'entry' ? '#ffffff' : stage.role === 'hop' ? '#ffbe66' : '#5df7d9',
        selected: true,
      }
      points.push(point)
      for (const p of previous) if (links.length < 256) links.push({a: p.id, b: point.id, selected: true})
      return point
    })
    previous = next
  }
  return {points, links}
}
function mapView(v) {
  if (!v.entries) return notice('当前没有可显示的入口。')
  return (
    <div className="pi-map">
      <div className="pi-scene">
        <canvas
          className="pi-earth"
          role="img"
          tabIndex="0"
          aria-label={t('拖动或使用方向键查看线路') ?? ''}
        ></canvas>
        <div className="pi-controls">
          {[
            ['out', '−'],
            ['reset', '◎'],
            ['in', '+'],
          ].map(([cmd, s], index) => (
            <button
              key={index}
              type="button"
              data-lens={cmd ?? ''}
              aria-label={t({out: '缩小', reset: '重置视角', in: '放大'}[cmd]) ?? ''}
            >
              {s}
            </button>
          ))}
        </div>
        <small translate="no">Natural Earth</small>
      </div>
      <div>
        <h3 data-i18n="">路径地区</h3>
        {v.paths?.length > 1 && (
          <select className="pi-branch" aria-label={t('路径分支') ?? ''}>
            {v.paths.map((_, i) => (
              <option key={i} value={i ?? ''}>
                {t('路径分支')} {i + 1}
              </option>
            ))}
          </select>
        )}
        <div className="pi-stages"></div>
        <small data-i18n="">仅展示已授权的大致地区。不同标注可能对应同一区域。</small>
        {v.truncated && notice('最多显示 32 个不同路径。')}
        {attribution()}
      </div>
    </div>
  )
}
async function mountMap(host, v) {
  const scene = $('.pi-scene', host)
  if (!scene) return
  const {globe} = await import('./globe-core.js')
  if (!host.isConnected || !scene.isConnected) return
  const canvas = $('canvas', scene),
    list = $('.pi-stages', host)
  let instance
  function draw(i) {
    instance?.destroy()
    const stages = v.paths?.[i] || []
    const {points, links} = project(stages)
    let n = 0
    mountRegion(
      list,
      stages.map((s, index) => (
        <div key={index}>
          <small>{caption(role[s.role])}</small>
          <div className="inline">
            {s.regions?.length
              ? s.regions.slice(0, 64).map((a, index) => (
                  <button
                    key={index}
                    type="button"
                    className="btn small"
                    data-point={'point' + textPart(n++)}
                  >
                    {label(a)}
                  </button>
                ))
              : caption('未标注或未分享')}
          </div>
        </div>
      )),
    )
    const area = p => {
      for (const el of list.querySelectorAll('[data-point]'))
        el.setAttribute('aria-pressed', String(p.id === el.dataset.point))
    }
    instance = globe(canvas, {
      points,
      links,
      camera: points[0] ? {longitude: points[0].longitude, latitude: points[0].latitude} : {},
      select: area,
    })
    scene.hidden = !instance
    list.onclick = e => {
      const p = points.find(p => p.id === e.target.closest('[data-point]')?.dataset.point)
      if (p) {
        area(p)
        instance?.focus(p)
      }
    }
  }
  const branch = $('.pi-branch', host)
  if (branch) branch.onchange = () => draw(Number(branch.value))
  scene.onclick = e => {
    const cmd = e.target.closest('[data-lens]')?.dataset.lens
    if (cmd === 'reset') instance?.reset()
    else if (cmd) instance?.zoom(cmd === 'in' ? 0.2 : -0.2)
  }
  draw(0)
  return () => instance?.destroy()
}

const rate = n => size(n, 1) + '/s'
// The live counter is local to the current listener instance. Never bridge
// a missing interval, changed account, rolled-back counter or late sample.
function live(box, v) {
  const target = $('.pi-samples', box)
  if (!target) return () => {}
  const points = []
  let prior,
    timer,
    pending,
    visible = true,
    stopped = false
  const stop = () => {
    clearTimeout(timer)
    pending?.abort()
    pending = null
    prior = null
  }
  async function read() {
    if (stopped || !target.isConnected || !visible || document.hidden || pending) return
    const turn = (pending = new AbortController())
    try {
      const {account, sample: r} = await request(
        '/portal/service-live',
        {account: v.account, revision: v.revision, focus: v.focus},
        'POST',
        {signal: turn.signal},
      )
      if (pending !== turn || !target.isConnected || document.hidden) return
      if (account !== v.account || r?.service !== v.focus) throw changed()
      if (r.state !== 'live' || r.incomplete) {
        prior = null
        target.textContent = t(
          r.incomplete ? '采样缺口' : r.state === 'waiting' ? '用量采样中' : '暂无实时计量',
        )
      } else if (prior?.at !== r.at) {
        const elapsed = r.at - prior?.at
        if (prior && elapsed > 0 && elapsed <= 15000 && r.rx >= prior.rx && r.tx >= prior.tx) {
          const a = ((r.rx - prior.rx) * 1000) / elapsed,
            b = ((r.tx - prior.tx) * 1000) / elapsed
          points.push({at: clock(r.at), a, b})
          if (points.length > 40) points.shift()
          mountRegion(
            target,
            <>
              {' '}
              <div className="between">
                <strong className="pi-in">
                  {'↑ '}
                  {rate(a)}
                </strong>
                <strong className="pi-out">
                  {'↓ '}
                  {rate(b)}
                </strong>
              </div>
              {trace(points, rate, t('入口实时速率'))}
            </>,
          )
        } else {
          points.length = 0
          mountRegion(
            target,
            <small>
              {measurements(r)}
              {' · '}
              {t('等待下一次采样')}
            </small>,
          )
        }
        prior = r
      }
    } catch (e) {
      if (pending !== turn || !target.isConnected) return
      if (e.status === 401) {
        expire()
        return
      }
      if ([403, 404, 409].includes(e.status)) {
        stopped = true
        mountRegion(
          box,
          <>
            {' '}
            {notice('线路或授权已变化，请刷新。')}
            {button('portal-retry', '刷新', 'refresh', 'small')}
          </>,
        )
        return
      }
      prior = null
      target.textContent = t('暂时无法读取，稍后重试。')
    } finally {
      if (pending === turn) {
        pending = null
        if (!stopped && visible && !document.hidden && target.isConnected) timer = setTimeout(read, 3000)
      }
    }
  }
  function watch() {
    if (document.hidden || !visible) stop()
    else {
      clearTimeout(timer)
      read()
    }
  }
  const io =
    typeof IntersectionObserver === 'function'
      ? new IntersectionObserver(([e]) => {
          visible = e.isIntersecting
          watch()
        })
      : null
  if (io) io.observe(target)
  else watch()
  document.addEventListener('visibilitychange', watch)
  return () => {
    stopped = true
    stop()
    io?.disconnect()
    document.removeEventListener('visibilitychange', watch)
  }
}
function details(v, offset) {
  const top = v.usage,
    rows = top.rows || []
  if (!rows.length) return notice('当前账户还没有线路。')
  const pages = top.rules > 100
  return (
    <>
      {' '}
      <div className="pi-columns">
        <div className="pi-card">
          <div className="between">
            <h3 data-i18n="">每日入口流量</h3>
            <strong>{total(top)}</strong>
          </div>
          {daily(v)}
          <small>{measurements(top)}</small>
          <details>
            <summary>{caption('每日明细')}</summary>
            {dailySeries(v)
              .reverse()
              .map((x, index) => (
                <div key={index} className="between">
                  <small>{x.day}</small>
                  {x.total == null ? caption('未上报') : measurements(x)}
                  {x.missing && caption('采样缺口')}
                </div>
              ))}
          </details>
        </div>
        <div className="pi-card">
          <div className="between">
            <h3 data-i18n="">线路流量分布</h3>
            <small>
              {top.rules} {caption('条线路')}
            </small>
          </div>
          {distribution(v, 5)}
          {rows.length > 5 && <small>{caption('本页前五条，按全部用量计算占比。')}</small>}
        </div>
      </div>
      {top.missing && notice('用量存在缺口，显示已确认的部分。', 'warn')}
      <div className="pi-selector">
        <label className="field">
          <span data-i18n="">查看线路</span>
          <select name="pi-focus">
            {options(
              rows.map((x, i) => [
                x.id,
                (x.name || t('未命名线路') + ' ' + (offset + i + 1)) + ' · ' + total(x),
              ]),
              v.focus,
            )}
          </select>
        </label>
        {v.entries > 1 && (
          <label className="field">
            <span data-i18n="">入口</span>
            <select name="pi-entry">
              {options(
                Array.from({length: v.entries}, (_, i) => [i, t('入口') + ' ' + (i + 1)]),
                v.entry,
              )}
            </select>
          </label>
        )}
        {pages && (
          <div className="inline">
            {offset > 0 && (
              <button type="button" className="btn small" data-offset={offset - 100} data-i18n="">
                上一页
              </button>
            )}
            <small>
              {offset / 100 + 1}
              {' / '}
              {Math.ceil(top.rules / 100)}
            </small>
            {offset + 100 < top.rules && (
              <button type="button" className="btn small" data-offset={offset + 100} data-i18n="">
                下一页
              </button>
            )}
          </div>
        )}
      </div>
      {mapView(v)}
      {v.entries > 0 && (
        <div className="pi-columns">
          {v.observe !== false && (
            <div className="pi-card">
              <h3>TCPing</h3>
              {timing(v)}
              <small data-i18n="">按所选入口各段成功样本加权平均。检测失败不记为零延迟。</small>
            </div>
          )}
          <div className="pi-card">
            <h3 data-i18n="">入口实时速率</h3>
            {v.live ? (
              <div className="pi-samples" data-i18n="">
                用量采样中
              </div>
            ) : (
              <small data-i18n="">暂无实时计量</small>
            )}
            <small data-i18n="">合计此线路当前入口的收发速率，仅在图表可见时采样。时间为 UTC。</small>
          </div>
        </div>
      )}
      <small data-i18n="">展示原始流量，倍率和赠量以账单为准。</small>
    </>
  )
}
function view() {
  return (
    <div id="portal-insights">
      <div className="between">
        <div className="tabs">
          <button type="button" data-days="7" aria-pressed="true" data-i18n="">
            近 7 日
          </button>
          <button type="button" data-days="30" aria-pressed="false" data-i18n="">
            近 30 日
          </button>
        </div>
        <button type="button" className="btn small plain" data-reload="">
          {icon('refresh')} <span data-i18n="">刷新</span>
        </button>
      </div>
      <div className="pi-main" aria-busy="true" data-i18n="">
        正在读取线路…
      </div>
    </div>
  )
}
async function mount(data, refresh, host) {
  const account = data.accounts[0].id,
    body = $('.pi-main', host)
  let days = 7,
    offset = 0,
    focus = '',
    entry = 0,
    loading,
    disposeChart,
    disposeMap
  function clear() {
    loading?.abort()
    loading = null
    disposeChart?.()
    disposeMap?.()
    disposeChart = disposeMap = null
  }
  const lifetime = new MutationObserver(() => {
    if (!host.isConnected || !body.isConnected) {
      clear()
      lifetime.disconnect()
    }
  })
  lifetime.observe(document.getElementById('portal'), {childList: true, subtree: true})
  async function read(restore) {
    clear()
    const turn = (loading = new AbortController())
    body.setAttribute('aria-busy', 'true')
    try {
      const result = await request(path, {account, days, offset, focus, entry}, 'POST', {signal: turn.signal})
      if (!body.isConnected || turn !== loading) return
      if (result.account !== account) throw changed()
      focus = result.focus || ''
      for (const el of host.querySelectorAll('[data-days]'))
        el.setAttribute('aria-pressed', String(+el.dataset.days === days))
      mountRegion(body, details({...result, observe: data.apps?.observe}, offset))
      if (restore) $(restore, body)?.focus({preventScroll: true})
      disposeChart = live(body, result)
      const done = await mountMap(body, result)
      if (loading === turn) disposeMap = done
      else done?.()
    } catch (e) {
      if (!body.isConnected || turn !== loading) return
      if (e.status === 401) {
        expire()
        return
      }
      clear()
      mountRegion(
        body,
        <>
          {' '}
          <p role="alert" className="error">
            {e.message}
          </p>
          {button('portal-retry', '重试', 'refresh', 'small')}
        </>,
      )
    } finally {
      if (loading === turn || !loading) body.setAttribute('aria-busy', 'false')
    }
  }
  host.onclick = e => {
    const b = e.target.closest('button')
    if (!b) return
    if (b.dataset.days) {
      days = +b.dataset.days
      offset = 0
      focus = ''
      entry = 0
      read()
    } else if (b.hasAttribute('data-reload')) read()
    else if (b.hasAttribute('data-offset')) {
      offset = +b.dataset.offset
      focus = ''
      entry = 0
      read('[name=pi-focus]')
    }
  }
  host.onchange = e => {
    const el = e.target
    if (el.name === 'pi-focus') {
      focus = el.value
      entry = 0
      read('[name=pi-focus]')
    } else if (el.name === 'pi-entry') {
      entry = Number(el.value)
      read('[name=pi-entry]')
    }
  }
  await read()
}
export default {id: 'insights', label: '线路地图与趋势', visible, view, mount}
