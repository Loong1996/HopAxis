import {mountRegion, emptyRegion, textPart} from './react-root.js'
import {$, $$, status, size, stamp, notice, details, select} from './ui.js'
import {ui, name, protocolName, request} from './state.js'
import {paint, forgetPaint} from './live-dom.js'
import {collectDeltas, activity, deltaLine, locate, udpResult, safeUDP} from './diagnostic-view.js'
import {open} from './sheet.js'
import {ixSource, bindIXRetry} from './ix-sources.js'
import {t} from './i18n.js'

const reasons = {
  acl: '来源未获放行',
  limit: '连接或额度受限',
  capacity: '连接槽位已满',
  dial: '下一跳连接失败',
  protocol: '协议被拒绝',
  timeout: '下一跳超时',
  setup: '传输协商失败',
  queue: 'UDP 队列已满',
  empty: '有上行但未收到回复',
  oneway: '持续有上行但无回传',
}
const ms = us => (us ? (us / 1000).toFixed(2) + ' ms' : '—')
const pct = (a, n) => (n ? Math.min(100, (100 * a) / n).toFixed(1) + '%' : '—')
const metric = (k, v) => (
  <div>
    <small>{t(k)}</small>
    <b>{v}</b>
  </div>
)
const numbers = [
  'opened',
  'ready',
  'active',
  'up',
  'down',
  'acl',
  'limited',
  'capacity',
  'protocol',
  'dial',
  'timeouts',
  'setup',
  'empty',
  'first_us',
  'dial_us',
  'up_packets',
  'down_packets',
  'dropped',
  'long',
  'longest_ms',
]
const labels = [
  '受理连接',
  '已连接下一跳',
  '当前活跃',
  '上行',
  '回传',
  '来源拒绝',
  '额度或连接限制',
  '连接槽位已满',
  '协议拒绝',
  '拨号失败',
  '连接超时',
  '协商失败',
  '无回传结束',
  '最近首字节',
  '最近建连',
  '上行数据报',
  '回传数据报',
  '队列丢包',
  '已结束长连接',
  '最长已结束连接',
]

function sample(v, now) {
  const udp = v.network === 'udp'
  const latest = v.last_error && v.error_at && (
    <small>
      {t('最近异常')}
      {' · '}
      {t(reasons[v.last_error] || '未知')}
      {' · '}
      {stamp(v.error_at * 1000)}
    </small>
  )
  return (
    <div className="rh-sample" data-row-key={v.network ?? ''}>
      <div className="between">
        <strong>
          {v.network.toUpperCase()}
          {' · '}
          {t('实际业务')}
        </strong>
        {activity(v, now)}
        <small>{stamp(v.seen * 1000)}</small>
      </div>
      {deltaLine(v)}
      <div className="rh-metrics">
        {metric('当前活跃', v.active || 0)}
        {metric(udp ? '本机会话建立率' : '建连成功率', pct(v.ready, v.opened))}
        {metric('上行', size(v.up || 0))}
        {metric('回传', size(v.down || 0))}
        {metric('最近首字节', ms(v.first_us))}
        {metric('最近建连', ms(v.dial_us))}
      </div>
      {v.issue && notice(t(reasons[v.issue] || '未知'), 'bad')}
      {latest}
      <details className="rh-fold" data-rh-fold={textPart(v.id) + '-' + textPart(v.network)}>
        <summary>{t('连接与拒绝记录')}</summary>
        {details(
          numbers.flatMap((k, i) => {
            if ([2, 3, 4, 13, 14].includes(i) || (!udp && i >= 15 && i <= 17)) return []
            return [[t(labels[i]), k === 'longest_ms' ? ((v[k] || 0) / 1000).toFixed(1) + ' s' : v[k] || 0]]
          }),
        )}
        <small>
          {t('只统计成功写入的业务数据，队列丢包不代表公网丢包。未计量的长连接在结束时汇总剩余字节。')}
        </small>
      </details>
    </div>
  )
}

