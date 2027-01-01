import {mountRegion} from './react-root.js'
import {$, button, title, input, select, status, notice, stamp, empty, check} from './ui.js'
import {open, close, ask, notify, copyField, guarded} from './sheet.js'
import {catalog} from './state.js'
import {request} from './localized-request.js'
import {t} from './i18n.js'
import {openCalendar} from './health-probes-calendar.js'
import {publicActions} from './health-public.js'
import {stationActions} from './health-stations.js'
import {healthResult, healthState} from './health-labels.js'

const path = '/health-probes'
let selected,
  current,
  token = 0,
  timer
const kind = {ping: 'Ping', tcping: 'TCPing', https: 'HTTPS', http: 'HTTP'}
const targets = data => [
  ...(data.manifest.policy.checks || []),
  ...(data.manifest.policy.managed_https || []).map(x => ({
    kind: 'https',
    target: x.prefix,
    address: x.address,
    managed: x.service,
  })),
]
const label = e => (e.managed ? e.managed + ' · ' + e.target + '…' : kind[e.kind] + ' · ' + e.target)
const time = value => (value ? stamp(value * 1000) : '—')
const seconds = value => value + ' s'
const positive = (key, name, value, min, max) =>
  input(key, name, value, {
    type: 'number',
    required: true,
    step: '1',
    inputMode: 'numeric',
    min: min,
    max: max,
  })

