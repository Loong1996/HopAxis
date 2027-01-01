import {status, size} from './ui.js'
import {t} from './i18n.js'
import {name} from './state.js'

// Compare only samples from the same listener lifetime. Never treat a reset
// or the first historical report after opening a dialog as live traffic.
export function collectDeltas(view, base) {
  for (const h of view.hops) {
    for (const v of h.counters || []) {
      const key = JSON.stringify([h.node, h.id, v.network])
      const old = base.get(key)
      if (old && old.epoch === v.epoch) {
        const diff = {}
        for (const k of [
          'up',
          'down',
          'up_packets',
          'down_packets',
          'acl',
          'dropped',
          'dial',
          'limited',
          'setup',
          'timeouts',
        ]) {
          diff[k] = Math.max(0, (v[k] || 0) - (old[k] || 0))
        }
        v.window = diff
      } else base.set(key, v)
    }
  }
}

export function activity(v, now) {
  if (v.issue) return status(t('持续异常'), 'bad')
  if (!v.seen || now - v.seen >= 90) return status(t('暂无近期样本'), 'muted')
  const d = v.window
  if (d?.acl) return status(t('来源未获放行'), 'warn')
  if (d?.limited) return status(t('额度或连接数受限'), 'warn')
  if (d?.dial || d?.timeouts) return status(t('下一跳连接失败'), 'bad')
  if (d?.dropped) return status(t('队列丢包'), 'warn')
  if (d?.up && d.down) return status(t('本次有回传'), 'ok')
  if (d?.up) return status(t('上行已到，待回传'), 'warn')
  if (v.last_reply && v.last_upload && now - v.last_reply < 90 && now - v.last_upload < 90)
    return status(t('近期有双向数据'), 'ok')
  if (v.last_upload && now - v.last_upload < 90) return status(t('上行已到，待回传'), 'warn')
  return status(t('等待业务流量'), 'muted')
}

const elapsed = n => (Number.isFinite(n) ? Number(n).toFixed(2) + ' ms' : '—')
const loss = (sent, received) =>
  sent > 0 && received != null && received <= sent ? (((sent - received) * 100) / sent).toFixed(1) + '%' : '—'
const count = (n, total) => (total > 0 && n != null && n <= total ? n + ' / ' + total : '—')
const value = (label, v) => (
  <div>
    <small>{t(label)}</small>
    <strong>{v}</strong>
  </div>
)
export function udpSteps(probe, node) {
  const steps = probe?.steps || []
  const send = steps.find(s => s.node === node && (s.udp === 'send' || s.udp === 'target'))
  return {
    send,
    rx:
      send?.udp === 'send'
        ? steps.find(s => s.udp === 'receive' && s.node === send.target && s.target === node)
        : null,
  }
}