function runtime(rows, id) {
  if (!rows?.length) return ''
  const v = rows.at(-1),
    base = rows[0]
  const trend = (key, fmt = x => x) => (
    <span>
      {rows.length > 1 ? fmt(base[key] || 0) + ' → ' : ''}
      {fmt(v[key] || 0)}
    </span>
  )
  return (
    <details className="rh-fold" data-rh-fold={'host-' + textPart(id)}>
      <summary>{t('节点进程资源')}</summary>
      <small>
        {stamp(base.at * 1000)}
        {' → '}
        {stamp(v.at * 1000)}
      </small>
      {details([
        ['RSS', v.rss ? trend('rss', size) : '—'],
        [t('堆内存'), trend('heap', size)],
        ['FD', v.fds ? trend('fds') : '—'],
        ['Goroutines', trend('goroutines')],
        ['TCP', trend('tcp')],
        ['UDP', trend('udp')],
        [t('UDP 排队字节'), trend('udp_queue', size)],
      ])}
      <small>{t('比较连接回落前后的内存和文件描述符，持续增长时请复查。')}</small>
    </details>
  )
}

function hopState(h, leg, terminal, now) {
  if (!h.online) return ['管理连接离线', 'bad']
  if (h.pending || !h.applied) return ['监听尚未确认', 'warn']
  if (h.limit) return ['额度或期限暂停', 'bad']
  const recent = h.counters?.filter(v => now - v.seen < 90) || []
  const issue = recent.find(v => v.issue)?.issue
  if (issue) return [reasons[issue] || '有异常', 'bad']
  if (leg?.status === 'failed' || (leg?.attempts > 0 && !leg.received))
    return [terminal ? '落地连接失败' : '下一跳连接失败', 'bad']
  if (recent.some(v => v.last_error === 'acl' && v.error_at >= (v.last_reply || 0) && now - v.error_at < 90))
    return ['来源未获放行', 'warn']
  if (h.protocol === 'both') return ['按协议查看', 'muted']
  if (recent.some(v => v.last_reply && v.last_upload && now - v.last_reply < 90 && now - v.last_upload < 90))
    return ['近期有双向数据', 'ok']
  if (recent.some(v => v.last_upload && now - v.last_upload < 90)) return ['上行已到，待回传', 'warn']
  if (leg?.received) return ['仅确认 TCP 握手', 'muted']
  return [h.supported ? '已下发，待业务样本' : '仅有配置回执', 'muted']
}

