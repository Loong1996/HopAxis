import {input, select, check, size, details, notice, stamp, button, makeID} from './ui.js'
import {ui, name, node as nodeStatus, rate, pauses, reports} from './state.js'
export {pauseSummary} from './state.js'

const directions = {total: '上传与下载合计', upload: '仅上传', download: '仅下载', max: '较大方向'}
const cycles = {never: '不重置', daily: '每天', weekly: '每周一', monthly: '每月'}
const count = {type: 'number', min: '0', max: '36864', step: '1', inputMode: 'numeric', placeholder: '不限'}
const bandwidth = {type: 'number', min: '0', max: '1000000', step: '1', inputMode: 'numeric'}
const seconds = {type: 'number', min: '1', max: '86400', step: '1', inputMode: 'numeric'}
const nicDirections = {tx: '发送 (TX)', rx: '接收 (RX)', max: '较大方向'}
const nicStates = {
  sampling: '正在采样',
  normal: '常态上限',
  reducing: '逐步降速',
  limited: '临时限速',
  recovering: '逐步恢复',
  degraded: '采样异常，保护限速',
}
const nicName = /^[A-Za-z0-9_][A-Za-z0-9_.:-]{0,14}$/u
function nicFields(item, d) {
  const status = nodeStatus(item.id)
  const names = new Set((status.interfaces || []).filter(n => n !== 'lo' && nicName.test(n)))
  const missing = d.interface && !names.has(d.interface)
  // Keep an existing selection when offline or after an interface disappears.
  if (d.interface) names.add(d.interface)
  const options = [['', '转发载荷（各方向独立）'], ...[...names].map(n => [n, n])]
  return (
    <details className="fold" open={!!d.interface}>
      <summary>网卡反馈与突发抑制</summary>
      <p>请选择实际出口网卡。网卡流量包含其他进程，限速只作用于本节点的受管转发。</p>
      <div className="fields">
        {select('采样来源', 'limit_interface', options, d.interface || '')}
        {select('采样方向', 'direction', Object.entries(nicDirections), d.direction || 'tx')}
        {input('突发时间（毫秒）', 'burst_ms', d.burst_ms || '', {
          type: 'number',
          min: '1',
          max: '100',
          step: '1',
          inputMode: 'numeric',
          placeholder: '5',
        })}
        {input('每步调节量 (Mbit/s)', 'step_mbps', d.step_mbps || '', {
          type: 'number',
          min: '1',
          max: '1000000',
          step: '1',
          inputMode: 'numeric',
          placeholder: '自动分四步',
        })}
      </div>
      <small>
        选中网卡后，双向转发从启动起共享触发值作为上限。触发后每秒降一步，解除后逐步恢复。采样异常时直接使用临时上限。
      </small>
      <small>突发容量至少为 1500 字节，超过可用容量的 UDP 包会整包丢弃。</small>
      {!status.drivers?.includes('nic-limit-v1') ? (
        <small>请先接入支持网卡反馈的 Linux Node。</small>
      ) : (
        (missing || !names.size) && <small>未检测到可用的反馈网卡，请核对节点上报。</small>
      )}
    </details>
  )
}
function localTime(text) {
  if (!text) return ''
  const dt = new Date(text)
  if (!Number.isFinite(+dt)) return ''
  return new Date(+dt - dt.getTimezoneOffset() * 60000).toISOString().slice(0, 19)
}

