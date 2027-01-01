import {mountRegion} from './react-root.js'
import {$, button, notice, empty, stamp, status, makeID} from './ui.js'
import {ui} from './state.js'
import {request} from './localized-request.js'
import {open, close, copyField} from './sheet.js'
import {t} from './i18n.js'
import {english} from './i18n-en.js'
import {mountStations, stationCommands} from './customer-stations.js'
import {healthResult, healthState} from './health-labels.js'

Object.assign(english, {
  网络测试: 'Network tests',
  规则自测与历史: 'Rule checks and history',
  自测与历史: 'Check and history',
  本人规则: 'My rules',
  运行自测: 'Run check',
  已获准自测的规则: 'Rules available for checks',
  '当前没有获准自测的规则。管理员需单独开启规则自测。':
    'No rules available. An administrator must enable rule checks separately.',
  '本次仅检查当前规则的各个区段，结果不代表客户端端到端耗时。':
    'These checks cover individual segments. They do not measure end-to-end client latency.',
  尚无自测记录: 'No recent checks',
  最近一次: 'Most recent',
  入口状态: 'Entry status',
  转发段: 'Forwarding segment',
  出口分支: 'Exit branch',
  目标连接: 'Destination connection',
  仅主机连通性: 'Host reachability only',
  已部署监听: 'Local listener',
  自测进行中: 'Check in progress',
  带结果提交工单: 'Attach to a support ticket',
  '最近 7 天的同一路径': 'Current route over the last 7 days',
  已实际检测区段的失败率: 'Failure rate of tested segments',
  区段平均延迟: 'Mean segment latency',
  未测量: 'Not measured',
  '延迟按各段成功样本平均，不相加。失败率不含入口状态和未覆盖区段。':
    'The mean uses successful segment samples only. The failure rate excludes listener state and untested segments.',
  '当前自测路径已失效，请关闭后刷新规则。': 'Route no longer available. Close this sheet and refresh.',
  '入口检查只核对节点进程和许可。Ping 仅能说明主机可达。':
    'The entry check confirms local readiness and permissions. Ping only tests host reachability.',
  等待下发: 'Waiting to dispatch',
  检测记录: 'Check history',
  暂停中: 'Paused',
})
const resource = '/portal/network-tests'
const scopeName = {station: '测试主机', rule: '本人规则'}
const conclusions = {ok: '通过', warn: '需核对', unknown: '未确认'}
async function inspect(scope, id) {
  const root = $('#network-tests')
  if (!root || !id || ui.supportTab) return
  const account = root.dataset.account,
    serial = ++requestID
  const params = new URLSearchParams({
    account,
    view: 'inspect',
    [scope === 'rule' ? 'service' : 'station']: id,
  })
  const report = await request(resource + '?' + params)
  if (
    !root.isConnected ||
    requestID !== serial ||
    root.dataset.account !== report.account ||
    report.scope !== scope
  )
    return
  const heading = scopeName[scope] + ' · ' + report.name
  const at = new Date(report.at * 1000).toISOString()
  const text = [
    heading,
    at,
    ...report.checks.map(c => '[' + conclusions[c.state] + '] ' + c.title + ' · ' + c.detail),
  ].join('\n')
  open({
    title: '配置体检',
    wide: true,
    body: (
      <div className="network-tests" id="network-inspection">
        <div className="between">
          <strong data-i18n-skip="">{heading}</strong>
          <small>{stamp(report.at * 1000)}</small>
        </div>
        {notice('根据当前授权、配置和最近上报检查，不会向目标发起连接。')}
        {report.checks.map((c, index) => (
          <article key={index} className="probe-card">
            <div className="between">
              <strong>{c.title}</strong>
              {status(conclusions[c.state], c.state === 'ok' ? 'ok' : c.state === 'warn' ? 'warn' : 'muted')}
            </div>
            <small>{c.detail}</small>
          </article>
        ))}
        {copyField('customer-network-report', '复制体检报告', text)}
        <small>报告只含对象名称和体检结论。转发前请核对名称是否包含个人信息。</small>
      </div>
    ),
  })
}
async function sampleClient(host, count) {
  const box = $('#network-peer', host)
  if (!host?.isConnected || !box) return
  const account = host.dataset.account,
    seq = Symbol()
  box.networkSample = seq
  const samples = []
  for (let i = 0; i < count; i++) {
    const start = performance.now()
    const peer = await request(resource + '?view=client&account=' + encodeURIComponent(account))
    if (!host.isConnected || box.networkSample !== seq || peer.account !== account) return
    samples.push({address: peer.address, ms: Math.round(performance.now() - start)})
    const times = samples.map(x => x.ms)
    mountRegion(
      box,
      <article className="probe-card">
        <div className="between">
          <strong>我的网络</strong>
          {i + 1 === count ? button('net-sample', '采集 3 次', 'pulse', 'small') : status('采集中', 'muted')}
        </div>
        <div>
          {'面板看到的连接地址 · '}
          <code translate="no">{peer.address || '无法识别'}</code> {peer.family}
        </div>
        <small>通过代理访问时，地址可能属于代理。此地址不会自动获得测速权限。</small>
        <div>
          {'浏览器到面板 · '}
          {times.join(' / ')}
          {' ms'}
        </div>
        <small>
          {samples.length > 1
            ? '平均 ' +
              Math.round(times.reduce((a, b) => a + b, 0) / times.length) +
              ' ms · 极差 ' +
              (Math.max(...times) - Math.min(...times)) +
              ' ms · '
            : ''}
          包含服务器响应时间，仅保留在本页。
        </small>
        {samples.some(x => x.address !== peer.address) &&
          notice('采样期间连接地址发生变化，请核对代理或出口。', 'warn')}
      </article>,
    )
  }
}
async function refreshClient(host, count) {
  try {
    await sampleClient(host, count)
  } catch (e) {
    if (host?.isConnected)
      mountRegion(
        $('#network-peer', host),
        <>
          {' '}
          {notice(e.message, 'warn')}
          {button('net-sample', '重新采集', 'refresh', 'small')}
        </>,
      )
  }
}
let dialog,
  requestID = 0,
  timer