export function udpResult(probe, node) {
  const {send, rx} = udpSteps(probe, node)
  if (!send) return ''
  const target = send.udp === 'target'
  const out = send.result,
    m = out.datagram,
    back = rx?.result?.datagram
  let label = '等待测量',
    tone = 'muted'
  if (out.status === 'skipped' || out.status === 'failed' || rx?.result?.status === 'failed') {
    label = '未完成测量'
    tone = 'warn'
  } else if (m?.verdict === 'reply') {
    const partial = !target && (m.received < m.sent || (back && back.received < m.sent))
    label = target ? '确认可达' : partial ? '部分回包' : '双向可达'
    tone = partial ? 'warn' : 'ok'
  } else if (m?.verdict === 'refused') {
    label = '明确拒绝'
    tone = 'bad'
  } else if (m?.verdict === 'silent') {
    label = back?.received ? '对端已收，回传未到' : '无响应，无法判断'
    tone = 'warn'
  }
  const error = rx?.result?.error || out.error
  return (
    <div className="rh-test" data-udp-result={send.udp ?? ''}>
      <div className="between">
        <strong>{t(target ? '落地 UDP' : '相邻节点 UDP')}</strong>
        {status(t(label), tone)}
      </div>
      {error && <small>{t(error)}</small>}
      {m && (
        <div className="rh-measures">
          {value('往返延迟', m.received ? elapsed(m.rtt_ms || 0) : '—')}
          {target ? (
            value('收到回应', count(m.received, m.sent))
          ) : (
            <>
              {' '}
              {value('上行到达', count(back?.received, m.sent))}
              {value('回传到达', count(m.received, back?.sent))}
              {value('往返丢包率', loss(m.sent, m.received))}
              {value('上行丢包率', loss(m.sent, back?.received))}
              {value('回传丢包率', loss(back?.sent, m.received))}
              {value('上行抖动', back?.received > 1 ? elapsed(back.jitter_ms || 0) : '—')}
              {value('回传抖动', m.received > 1 ? elapsed(m.jitter_ms || 0) : '—')}
            </>
          )}
        </div>
      )}
      <small>
        {t(
          target
            ? '仅检查 UDP 端口响应。加密服务可能忽略空包，请核对实际业务回传。'
            : '临时测速端口的测量结果，业务端口请看下方实际流量。',
        )}
      </small>
    </div>
  )
}
export function safeUDP(probe, node) {
  const {send, rx} = udpSteps(probe, node)
  if (!send) return undefined
  function safe(r) {
    if (!r) return undefined
    const m = r.datagram
    const value = n => (Number.isFinite(n) ? n : undefined)
    return {
      status: ['pending', 'ready', 'skipped', 'done', 'failed'].includes(r.status) ? r.status : undefined,
      verdict: ['reply', 'silent', 'refused'].includes(m?.verdict) ? m.verdict : undefined,
      sent: value(m?.sent),
      received: value(m?.received),
      rtt_ms: value(m?.rtt_ms),
      jitter_ms: value(m?.jitter_ms),
    }
  }
  return {type: send.udp, out: safe(send.result), back: safe(rx?.result)}
}
export function deltaLine(v) {
  const w = v.window
  if (!w) return ''
  const packets = n =>
    v.network === 'udp' ? (
      <>
        {' '}
        {' · '}
        {n} {t('包')}
      </>
    ) : (
      ''
    )
  return (
    <div className="rh-window">
      <span>{t('本次业务增量')}</span>
      <b>
        {'↑ '}
        {size(w.up)}
        {packets(w.up_packets)}
      </b>
      <b>
        {'↓ '}
        {size(w.down)}
        {packets(w.down_packets)}
      </b>
      {w.acl > 0 && (
        <b className="warn">
          {t('来源拒绝')}
          {' +'}
          {w.acl}
        </b>
      )}
      {w.dropped > 0 && (
        <b className="warn">
          {t('队列丢包')}
          {' +'}
          {w.dropped}
        </b>
      )}
    </div>
  )
}

export function locate(view) {
  const hops = view.hops.filter(h => !h.alternate && !h.reverse)
  if (!hops.length) return ''
  const stats = []
  for (const network of ['tcp', 'udp']) {
    const rows = hops.map(h => h.counters?.find(x => x.network === network)?.window)
    if (!rows.some(Boolean)) continue
    let label = '等待业务流量',
      tone = 'muted',
      at = -1
    for (let i = 0; i < rows.length; i++) {
      const r = rows[i]
      if (!r) continue
      const reason = r.acl
        ? '来源未获放行'
        : r.limited
          ? '额度或连接数受限'
          : r.dial || r.timeouts
            ? '下一跳连接失败'
            : r.setup
              ? '传输协商失败'
              : r.dropped
                ? '队列丢包'
                : ''
      if (reason) {
        label = reason
        tone = 'warn'
        at = i
        break
      }
    }
    if (at < 0 && rows.some(r => r?.up)) {
      at = rows.findIndex(r => !r?.up)
      if (at >= 0) {
        label = rows[at] ? '尚未见到该跳上行' : '缺少该跳的业务样本'
        tone = rows[at] ? 'warn' : 'muted'
      } else {
        at = rows.reduce((k, r, i) => (r.down ? k : i), -1)
        if (at >= 0) {
          label = at === rows.length - 1 ? '落地暂未回传' : '该跳暂未见回传'
          tone = 'warn'
        } else {
          label = '各跳均有回传'
          tone = 'ok'
        }
      }
    }
    stats.push(
      <div className="between">
        <strong>
          {network.toUpperCase()}
          {' · '}
          {t('实际业务')}
        </strong>
        {at >= 0 && (
          <span className="rh-locus" data-i18n-skip="">
            {name('nodes', hops[at].node)}
          </span>
        )}
        {status(t(label), tone)}
      </div>,
    )
  }
  return stats.length ? (
    <div className="rh-overview">
      {stats}
      <small>{t('按本次各跳新增流量定位。共享监听可能含其他线路，采样时间可能不同。')}</small>
    </div>
  ) : (
    ''
  )
}