export function limitFields(item, kind) {
  const rule = item.limits || {}
  const shared = item.shared_quota || {}
  const d = rule.dynamic || {}
  const node = kind === 'nodes'
  return (
    <details className="fold">
      <summary>{node ? '动态限速与连接限制' : '额度、有效期与连接限制'}</summary>
      <p>
        {node ? '本机所有入口共享连接和 IP 名额。' : '每个入口单独执行。'}TCP 和 UDP 会话共用名额，留空或填 0
        不限制。
      </p>
      <div className="fields">
        {input('同时在线 IP 数', 'limit_ips', rule.max_ips || '', count)}
        {input('最大连接数', 'limit_connections', rule.max_connections || '', count)}
      </div>
      {node ? (
        <>
          {' '}
          {check(
            '启用动态限速',
            'limit_dynamic',
            !!rule.dynamic,
            '默认按转发载荷分别统计上传和下载，也可选用网卡反馈。固定限速仍生效。',
          )}
          <div className="fields">
            {input('触发值 (Mbit/s)', 'trigger_mbps', d.trigger_mbps ?? 800, bandwidth)}
            {input('触发窗口（秒）', 'trigger_seconds', d.trigger_seconds ?? 60, seconds)}
            {input('临时上限 (Mbit/s)', 'limit_mbps', d.limit_mbps ?? 600, bandwidth)}
            {input('解除值 (Mbit/s)', 'release_mbps', d.release_mbps ?? 400, bandwidth)}
            {input('解除窗口（秒）', 'release_seconds', d.release_seconds ?? 180, seconds)}
          </div>
          <small>窗口平均速率达到触发值时限速，降至解除值后恢复。请为协议开销和其他进程预留余量。</small>
          {nicFields(item, d)}
          <h4 data-i18n="">按协议拒绝新连接</h4>
          <div className="checks">
            {check('HTTP', 'block_http', rule.block_http)}
            {check('SOCKS', 'block_socks', rule.block_socks)}
            {check('TLS', 'block_tls', rule.block_tls)}
          </div>
          {check(
            '同时检查首次应答',
            'inspect_reply',
            rule.inspect_reply,
            '识别落地返回的 HTTP、TLS 或 SOCKS 应答后断开。此时请求可能已经送达落地。',
          )}
          {input('握手检查窗口（毫秒）', 'handshake_ms', rule.handshake_ms || '', {
            type: 'number',
            min: '100',
            max: '3000',
            inputMode: 'numeric',
            placeholder: '650',
          })}
          {notice(
            '仅适用于用户态 TCP 入口。每个方向检查最多 8 KiB，默认等待 650 毫秒。证据不足时放行，不保存内容。',
          )}
        </>
      ) : (
        <>
          {' '}
          {input(
            '到期时间（浏览器本地时区）',
            'limit_expiry',
            localTime(rule.expires_at),
            {type: 'datetime-local', step: '1'},
            '留空表示永久有效。到期后暂停本条线路的入口，保留监听端口。',
          )}
          <div className="fields">
            {input(
              '每个入口的额度 (GiB)',
              'limit_quota',
              rule.quota_bytes ? rule.quota_bytes / 2 ** 30 : '',
              {
                type: 'number',
                min: '0',
                step: 'any',
                inputMode: 'decimal',
                placeholder: '不限',
              },
            )}
            {input('计量倍率', 'limit_weight', (rule.multiplier_milli || 1000) / 1000, {
              type: 'number',
              min: '0.001',
              max: '1000',
              step: '0.001',
              inputMode: 'decimal',
            })}
            {select('额度计量方向', 'limit_direction', Object.entries(directions), rule.direction || 'total')}
            {select('重置周期 (UTC)', 'limit_cycle', Object.entries(cycles), rule.reset || 'never')}
            {input(
              '每月重置日',
              'limit_day',
              rule.reset_day || 1,
              {type: 'number', min: '1', max: '31', step: '1', inputMode: 'numeric'},
              '只在按月重置时生效。',
            )}
          </div>
          <small>
            填入额度后才按倍率、方向和周期计量。达到额度时暂停该入口直至额度恢复，不影响同一 IX
            上的其他线路。用量预警单独设置。
          </small>
          <details className="fold" open={!!shared.quota_bytes}>
            <summary data-i18n="">跨入口共享总额度</summary>
            {notice(
              '要求开启入口计量。各入口只能使用已分配的份额，离线时不会透支，额度耗尽后只暂停这条线路。',
            )}
            <div className="fields">
              {input('共享总量 (GiB)', 'shared_gib', shared.quota_bytes ? shared.quota_bytes / 2 ** 30 : '', {
                type: 'number',
                min: '0',
                step: 'any',
                placeholder: '不限',
              })}
              {input('共享倍率', 'shared_weight', (shared.multiplier_milli || 1000) / 1000, {
                type: 'number',
                min: '0.001',
                max: '1000',
                step: '0.001',
              })}
              {select(
                '共享方向',
                'shared_direction',
                Object.entries(directions),
                shared.direction || 'total',
              )}
              {select('共享周期 (UTC)', 'shared_reset', Object.entries(cycles), shared.reset || 'never')}
              {input('每月重置日', 'shared_day', shared.reset_day || 1, {
                type: 'number',
                min: '1',
                max: '31',
                step: '1',
              })}
              {input('共享额度到期', 'shared_expires', localTime(shared.expires_at), {
                type: 'datetime-local',
                step: '1',
              })}
            </div>
            <input type="hidden" name="shared_epoch" defaultValue={(shared.epoch || '') ?? ''} />
            {shared.quota_bytes &&
              check(
                '确认重置这条线路的共享额度',
                'shared_new',
                false,
                '仅变更额度周期或倍率时需要新基线。已入账流量、账户及套餐额度不受影响。',
              )}
          </details>
        </>
      )}
    </details>
  )
}
export function readSharedQuota(data) {
  const amount = Number(data.get('shared_gib') || 0)
  if (!amount) return undefined
  const quota_bytes = Math.round(amount * 2 ** 30)
  if (!Number.isSafeInteger(quota_bytes) || quota_bytes < 1) throw new Error('请输入有效的流量额度。')
  const policy = {
    quota_bytes,
    direction: data.get('shared_direction') || 'total',
    multiplier_milli: Math.round(Number(data.get('shared_weight') || 1) * 1000),
    reset: data.get('shared_reset') || 'never',
  }
  if (policy.reset === 'monthly') policy.reset_day = Number(data.get('shared_day') || 1)
  if (data.get('shared_expires')) policy.expires_at = new Date(data.get('shared_expires')).toISOString()
  if (data.has('shared_new')) policy.epoch = makeID('reset')
  else if (data.get('shared_epoch')) policy.epoch = data.get('shared_epoch')
  return policy
}
export function readLimits(data, kind) {
  const values = {}
  function positive(name, def = 0) {
    const raw = data.get(name)
    const n = raw === '' || raw == null ? def : Number(raw)
    if (!Number.isSafeInteger(n) || n < 0) throw new Error('连接数、限速值及观察时间必须是非负整数。')
    return n
  }
  const ips = positive('limit_ips'),
    conns = positive('limit_connections')
  if (ips) values.max_ips = ips
  if (conns) values.max_connections = conns
  if (kind === 'nodes')
    for (const key of ['block_http', 'block_socks', 'block_tls']) if (data.has(key)) values[key] = true
  if (kind === 'nodes') {
    if (data.has('inspect_reply')) values.inspect_reply = true
    const ms = positive('handshake_ms')
    if (ms) values.handshake_ms = ms
    if ((values.inspect_reply || ms) && !(values.block_http || values.block_socks || values.block_tls))
      throw new Error('请先选择要拦截的协议。')
    if (ms && (ms < 100 || ms > 3000)) throw new Error('握手检查窗口须为 100–3000 毫秒。')
  }
  if (kind === 'nodes' && data.has('limit_dynamic')) {
    const d = {}
    for (const k of ['trigger_mbps', 'limit_mbps', 'release_mbps', 'trigger_seconds', 'release_seconds'])
      d[k] = positive(k)
    if (!(d.trigger_mbps <= 1000000 && d.trigger_mbps > d.limit_mbps && d.limit_mbps > d.release_mbps))
      throw new Error('动态限速要求触发值高于临时上限，临时上限高于解除值，触发值不得超过 1000000 Mbit/s。')
    if (!d.trigger_seconds || !d.release_seconds || Math.max(d.trigger_seconds, d.release_seconds) > 86400)
      throw new Error('触发和解除窗口须在 1–86400 秒之间。')
    const source = data.get('limit_interface')
    if (source) {
      if (source === 'lo' || !nicName.test(source)) throw new Error('请选择一张有效的非回环网卡。')
      d.interface = source
      d.direction = data.get('direction') || 'tx'
      if (!Object.hasOwn(nicDirections, d.direction)) throw new Error('请选择有效的采样方向。')
      const burst = positive('burst_ms'),
        step = positive('step_mbps')
      if (burst > 100) throw new Error('突发时间不得超过 100 毫秒。')
      if (step > d.trigger_mbps - d.limit_mbps) throw new Error('每步调节量不得超过触发值与临时上限之差。')
      if (burst) d.burst_ms = burst
      if (step) d.step_mbps = step
    }
    values.dynamic = d
  }
  if (kind === 'services') {
    const expires = data.get('limit_expiry')
    if (expires) values.expires_at = new Date(expires).toISOString()
    const gib = Number(data.get('limit_quota') || 0)
    if (gib) {
      const quota = Math.round(gib * 2 ** 30)
      if (!Number.isSafeInteger(quota) || quota < 1) throw new Error('请输入有效的流量额度。')
      values.quota_bytes = quota
      values.multiplier_milli = Math.round(Number(data.get('limit_weight') || 1) * 1000)
      values.direction = data.get('limit_direction') || 'total'
      values.reset = data.get('limit_cycle') || 'never'
      if (values.reset === 'monthly') values.reset_day = positive('limit_day', 1)
    }
  }
  return Object.keys(values).length ? values : undefined
}