const active = state => ['queued', 'issued', 'running'].includes(state)
const method = {listener: '已部署监听', ping: 'Ping · ', tcping: 'TCPing'}
const code = step =>
  step.code === 'target_grant' ? '缺少精确目标许可，已跳过' : step.code ? healthResult(step) : t('等待下发')
const rowLabel = s =>
  s.role === 'entry'
    ? t('入口状态') + ' ' + s.entry
    : t('入口') +
      ' ' +
      s.entry +
      ' · ' +
      (s.branch ? t('出口分支') + ' ' + s.branch + ' · ' : '') +
      (s.role === 'link' ? t('转发段') + ' ' + s.index : t('目标连接') + ' ' + s.target)
const time = r => stamp(r.at * 1000)
function detailRow(item, service, activeAccount) {
  return (
    <section className="net-check">
      <div className="between">
        <small>{time(item)}</small>
        {healthState(item.status)}
      </div>
      {item.steps.map((step, index) => (
        <div key={index} className="net-step">
          <div>
            <strong>{rowLabel(step)}</strong>
            <small>
              {t(method[step.method])}
              {step.method === 'ping' ? t('仅主机连通性') : ''}
            </small>
          </div>
          <div>
            {healthState(step.state)}
            <small>{code(step)}</small>
          </div>
          <b>
            {step.method !== 'listener' && ['ok', 'failed'].includes(step.state)
              ? step.latency_ms + ' ms'
              : '—'}
          </b>
        </div>
      ))}
      {!active(item.status) &&
        !ui.supportTab &&
        activeAccount &&
        button('net-ticket', '带结果提交工单', 'next', 'small', item.id)}
    </section>
  )
}
function historyRow(v) {
  const pct = v.attempted ? ((v.failed * 100) / v.attempted).toFixed(1) + '%' : '—'
  const measured = v.attempted > v.failed
  return (
    <details className="net-check fold">
      <summary>
        {time(v)}
        {' · '}
        {healthState(v.status)}
      </summary>
      <p>
        {t('区段平均延迟')} {measured ? v.latency_ms + ' ms' : t('未测量')}
        {' · '}
        {t('已实际检测区段的失败率')} {pct}
      </p>
      {detailRow(v, dialog.service, dialog.tickets)}
    </details>
  )
}
function renderCheck(data) {
  const head = data.history[0],
    busy = head && active(head.status)
  return (
    <div className="network-tests">
      <div className="between">
        <strong data-i18n-skip="">{data.name}</strong>
        {busy
          ? status(t('自测进行中'), 'ok')
          : button('net-diagnose', '运行自测', 'pulse', 'primary', data.service)}
      </div>
      {notice(t('本次仅检查当前规则的各个区段，结果不代表客户端端到端耗时。'))}
      {head ? (
        <>
          {' '}
          <h3 data-i18n="">最近一次</h3>
          {detailRow(head, data.service, dialog.tickets)}
          <small data-i18n="">入口检查只核对节点进程和许可。Ping 仅能说明主机可达。</small>
          <h3 data-i18n="">最近 7 天的同一路径</h3>
          <small data-i18n="">延迟按各段成功样本平均，不相加。失败率不含入口状态和未覆盖区段。</small>
          {data.history.map(historyRow)}
        </>
      ) : (
        <p data-i18n="">尚无自测记录</p>
      )}
    </div>
  )
}
const rootFor = id =>
  [...document.querySelectorAll('#network-tests,#selfservice-portal')].find(x => x.dataset.account === id)
const snapshotFor = (account, service) =>
  request(resource + '?account=' + encodeURIComponent(account) + '&service=' + encodeURIComponent(service))