function pathView(view, route, probe) {
  return (
    <>
      {' '}
      {locate(view)}
      <div className="rh-path">
        {view.hops.map((h, i) => {
          const leg =
            h.reverse || h.alternate ? null : probe?.steps?.find(s => s.node === h.node && !s.udp)?.result
          const terminal = i === route.listener_ids.length - 1 && !h.alternate
          const [label, tone] = hopState(h, leg, terminal, view.at)
          const dest = h.alternate || h.reverse ? '' : route.via?.[i] || route.target
          return (
            <article key={i} className="rh-step" data-row-key={h.id ?? ''}>
              <div className="between">
                <strong data-i18n-skip="">{name('nodes', h.node)}</strong>
                {status(t(label), tone)}
              </div>
              <small>
                {t(h.reverse ? '回连承载' : h.alternate ? '备选路径' : h.role === 'entry' ? '入口' : '中转')}
                {' · '}
                {h.driver}
                {' · '}
                {protocolName(h.protocol)}
                {' / '}
                {h.port}
                {' · '}
                {h.version || '—'}
              </small>
              {dest && (
                <div className="rh-dest">
                  {t(terminal ? '落地' : '下一跳')}
                  {' → '}
                  <code data-i18n-skip="">{dest}</code>{' '}
                </div>
              )}
              {leg && (
                <div className="rh-test between" data-tcp-result="">
                  <strong>{t('TCP 握手')}</strong>
                  {leg.attempts ? (
                    <b>
                      {leg.received || 0}
                      {' / '}
                      {leg.attempts} {leg.received ? Number(leg.average_ms || 0).toFixed(2) + ' ms' : ''}
                    </b>
                  ) : (
                    ''
                  )}
                  {leg.status === 'skipped'
                    ? status(t('已跳过'), 'muted')
                    : leg.status === 'failed'
                      ? status(t('失败'), 'bad')
                      : leg.received
                        ? status(
                            t(leg.received === leg.attempts ? '握手成功' : '部分成功'),
                            leg.received === leg.attempts ? 'ok' : 'warn',
                          )
                        : status(t('等待结果'), 'muted')}
                  {leg.error && <small>{t(leg.error)}</small>}
                </div>
              )}
              {!h.alternate && !h.reverse && udpResult(probe, h.node)}
              {h.applied && (
                <div className="rh-allow">
                  <b>{t('已生效来源')}</b>{' '}
                  <code data-i18n-skip="">
                    {h.group ? name('access_groups', h.group) : h.allowed?.join(' · ') || '—'}
                  </code>
                </div>
              )}
              {h.rejected && (
                <div data-rh-private="">
                  {notice(
                    <>
                      {' '}
                      {t('最近拒绝来源')} <strong data-i18n-skip="">{h.rejected}</strong>
                      {' · '}
                      {stamp(h.rejected_at * 1000)}
                    </>,
                    'warn',
                  )}
                </div>
              )}
              {h.shared && <small>{t('共享监听数据，不能作为单条线路账单。')}</small>}
              {(h.counters || []).map(v => sample(v, view.at))}
              {h.supported &&
                h.applied &&
                (h.protocol === 'both' ? ['tcp', 'udp'] : [h.protocol])
                  .filter(p => !h.counters?.some(c => c.network === p))
                  .map((p, index) => (
                    <small key={index}>
                      {p.toUpperCase()}
                      {' · '}
                      {t('等待业务流量')}
                    </small>
                  ))}
              {!h.supported && <small>{t('该节点或驱动尚未提供逐监听统计。')}</small>}
              {runtime(h.runtime, h.id)}
            </article>
          )
        })}
      </div>
      {view.sources?.length > 0 && (
        <div className="rh-sources">
          <h3>{t('中转来源 · 自动识别')}</h3>
          {view.sources.map(ixSource)}
        </div>
      )}
    </>
  )
}

// An explicit allowlist, not a scrubbed copy of the response. Never export
// labels, addresses, ACLs, target paths, probe text, tokens or credentials.
export function safeRouteReport(view, probe) {
  return {
    format: 'hopaxis-route-v1',
    at: view.at,
    revision: view.revision,
    hops: view.hops.map((h, i) => {
      const leg =
        h.reverse || h.alternate ? null : probe?.steps?.find(s => s.node === h.node && !s.udp)?.result
      return {
        step: i + 1,
        alternate: !!h.alternate,
        online: !!h.online,
        applied: !!h.applied,
        limited: !!h.limit,
        allowed_count: h.allowed?.length || 0,
        shared: !!h.shared,
        udp: h.alternate || h.reverse ? undefined : safeUDP(probe, h.node),
        check: leg
          ? {attempts: +leg.attempts || 0, received: +leg.received || 0, ms: +leg.average_ms || 0}
          : undefined,
        samples: (h.counters || []).map(r => ({
          protocol: r.network === 'tcp' ? 'tcp' : 'udp',
          issue: Object.hasOwn(reasons, r.issue) ? r.issue : null,
          delta: r.window
            ? Object.fromEntries(
                ['up', 'down', 'up_packets', 'down_packets', 'acl', 'dropped'].map(k => [
                  k,
                  Number(r.window[k]) || 0,
                ]),
              )
            : undefined,
          ...Object.fromEntries(numbers.map(k => [k, Number(r[k]) || 0])),
        })),
      }
    }),
  }
}
function download(view, probe) {
  const a = document.createElement('a')
  const data = JSON.stringify(safeRouteReport(view, probe), null, 2)
  a.href = URL.createObjectURL(new Blob([data], {type: 'application/json'}))
  a.download = 'hopaxis-diagnosis-' + view.at + '.json'
  a.click()
  setTimeout(() => URL.revokeObjectURL(a.href), 30000)
}