function nicStatus(d, status) {
  const report = status?.limits?.nic
  const current =
    status?.online && report?.interface === d.interface && report.direction === (d.direction || 'tx')
  const rows = [
    [
      '反馈网卡',
      <>
        {' '}
        {d.interface}
        {' · '}
        <span data-i18n="">{nicDirections[d.direction || 'tx']}</span>
      </>,
    ],
    ['动态限速', d.trigger_mbps + ' → ' + d.limit_mbps + ' Mbit/s'],
    ['触发窗口', '≥ ' + d.trigger_mbps + ' Mbit/s · ' + d.trigger_seconds + ' s'],
    ['解除窗口', '≤ ' + d.release_mbps + ' Mbit/s · ' + d.release_seconds + ' s'],
    ['每步调节量', (d.step_mbps || Math.ceil((d.trigger_mbps - d.limit_mbps) / 4)) + ' Mbit/s'],
    ['突发时间', (d.burst_ms || 5) + ' ms'],
    ['限速状态', <span data-i18n="">{(current && nicStates[report.state]) || '待上报'}</span>],
  ]
  if (current) {
    rows.push(['当前共享上限', report.cap_mbps + ' Mbit/s'], ['突发容量', size(report.burst_bytes)])
    if (report.state !== 'sampling' && !report.error)
      rows.push(['最近采样', 'TX ' + rate(report.tx_rate) + ' · RX ' + rate(report.rx_rate)])
    if (report.error) rows.push(['采样异常', notice(<span data-i18n="">{report.error}</span>, 'bad')])
  }
  return rows
}
export function limitStatus(kind, item) {
  const l = item.limits || {}
  if (!item.limits && !item.shared_quota && !item.grant_quota) return ''
  const entries = []
  if (l.max_ips) entries.push(['同时在线 IP 数上限', l.max_ips])
  if (l.max_connections) entries.push(['连接数上限', l.max_connections])
  if (kind === 'nodes') {
    const status = ui.state.nodes.find(n => n.id === item.id)
    const report = status?.limits
    if (l.dynamic?.interface) {
      entries.push(...nicStatus(l.dynamic, status))
    } else if (l.dynamic) {
      const d = l.dynamic
      entries.push([
        '动态限速',
        '平均 ' +
          d.trigger_seconds +
          ' 秒达 ' +
          d.trigger_mbps +
          ' Mbit/s 后限制到 ' +
          d.limit_mbps +
          ' Mbit/s，' +
          d.release_seconds +
          ' 秒内平均不超过 ' +
          d.release_mbps +
          ' Mbit/s 后恢复',
      ])
      const active = [report?.upload_limited ? '上传' : '', report?.download_limited ? '下载' : ''].filter(
        Boolean,
      )
      entries.push([
        '限速状态',
        !status?.online || !report ? '待上报' : active.length ? active.join('、') + '已触发' : '未触发',
      ])
    }
    if (l.block_http || l.block_socks || l.block_tls) {
      const selected = [l.block_http && 'HTTP', l.block_socks && 'SOCKS', l.block_tls && 'TLS'].filter(
        Boolean,
      )
      entries.push(
        ['按协议拒绝新连接', selected.join(' · ')],
        ['握手检查窗口（毫秒）', l.handshake_ms || 650],
      )
      if (l.inspect_reply) entries.push(['首次应答拦截', report ? String(report.reply_denied || 0) : '—'])
      if (report)
        entries.push(
          [
            '本次进程累计拒绝',
            'HTTP ' +
              (report.http_denied || 0) +
              ' · SOCKS ' +
              (report.socks_denied || 0) +
              ' · TLS ' +
              (report.tls_denied || 0),
          ],
          ['未完整识别', String(report.unclassified || 0)],
        )
    }
    if (report && (l.max_ips || l.max_connections))
      entries.push(['最近上报', report.connections + ' 个连接，' + report.ips + ' 个 IP'])
    return (
      <>
        {' '}
        {details(entries)}
        {report?.error && notice(report.error, 'bad')}
      </>
    )
  }
  if (l.expires_at) entries.push(['到期时间', stamp(l.expires_at)])
  if (l.quota_bytes)
    entries.push([
      '各入口额度',
      size(l.quota_bytes) +
        ' · ' +
        directions[l.direction || 'total'] +
        ' × ' +
        (l.multiplier_milli || 1000) / 1000 +
        ' · ' +
        cycles[l.reset || 'never'] +
        (l.reset === 'monthly' ? (l.reset_day || 1) + ' 日' : ''),
    ])
  if (item.shared_quota) entries.push(['跨入口共享总额度', size(item.shared_quota.quota_bytes)])
  if (item.grant_quota) entries.push(['授权共享总量', size(item.grant_quota.quota_bytes)])
  const rows = reports(item)
  for (const {node, entry} of rows) {
    const text = [
      !node.online ? '最近上报' : '',
      pauses[entry.paused],
      l.quota_bytes ? '已计 ' + size(entry.used_bytes) : '',
      l.max_connections || l.max_ips ? entry.connections + ' 个连接，' + entry.ips + ' 个 IP' : '',
      entry.next_reset ? '下次重置 ' + stamp(entry.next_reset) : '',
    ].filter(Boolean)
    entries.push([name('nodes', node.id), text.join(' · ') || '正常'])
  }
  return (
    <details className="fold">
      <summary>额度、到期与连接状态</summary>
      {details(entries)}
      {(item.shared_quota || item.grant_quota) &&
        !ui.state.staff &&
        button('shared-budget', '查看份额与核销', 'gauge', 'small', item.id)}
    </details>
  )
}