async function updateCheck(state) {
  clearTimeout(timer)
  if (dialog !== state || !state.host.isConnected || !rootFor(state.account)) return
  let data
  try {
    data = await snapshotFor(state.account, state.service)
  } catch (e) {
    if (dialog === state && state.host.isConnected)
      mountRegion(state.host, notice(t('当前自测路径已失效，请关闭后刷新规则。'), 'warn'))
    return
  }
  if (
    dialog !== state ||
    !state.host.isConnected ||
    !rootFor(state.account) ||
    data.account !== state.account ||
    data.service !== state.service
  )
    return
  state.data = data
  mountRegion(state.host, renderCheck(data))
  if (active(data.history[0]?.status)) timer = setTimeout(() => updateCheck(state), 1450)
}
async function openCheck(id) {
  const root = $('#network-tests') || $('#selfservice-portal')
  if (!root || !id) return
  const account = root.dataset.account,
    serial = ++requestID
  const data = await snapshotFor(account, id)
  if (!root.isConnected || serial !== requestID || data.account !== account || data.service !== id) return
  clearTimeout(timer)
  dialog = {
    account,
    service: id,
    data,
    tickets: root.dataset.tickets !== 'false' && !!$('#portal-nav [data-id=tickets]'),
  }
  open({
    title: '规则自测与历史',
    wide: true,
    push: !!$('#sheet')?.open,
    body: (
      <div id="network-rule" aria-live="polite">
        {renderCheck(data)}
      </div>
    ),
  })
  dialog.host = $('#network-rule')
  if (active(data.history[0]?.status)) {
    const state = dialog
    timer = setTimeout(() => updateCheck(state), 1450)
  }
}
async function runCheck(id) {
  const state = dialog
  if (
    !state?.host.isConnected ||
    !rootFor(state.account) ||
    id !== state.service ||
    active(state.data.history[0]?.status)
  )
    return
  state.key ??= makeID('diagnosis')
  const result = await request(resource, {
    action: 'diagnose',
    account: state.account,
    revision: state.data.revision,
    service: id,
    key: state.key,
  })
  if (dialog !== state || !state.host.isConnected) return
  state.key = null
  state.data.history.unshift(result)
  mountRegion(state.host, renderCheck(state.data))
  await updateCheck(state)
}
function ticket(id) {
  const s = dialog
  if (
    !s?.tickets ||
    !s.host?.isConnected ||
    !rootFor(s.account) ||
    !s.data.history.some(x => x.id === id && !active(x.status))
  )
    return
  close()
  document.dispatchEvent(new CustomEvent('customer-ticket', {detail: {service: s.service, diagnosis: id}}))
}
function view(data) {
  return (
    <div
      className="network-tests"
      id="network-tests"
      data-account={data.accounts[0].id ?? ''}
      data-tickets={String(data.apps?.tickets !== false) ?? ''}
    ></div>
  )
}
function ruleList(list) {
  return (
    <section className="probe-section">
      <div className="between">
        <h3 data-i18n="">本人规则</h3>
        <small>
          {t('已获准自测的规则')}
          {' · '}
          {list.rules.length}
        </small>
      </div>
      {list.rules.length ? (
        <div className="probe-grid">
          {list.rules.map((row, index) => (
            <article key={row.id ?? index} className="probe-card">
              <div className="between">
                <strong data-i18n-skip="">{row.name}</strong>
                {row.paused
                  ? status(t('暂停中'), 'muted')
                  : button('network-rule', '自测与历史', 'pulse', 'small', row.id)}
              </div>
              <div>{button('net-inspect-rule', '配置体检', 'rows', 'small plain', row.id)}</div>
            </article>
          ))}
        </div>
      ) : (
        empty('pulse', '尚无自测记录', '当前没有获准自测的规则。管理员需单独开启规则自测。')
      )}
    </section>
  )
}
async function mount(data, refresh, host) {
  const account = data.accounts[0].id
  const list = await request(resource + '?account=' + encodeURIComponent(account))
  if (!host.isConnected || list.account !== account || host.dataset.account !== account) return
  mountRegion(
    host,
    <>
      {' '}
      <section id="network-peer" aria-live="polite"></section>
      {ruleList(list)}
      <section id="net-stations"></section>
    </>,
  )
  mountStations(list, host)
  await refreshClient(host, 1)
}
export default {
  id: 'network-tests',
  label: '网络测试',
  visible: data => data.apps?.observe === true && !data.support,
  view,
  mount,
  actions: {
    ...stationCommands,
    'net-sample': () => refreshClient($('#network-tests'), 3),
    'net-inspect-rule': id => inspect('rule', id),
    'net-inspect-station': id => inspect('station', id),
    'network-rule': openCheck,
    'net-diagnose': runCheck,
    'net-ticket': ticket,
  },
}