export async function showRouteHealth(id, preferred = '') {
  if (ui.state.staff) return
  const routes = ui.state.plan.routes.filter(x => x.service_id === id)
  if (!routes.length) throw new Error(t('请选择已开通的线路。'))
  let entry = routes.find(r => r.entry === preferred)?.entry || routes[0].entry
  const revision = ui.state.revision
  open({
    title: '线路诊断',
    wide: true,
    body: (
      <div id="route-health">
        <strong data-i18n-skip="">{name('services', id)}</strong>
        {select(
          t('入口'),
          'rh-entry',
          routes.map(r => [r.entry, name('nodes', r.entry) + ' · ' + r.endpoint]),
          entry,
        )}
        <div className="actions rh-actions">
          <button type="button" className="btn primary" data-rh="run">
            {t('一键诊断')}
          </button>
          <button type="button" className="btn" data-rh="refresh">
            {t('刷新数据')}
          </button>
          <button type="button" className="btn" data-rh="export">
            {t('导出脱敏报告')}
          </button>
        </div>
        <small>
          {t(
            '按线路协议检查主路径。自管节点之间测 UDP 回包，固定落地发送一个空数据报。请同时发起真实业务，观察各跳增量。',
          )}
        </small>
        <div className="rh-alert" role="status"></div>
        <details className="rh-fold rh-consent">
          <summary>{t('临时查看拒绝来源')}</summary>
          <p>{t('仅在当前管理员会话展示各节点最近一条拒绝 IP，60 秒后清除，不写入账单和导出文件。')}</p>
          <label className="check">
            <input type="checkbox" name="rh-consent" />
            <span>{t('我已获得查看来源地址的授权')}</span>
          </label>
          <div className="actions">
            <button type="button" className="btn small" data-rh="capture">
              {t('开始查看 60 秒')}
            </button>
            <button type="button" className="btn small" data-rh="stop">
              {t('停止并清除')}
            </button>
          </div>
        </details>
        <div className="rh-data"></div>
      </div>
    ),
  })
  const host = $('#route-health'),
    box = $('.rh-data', host),
    message = $('.rh-alert', host),
    choose = $('[name=rh-entry]', host)
  bindIXRetry(host, revision)
  const base = new Map()
  let snapshot,
    probe,
    timer,
    purge,
    expires = 0,
    busy = false,
    turn = 0
  const route = () => routes.find(r => r.entry === entry)
  const active = () => host.isConnected && ui.state?.revision === revision
  let allowCapture = false,
    deadline = 0
  const clearCapture = () => {
    allowCapture = false
    clearTimeout(purge)
    forgetPaint(box)
    for (const el of $$('[data-rh-private]', box)) el.remove()
    for (const h of snapshot?.hops || []) {
      delete h.rejected
      delete h.rejected_at
      delete h.capture_until
    }
    $('[name=rh-consent]', host).checked = false
  }
  const render = () => {
    if (!active() || !snapshot) return
    if (allowCapture && Date.now() >= deadline) clearCapture()
    const opened = new Set($$('details[open]', box).map(x => x.dataset.rhFold))
    const focus = document.activeElement?.closest('[data-rh-fold]')?.dataset.rhFold
    paint(box, pathView(snapshot, route(), probe))
    for (const el of $$('details', box))
      if (el.dataset.rhFold && opened.has(el.dataset.rhFold)) {
        el.open = true
        if (focus === el.dataset.rhFold && !document.activeElement?.closest('[data-rh-fold]'))
          $('summary', el)?.focus({preventScroll: true})
      }
    if (allowCapture) {
      const ends = snapshot.hops.map(h => h.capture_until).filter(Boolean)
      if (ends.length) deadline = Math.min(deadline, Date.now() + (Math.min(...ends) - snapshot.at) * 1000)
      clearTimeout(purge)
      purge = setTimeout(clearCapture, Math.max(0, deadline - Date.now()))
    }
  }
  const watch = async action =>
    request('/route-health/watch', {
      service: id,
      entry,
      revision,
      action,
      confirm: action === 'capture' && $('[name=rh-consent]', host).checked,
    })
  async function load(action) {
    if (action === 'stop') clearCapture()
    if (!active()) {
      clearCapture()
      return
    }
    if (busy) return
    if (action === 'export') {
      if (snapshot) download(snapshot, probe)
      return
    }
    const token = ++turn,
      manual = action !== 'poll'
    const pending = () => active() && token === turn
    clearTimeout(timer)
    if (manual) {
      busy = choose.disabled = true
      for (const btn of $$('[data-rh]', host)) btn.disabled = true
    }
    try {
      if (action !== 'poll') emptyRegion(message)
      if (action === 'capture' && !$('[name=rh-consent]', host).checked) throw new Error(t('请先确认授权。'))
      if (['run', 'capture', 'stop'].includes(action)) {
        if (action === 'capture') deadline = Date.now() + 60000
        await watch(action === 'run' ? 'watch' : action)
        if (action === 'capture') {
          allowCapture = true
          clearTimeout(purge)
          purge = setTimeout(clearCapture, Math.max(0, deadline - Date.now()))
        }
        if (action === 'stop') {
          expires = 0
          $('[name=rh-consent]', host).checked = false
        } else expires = Date.now() + 60000
      }
      const view = await request(
        '/route-health?service=' + encodeURIComponent(id) + '&entry=' + encodeURIComponent(entry),
      )
      if (!pending()) return
      if (view.revision !== revision) throw new Error(t('配置已有更新，请刷新后重新查看。'))
      if (action === 'run') base.clear()
      collectDeltas(view, base)
      snapshot = view
      if (!allowCapture)
        for (const h of snapshot.hops) {
          delete h.rejected
          delete h.rejected_at
          delete h.capture_until
        }
      if (action === 'run') {
        probe = null
        render()
        if (view.observe) {
          probe = await request('/observe/tests', {kind: 'diagnose', service_id: id, entry, revision})
        } else mountRegion(message, notice(t('未启用监控，当前仅查看实际业务流量。')))
      } else if (probe && !probe.finished) {
        const rows = await request('/observe/tests?live=' + encodeURIComponent(probe.id))
        if (!pending()) return
        probe = rows.find(r => r.id === probe.id) || probe
      }
      if (!pending()) return
      if (probe)
        paint(
          message,
          notice(t(probe.finished ? '分段检查已完成，请结合业务回传判断。' : '正在按线路协议检查各段…')),
        )
      if (action === 'capture') mountRegion(message, notice(t('已申请查看，请在一分钟内重试连接。')))
      render()
    } catch (e) {
      if (pending()) mountRegion(message, notice(e.message, 'bad'))
    } finally {
      if (manual) {
        busy = choose.disabled = false
        for (const btn of $$('[data-rh]', host)) btn.disabled = false
      }
      if (pending() && expires > Date.now())
        timer = setTimeout(() => load('poll'), probe && !probe.finished ? 1800 : 4000)
    }
  }
  choose.onchange = () => {
    clearCapture()
    entry = choose.value
    probe = snapshot = null
    expires = 0
    base.clear()
    clearTimeout(purge)
    emptyRegion(box)
    $('[name=rh-consent]', host).checked = false
    load('refresh')
  }
  host.addEventListener('click', e => {
    const action = e.target.closest('[data-rh]')?.dataset.rh
    if (action) load(action)
  })
  await load('refresh')
}
