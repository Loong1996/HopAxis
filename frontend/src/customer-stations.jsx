import {mountRegion, appendRegion} from './react-root.js'
import {$, input, select, status, notice, button, stamp, makeID, size} from './ui.js'
import {request} from './localized-request.js'
import {copy} from './sheet.js'
import {t} from './i18n.js'
import {english} from './i18n-en.js'
import {healthResult, healthState} from './health-labels.js'

Object.assign(english, {
  独立测试台: 'Network test stations',
  '没有单独获授权的测试主机。转发权限不会自动开放独立测试。':
    'No test host has been granted. Forwarding access does not enable independent tests.',
  选择测试主机: 'Test host',
  可用目标: 'Approved targets',
  '目标 IP 或域名': 'Target IP or name',
  开始检测: 'Run test',
  停止检测: 'Stop test',
  检测方式: 'Method',
  '仅使用下列获准的 IP 或域名。域名固定连接对应 IP，不查询 DNS。':
    'Use a listed IP or name. Names use pinned addresses without DNS lookups.',
  '请填写已批准的单个目标。': 'Enter one approved target.',
  本机缺少检测工具: 'Tool missing on this host',
  近期检测: 'Recent tests',
  等待检测上报: 'Waiting for results',
  测试主机离线: 'Test host offline',
  '逐跳结果已隐藏中间主机地址。': 'Intermediate hop addresses have been removed.',
  '已收 / 已发': 'Received / sent',
  平均延迟: 'Mean latency',
  丢包: 'Loss',
  波动: 'Variation',
  跳数: 'Hop',
  无法判断: 'Unknown',
  已停止: 'Stopped',
  外部客户端测速: 'External client speed tests',
  客户端到本机: 'Client to host',
  '启动 iperf3': 'Start iperf3',
  获准客户端: 'Approved client',
  复制客户端命令: 'Copy client command',
  '仅允许绑定来源的一次 TCP 测速。会话到期、撤权或手动停止会自动关闭端口。':
    'One TCP test from the approved source. The port closes on expiry, revocation or stop.',
  '已监听，等待客户端': 'Listening for the client',
  字节上限: 'Byte budget',
  速率上限: 'Rate cap',
  截止时间: 'Expires',
  端口冲突: 'Port in use',
  进程退出异常: 'Unexpected process exit',
  超出测速预算: 'Speed test budget exceeded',
  '客户到主机的直连测速，不经过业务隧道。':
    'This client-to-host test does not traverse the forwarding tunnel.',
  测试中: 'Testing',
  测速已完成: 'Speed test complete',
  执行失败: 'Failed',
  单一客户端已占用此端口: 'One client is already using this port',
})
const api = '/portal/network-tests'
function selectedTarget(station, name) {
  const address = Object.hasOwn(station.domains || {}, name) ? station.domains[name] : name
  return station.targets.find(v => v.address === address)
}
const labels = {ping: 'Ping', tcping: 'TCPing', traceroute: 'Traceroute', mtr: 'MTR', iperf3: 'iperf3'}
const running = v => v && ['queued', 'issued', 'running'].includes(v.result.state)
const ms = n => Number(n).toFixed(2) + ' ms'
let session, poll
function hops(r) {
  const rows = r.hops || []
  if (!rows.length) return ''
  return (
    <>
      {' '}
      <div className="net-hop-table">
        <table>
          <thead>
            <tr>
              <th data-i18n="">跳数</th>
              <th data-i18n="">已收 / 已发</th>
              <th data-i18n="">平均延迟</th>
              <th data-i18n="">丢包</th>
              <th data-i18n="">波动</th>
            </tr>
          </thead>
          <tbody>
            {rows.map((h, indexInList) => (
              <tr key={indexInList}>
                <td>{h.index}</td>
                <td>
                  {h.received}
                  {' / '}
                  {h.sent}
                </td>
                <td>{h.received ? ms(h.average_ms) : '—'}</td>
                <td>{((100 * (h.sent - h.received)) / h.sent).toFixed(1)}%</td>
                <td>{h.received > 1 ? ms(h.jitter_ms) : '—'}</td>
              </tr>
            ))}
          </tbody>
        </table>
      </div>
      {rows.length > 1 && <small data-i18n="">逐跳结果已隐藏中间主机地址。</small>}
    </>
  )
}
function speedCommand(p) {
  if (!p || !/^[a-f0-9:.]+$/.test(p.address) || !Number.isInteger(p.port)) return ''
  const rate = Math.max(1, Math.min(p.mbps, Math.floor(p.mib * 3)))
  return (
    'iperf3 ' +
    (p.address.includes(':') ? '-6' : '-4') +
    ' -c ' +
    p.address +
    ' -p ' +
    p.port +
    ' -P 1 -t 2 -l 16K -b ' +
    rate +
    'M'
  )
}
function speedResult(v, station) {
  const r = v.result,
    p = station.clients?.find(c => c.id === v.client)?.permit
  const notes = {
    running: '测试中',
    conflict: '端口冲突',
    process: '进程退出异常',
    budget: '超出测速预算',
    limit: '超出测速预算',
    reachable: '测速已完成',
    listening: '已监听，等待客户端',
  }
  return (
    <>
      {' '}
      <p>{notes[r.code] ? t(notes[r.code]) : healthResult(r)}</p>
      {running(v) && p && (
        <small>
          {'指定来源 '}
          {p.client}
          {' → '}
          {p.address}
          {' · TCP '}
          {p.port}
          {' · 截止 '}
          {stamp(v.expires * 1000)}
        </small>
      )}
      {r.bytes > 0 && (
        <strong>
          {size(r.bytes)}
          {' · '}
          {r.duration_ms}
          {' ms · '}
          {r.duration_ms ? ((r.bytes * 8) / r.duration_ms / 1000).toFixed(2) : '—'}
          {' Mbit/s'}
        </strong>
      )}
      {running(v) && r.code === 'listening' && p && (
        <>
          {' '}
          <code id="net-client-command" translate="no">
            {speedCommand(p)}
          </code>
          <div className="between">
            {button('station-copy', '复制客户端命令', 'copy', 'small', v.id)}
            <small>
              {t('截止时间')} {stamp(v.expires * 1000)}
            </small>
          </div>
        </>
      )}
    </>
  )
}
function report(s, item) {
  const host = s.list.stations.find(v => v.id === item.station)
  if (!host) return ''
  const r = item.result
  return (
    <section className="probe-card" data-station-result={item.id ?? ''}>
      <div className="between">
        <div className="inline">
          <strong data-i18n-skip="">{host.alias}</strong>
          <span>{labels[item.method]}</span>
        </div>
        {healthState(r.state)}
      </div>
      <div className="between">
        <code data-i18n-skip="">
          {item.target}
          {item.pinned ? ' → ' + item.pinned : ''}
          {item.port ? ' · TCP ' + item.port : ''}
        </code>
        <small>{stamp(item.at * 1000)}</small>
      </div>
      {item.method === 'iperf3' ? (
        speedResult(item, host)
      ) : (
        <>
          {' '}
          <span>{running(item) ? t('等待检测上报') : healthResult(r)}</span>
          {hops(r)}
        </>
      )}
      {running(item) && <div>{button('station-stop', '停止检测', 'pause', 'small red', item.id)}</div>}
    </section>
  )
}
function mountView(s) {
  if (session !== s || !s.box.isConnected) return
  clearTimeout(poll)
  const list = s.list,
    station = list.stations?.find(v => v.id === s.selected) || list.stations?.[0]
  const active = list.tests?.find(running)
  s.selected = station?.id
  if (!station) {
    mountRegion(
      s.box,
      <>
        {' '}
        <h3 data-i18n="">独立测试台</h3>
        {notice(t('没有单独获授权的测试主机。转发权限不会自动开放独立测试。'))}
      </>,
    )
    return
  }
  const chosen = selectedTarget(station, s.target) || station.targets[0]
  const target = selectedTarget(station, s.target) ? s.target : chosen?.address
  const methods = chosen?.methods || []
  const kind = methods.includes(s.method) ? s.method : methods[0]
  const permit = station.clients?.find(v => v.id === s.client) || station.clients?.[0]
  const unavailable = (kind === 'traceroute' && !station.traceroute) || (kind === 'mtr' && !station.mtr)
  const items = list.tests || []
  mountRegion(
    s.box,
    <div className="probe-section">
      <div className="between">
        <h3 data-i18n="">独立测试台</h3>
        {button('station-sync', '刷新', 'refresh', 'small plain')}
      </div>
      {!active && (
        <>
          {' '}
          <div className="probe-permission">
            {select(
              '选择测试主机',
              'station_host',
              list.stations.map(v => [v.id, v.alias]),
              station.id,
            )}
            {button('net-inspect-station', '主机体检', 'rows', 'small plain', station.id)}
            {!station.online && notice(t('测试主机离线'), 'warn')}
            {chosen && (
              <>
                {' '}
                {notice(t('仅使用下列获准的 IP 或域名。域名固定连接对应 IP，不查询 DNS。'))}
                <div className="actions">
                  <small data-i18n="">可用目标</small>
                  {station.targets.map(v =>
                    button('station-pick', v.address, 'target', 'small plain', v.address),
                  )}
                </div>
                {Object.entries(station.domains || {}).map(([name, address]) => (
                  <div key={name} className="between">
                    {button('station-pick', name, 'dns', 'small plain', name)}
                    <small>
                      {'→ '}
                      {address}
                    </small>
                  </div>
                ))}
                <div className="fields">
                  {input('目标 IP 或域名', 'station_address', target, {
                    maxLength: '253',
                    required: true,
                    autoCapitalize: 'off',
                    spellCheck: 'false',
                  })}
                  {select(
                    '检测方式',
                    'station_method',
                    methods.map(k => [k, labels[k]]),
                    kind,
                  )}
                </div>
                {kind === 'tcping' && input('目标端口', 'station_port', chosen.port, 'readonly')}
                {unavailable
                  ? notice(t('本机缺少检测工具'), 'warn')
                  : station.online && button('station-test', '开始检测', 'pulse', 'primary', station.id)}
              </>
            )}
          </div>
          {permit && (
            <div className="probe-permission">
              <h3 data-i18n="">外部客户端测速</h3>
              <p data-i18n="">客户到主机的直连测速，不经过业务隧道。</p>
              {select(
                '获准客户端',
                'station_iperf',
                station.clients.map(p => [p.id, p.permit.client + ' · TCP ' + p.permit.port]),
                permit.id,
              )}
              <p>
                {t('速率上限')} {permit.permit.mbps}
                {' Mbit/s · '}
                {t('字节上限')} {permit.permit.mib}
                {' MiB · '}
                {permit.permit.seconds}
                {' s'}
              </p>
              {notice(t('仅允许绑定来源的一次 TCP 测速。会话到期、撤权或手动停止会自动关闭端口。'))}
              <small>每小时最多申请 12 次，同一主机合计最多 24 次。取消或超时也计入次数。</small>
              <details className="fold">
                <summary>查看客户端参数</summary>
                <code translate="no">{speedCommand(permit.permit)}</code>
                <small>只在获准客户端执行。申请固定端口后，等待页面显示已监听再运行，上传 2 秒。</small>
              </details>
              {station.online && button('station-iperf', '启动 iperf3', 'gauge', 'primary', permit.id)}
            </div>
          )}
        </>
      )}
      {items.length > 0 && (
        <>
          {' '}
          <h3 data-i18n="">近期检测</h3>
          {report(s, items[0])}
          {items.length > 1 && (
            <details className="fold">
              <summary data-i18n="">检测历史</summary>
              {items.slice(1).map(v => report(s, v))}
            </details>
          )}
        </>
      )}
    </div>,
  )
  const bind = (key, reset) => {
    const el = $('[name=' + key + ']', s.box)
    if (el)
      el.onchange = () => {
        reset(el.value)
        mountView(s)
      }
  }
  bind('station_host', value => {
    s.selected = value
    s.target = null
    s.method = null
    s.client = null
  })
  bind('station_method', value => {
    s.method = value
  })
  bind('station_iperf', value => {
    s.client = value
  })
  const address = $('[name=station_address]', s.box)
  if (address)
    address.onchange = () => {
      if (selectedTarget(station, address.value) && address.value !== target) {
        s.target = address.value
        mountView(s)
      }
    }
  if (active) {
    const retry = () =>
      sync(s).catch(e => {
        if (!s.box.isConnected || session !== s) return
        if ([401, 403, 404].includes(e.status)) {
          mountRegion(s.box, notice(e.message, 'warn'))
          return
        }
        const warning = $('[data-station-retry]', s.box)
        if (!warning)
          appendRegion(
            s.box,
            <div data-station-retry="">
              {notice('连接中断，正在重试读取状态。不会重复申请端口。', 'warn')}
            </div>,
            true,
          )
        poll = setTimeout(retry, 2500)
      })
    poll = setTimeout(retry, active.method === 'iperf3' ? 950 : 1800)
  }
}
async function sync(s) {
  if (!s || !s.box.isConnected || session !== s) return
  const serial = ++s.serial
  const list = await request(api + '?account=' + encodeURIComponent(s.list.account))
  if (!s.box.isConnected || session !== s || s.serial !== serial || list.account !== s.list.account) return
  s.list = list
  mountView(s)
}
async function act(fields) {
  const s = session
  if (!s?.box.isConnected) return
  const key = JSON.stringify(fields)
  if (s.pending?.key !== key) s.pending = {key, token: makeID('station')}
  await request(api, {account: s.list.account, ...fields, key: s.pending.token})
  s.pending = null
  return sync(s)
}
export function mountStations(list, host) {
  clearTimeout(poll)
  session = {list, box: $('#net-stations', host), serial: 0}
  mountView(session)
}
export const stationCommands = {
  'station-sync': () => sync(session),
  'station-pick': target => {
    session.target = target
    mountView(session)
  },
  'station-test': id => {
    const s = session,
      host = s.list.stations.find(x => x.id === id)
    const target = $('[name=station_address]', s.box).value,
      method = $('[name=station_method]', s.box).value
    const endpoint = host && selectedTarget(host, target)
    if (!endpoint?.methods.includes(method)) throw new Error(t('请填写已批准的单个目标。'))
    return act({
      action: 'station',
      station: id,
      method,
      target,
      port: method === 'tcping' ? endpoint.port : undefined,
    })
  },
  'station-iperf': client => act({action: 'iperf3', station: session.selected, client}),
  'station-stop': id => {
    const item = session.list.tests.find(t => t.id === id)
    if (item) return act({action: 'cancel', id, station: item.station})
  },
  'station-copy': id => {
    const item = session.list.tests.find(v => v.id === id && running(v))
    const client = session.list.stations
      .find(v => v.id === item?.station)
      ?.clients?.find(p => p.id === item?.client)
    if (client && item.result.code === 'listening' && item.expires * 1000 > Date.now())
      return copy(speedCommand(client.permit))
  },
}