function view() {
  return (
    <>
      {' '}
      {title(
        '服务检测',
        '从指定节点的网络出口检测已授权服务，独立于业务线路。',
        button('probe-refresh', '刷新', 'refresh'),
      )}
      <section className="surface block network-tests" id="health-probes" aria-live="polite"></section>
    </>
  )
}
function timeline(samples) {
  const data = samples.slice(-32)
  if (!data.length) return ''
  return (
    <div className="probe-timeline" role="img" aria-label={t('最近检测结果') ?? ''}>
      {data.map((x, index) => (
        <i key={index} className={x.state ?? ''} title={time(x.at) + ' · ' + healthResult(x)}></i>
      ))}
    </div>
  )
}
function ruleCard(row, data) {
  const last = row.history?.at(-1),
    busy = row.requested || data.active === row.id
  const state = !row.enabled
    ? 'paused'
    : busy
      ? 'running'
      : !data.online
        ? 'offline'
        : last?.state || 'queued'
  return (
    <article className="probe-card" draggable="true" data-probe-id={row.id ?? ''}>
      <div className="between">
        <div className="inline">
          <strong data-i18n-skip="">{row.alias}</strong>
          {status(kind[row.endpoint.kind], 'muted')}
        </div>
        <div className="inline">
          {row.alert && status(t('连续失败告警'), 'bad')}
          {healthState(state)}
        </div>
      </div>
      <code data-i18n-skip="">
        {row.managed ? row.managed + ' · ' : ''}
        {row.endpoint.target}
      </code>
      <div className="probe-sample">
        <span>{last ? healthResult(last) : t('等待首次结果')}</span>
        <strong>{last && last.state !== 'unavailable' ? last.latency_ms + ' ms' : '—'}</strong>
      </div>
      {timeline(row.history)}
      <small>
        {t('上次检查')} {time(last?.at)}
        {' · '}
        {t('间隔')} {seconds(row.interval)}
        {row.expected ? ' · HTTP ' + row.expected : ''}
      </small>
      <div className="actions">
        {data.checks[0] !== row && button('probe-up', '上移', 'up', 'small plain', row.id)}
        {data.checks.at(-1) !== row && button('probe-down', '下移', 'down', 'small plain', row.id)}
        {button('probe-history', '历史', 'history', 'small', row.id)}
        {button('probe-calendar', '质量日历', 'flow', 'small', row.id)}
        {row.enabled && !busy && data.online && button('probe-retest', '复测', 'pulse', 'small', row.id)}
        {button(
          row.enabled ? 'probe-pause' : 'probe-resume',
          row.enabled ? '暂停' : '恢复',
          row.enabled ? 'pause' : 'play',
          'small',
          row.id,
        )}
        {button('probe-edit', '修改', 'edit', 'small plain', row.id)}
        {button('probe-delete', '删除', 'trash', 'small plain red', row.id)}
      </div>
    </article>
  )
}
function show(host, data) {
  const nodes = catalog().nodes
  const permissions = targets(data)
  const can = data.supported && data.online && data.manifest.state === 'ready' && permissions.length > 0
  const state = !data.supported
    ? '节点未支持独立检测，请先升级。'
    : !data.online
      ? '节点离线或配置尚未同步。'
      : data.manifest.state === 'invalid'
        ? '许可文件格式、文件类型或权限不正确。'
        : !permissions.length
          ? '节点尚未批准独立检测目标。'
          : ''
  mountRegion(
    host,
    <>
      {' '}
      <div className="probe-toolbar">
        {select(
          '检测节点',
          'probe_node',
          nodes.map(n => [n.id, n.name || n.id]),
          selected,
        )}
        {button('probe-guide', '本机许可说明', 'lock', 'small plain')}
        {can && button('probe-add', '新增检查', 'add', 'primary')}
      </div>
      <div className="between probe-access">
        <div>
          <strong data-i18n="">客户网络测试</strong>
          <small data-i18n="">客户需要有效的测试权益、账户许可和本机授权。转发权限不会自动开放主机。</small>
        </div>
        {button('station-grants', '独立主机授权', 'lock', 'small')}
      </div>
      <div id="health-tabs" className="actions">
        {button('public-open', '公开服务检查', 'globe', 'small')}
      </div>
      <div className="probe-section">
        {state && notice(t(state), 'warn')}
        <div className="between">
          <h3 data-i18n="">周期检查</h3>
          <small>
            {t('已启用')} {data.checks.filter(x => x.enabled).length}
            {' / '}
            {data.checks.length}
            {' · '}
            {t('告警')} {data.checks.filter(x => x.alert).length}
          </small>
        </div>
        {data.checks.length ? (
          <>
            {' '}
            <small>拖动卡片或使用上移、下移保存显示顺序。</small>
            <div className="probe-grid">{data.checks.map(row => ruleCard(row, data))}</div>
          </>
        ) : (
          empty('pulse', '暂无周期检查', '请先在节点本机批准单个目标，再配置检测周期与告警门槛。')
        )}
      </div>
    </>,
  )
  for (const card of host.querySelectorAll('[data-probe-id]')) {
    card.ondragstart = e => {
      e.dataTransfer.effectAllowed = 'move'
      e.dataTransfer.setData('application/x-hopaxis-probe', card.dataset.probeId)
    }
    card.ondragover = e => {
      if (e.dataTransfer.types.includes('application/x-hopaxis-probe')) e.preventDefault()
    }
    card.ondrop = e => {
      e.preventDefault()
      const id = e.dataTransfer.getData('application/x-hopaxis-probe')
      guarded(() =>
        move(
          id,
          data.checks.findIndex(r => r.id === card.dataset.probeId),
          data,
        ),
      )
    }
  }
  $('[name=probe_node]', host).onchange = e => {
    selected = e.target.value
    current = null
    refresh().catch(e => notify(e.message, 'bad'))
  }
}
async function refresh(auto = false) {
  clearTimeout(timer)
  const host = $('#health-probes')
  if (!host) return
  const nodes = catalog().nodes
  if (!nodes.length) {
    mountRegion(host, empty('node', '暂无节点', '请先添加节点。'))
    return
  }
  if (!nodes.some(n => n.id === selected)) selected = nodes[0].id
  const serial = ++token
  if (auto && (document.hidden || $('#sheet')?.open || host.contains(document.activeElement))) {
    timer = setTimeout(() => refresh(true).catch(() => {}), 3000)
    return
  }
  const data = await request(path + '?node=' + encodeURIComponent(selected))
  if (!host.isConnected || serial !== token) return
  current = data
  show(host, data)
  if (data.checks.some(x => x.enabled))
    timer = setTimeout(() => refresh(true).catch(() => {}), data.active ? 1600 : 7000)
}
async function save(action, extra, data = current) {
  if (!data || data.node !== selected) throw new Error(t('检测节点已更新，请刷新后重试。'))
  await request(path, {node: data.node, action, version: data.version, ...extra})
  if ($('#sheet')?.open) close()
  await refresh()
}
function move(id, to, data = current) {
  const order = data.checks.map(x => x.id),
    from = order.indexOf(id)
  if (from < 0 || from === to || to < 0 || to >= order.length) return
  order.splice(from, 1)
  order.splice(to, 0, id)
  return save('reorder', {order}, data)
}
function edit(id) {
  const data = current,
    row = data.checks.find(r => r.id === id)
  const endpoints = targets(data)
  if (!endpoints.length) {
    guide()
    return
  }
  const chosen = Math.max(
    0,
    endpoints.findIndex(e =>
      row
        ? e.kind === row.endpoint.kind &&
          e.address === row.endpoint.address &&
          e.managed === row.managed &&
          (e.managed ? row.endpoint.target.startsWith(e.target) : e.target === row.endpoint.target)
        : !data.checks.some(x => x.endpoint.kind === e.kind && x.endpoint.target === e.target),
    ),
  )
  open({
    title: row ? '修改检查' : '新增检查',
    apply: '保存检查',
    body: (
      <>
        {' '}
        {input('检查名称', 'probe_alias', row?.alias || '', {required: true, maxLength: '60'})}
        {select(
          '本机已批准目标',
          'probe_endpoint',
          endpoints.map((e, i) => [String(i), label(e)]),
          String(chosen),
        )}
        <div className="probe-hint" data-probe-hint=""></div>
        <fieldset data-managed-site="" hidden disabled>
          {input('受管 HTTPS 网址', 'probe_url', row?.managed ? row.endpoint.target : '', {
            type: 'url',
            required: true,
            maxLength: '512',
          })}
          <p>
            只允许当前节点已应用的直连服务。请在本机批准的路径下填写完整网址，禁止参数和凭据。周期至少 60 秒。
          </p>
          {check('已获运维方授权检查该网址', 'probe_confirm', false)}
        </fieldset>
        <div data-probe-http="">
          {positive('预期 HTTP 状态码', 'probe_expected', row?.expected || 200, 100, 599)}
        </div>
        <div className="fields">
          {positive('间隔（秒）', 'probe_interval', row?.interval || 60, 10, 86400)}
          {positive('超时（毫秒）', 'probe_timeout', row?.timeout_ms || 3000, 200, 10000)}
        </div>
        <div className="fields">
          {positive('连续失败后告警', 'probe_failures', row?.failures || 3, 1, 20)}
          {positive('连续成功后恢复', 'probe_recoveries', row?.recoveries || 2, 1, 20)}
        </div>
        {notice(
          t(
            row ? '修改后重新开始记录。暂停的检查仍将暂停。' : '手动复测单独记录，不计入自动告警和主机联动。',
          ),
        )}
      </>
    ),
    confirm: d => {
      const {managed, ...endpoint} = endpoints[+d.get('probe_endpoint')]
      if (managed) endpoint.target = d.get('probe_url').trim()
      return save(
        'save',
        {
          confirm: !!d.get('probe_confirm'),
          check: {
            managed,
            id: row?.id,
            alias: d.get('probe_alias').trim(),
            endpoint,
            expected: endpoint.kind.startsWith('http') ? +d.get('probe_expected') : undefined,
            interval: +d.get('probe_interval'),
            timeout_ms: +d.get('probe_timeout'),
            failures: +d.get('probe_failures'),
            recoveries: +d.get('probe_recoveries'),
          },
        },
        data,
      )
    },
  })
  const field = $('#sheet [name=probe_endpoint]')
  field.onchange = () => {
    const endpoint = endpoints[+field.value],
      web = endpoint.kind.startsWith('http')
    const group = $('#sheet [data-managed-site]'),
      url = $('#sheet [name=probe_url]')
    group.hidden = group.disabled = !endpoint.managed
    if (endpoint.managed && !url.value.startsWith(endpoint.target)) url.value = endpoint.target
    const interval = $('#sheet [name=probe_interval]')
    interval.min = endpoint.managed ? 60 : 10
    if (+interval.value < +interval.min) interval.value = interval.min
    $('#sheet [data-probe-http]').hidden = !web
    $('#sheet [name=probe_expected]').disabled = !web
    $('#sheet [data-probe-hint]').textContent = web
      ? t('HEAD 请求，不跟随跳转。固定连接地址') + ' ' + endpoint.address
      : t('只检测已批准的单个地址。')
  }
  field.onchange()
}
function authorize(action, id) {
  const data = current,
    row = data.checks.find(v => v.id === id)
  if (!row?.managed) return save(action, {id}, data)
  ask(
    '确认受管网址授权',
    notice('我已获授权检查 ' + row.endpoint.target),
    '确认',
    () => save(action, {id, confirm: true}, data),
    false,
  )
}
function guide() {
  const example = JSON.stringify(
    {
      version: 1,
      checks: [
        {
          kind: 'https',
          target: 'https://status.example.test/ready',
          address: '<' + t('已批准的公网 IP') + '>',
        },
      ],
    },
    null,
    2,
  )
  open({
    title: '本机许可说明',
    body: (
      <>
        {' '}
        <p data-i18n="">
          仅批准自主管理、允许检测的目标。将文件保存在 Node 私有数据目录，权限设为 0600，禁止软链接。
        </p>
        {copyField('probe-permissions', 'network-tests.json', example)}
        <p>
          如需在面板录入网址，可另在许可中配置 managed_https，将服务
          ID、固定公网地址和专用健康路径前缀绑定到当前节点已应用的自管直连服务。请仅授权无敏感内容的只读子目录。
        </p>
        {copyField(
          'probe-sites',
          'managed_https',
          JSON.stringify(
            [{service: 'web', prefix: 'https://status.example.test/health/', address: '<已批准的公网 IP>'}],
            null,
            2,
          ),
        )}
        <p data-i18n="">替换示例地址后保存。若文件已存在，请合并相应项目，避免撤销原有授权。</p>
        <p data-i18n="">
          Ping 使用单个 IP，TCPing 使用 IP 和端口。HTTP 和 HTTPS 使用无凭据的完整 URL
          和固定公网地址。证书必须受该节点信任。
        </p>
      </>
    ),
  })
}
function history(id) {
  const row = current.checks.find(x => x.id === id)
  if (!row) return
  open({
    title: '检测历史',
    wide: true,
    body: (
      <>
        {' '}
        <strong data-i18n-skip="">{row.alias}</strong>
        <p>
          <code data-i18n-skip="">{label(row.endpoint)}</code>
        </p>
        {notice(t('最近 120 次本机出口检测，手动复测不影响连续次数。'))}
        <div className="probe-history">
          {row.history.toReversed().map((sample, index) => (
            <div key={index}>
              <small>{time(sample.at)}</small>
              {healthState(sample.state)}
              <span>
                {healthResult(sample)} {sample.manual ? t('手动复测') : ''}
                {sample.transition ? t(sample.transition === 'alert' ? '触发告警' : '告警恢复') : ''}
              </span>
              <b>{sample.state === 'unavailable' ? '—' : sample.latency_ms + ' ms'}</b>
            </div>
          ))}
        </div>
      </>
    ),
  })
}
export default {
  id: 'health-probes',
  label: '服务检测',
  group: '运行监控',
  icon: 'pulse',
  view,
  mount: () => refresh(),
  actions: {
    ...stationActions(
      () => current,
      () => refresh(),
    ),
    ...publicActions(() => current, request),
    'probe-refresh': () => refresh(),
    'probe-guide': guide,
    'probe-add': () => edit(),
    'probe-edit': edit,
    'probe-up': id => move(id, current.checks.findIndex(r => r.id === id) - 1),
    'probe-down': id => move(id, current.checks.findIndex(r => r.id === id) + 1),
    'probe-calendar': id => openCalendar({node: current.node, check: current.checks.find(v => v.id === id)}),
    'probe-history': history,
    'probe-pause': id => save('pause', {id}),
    'probe-resume': id => authorize('resume', id),
    'probe-retest': id => authorize('retest', id),
    'probe-delete': id => {
      const data = current
      ask('删除检查', notice(t('将停止本项检查并移除其检测历史。'), 'warn'), '删除', () =>
        save('delete', {id}, data),
      )
    },
  },
}
