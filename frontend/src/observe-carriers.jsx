import {mountRegion} from './react-root.js'
import {
  $,
  button,
  status,
  notice,
  title,
  select,
  input,
  check,
  details,
  empty,
  stamp,
  size,
  endpoint,
} from './ui.js'
import {name} from './state.js'
import {speedCurve} from './observe-speed.js'
import {request} from './localized-request.js'
import {open, close, ask, copyField, notify} from './sheet.js'
import {t} from './i18n.js'
import {issue} from './observe-carrier-labels.js'

const uri = '/observe/carriers'
const labels = {
  pending: '等待下发',
  ready: '已就绪',
  preparing: '任务准备中',
  running: '实测中',
  succeeded: '最近实测可达',
  done: '传输已完成',
  confirmed: '已确认经过',
  failed: '失败',
  cancelled: '已取消',
  stopped: '已停止',
}
const isBusy = data => !!data?.active
const stage = value =>
  status(
    t(labels[value] || '状态未知'),
    ['succeeded', 'done', 'ready', 'confirmed'].includes(value)
      ? 'ok'
      : value === 'failed'
        ? 'bad'
        : value === 'cancelled' || value === 'stopped'
          ? 'muted'
          : 'warn',
  )
const mode = row => t(row.mode === 'probe' ? '实际承载握手' : '实际承载测速')
const label = id => name('nodes', id) || id
const path = ids => (
  <div className="carrier-route">
    {ids.map((id, i) => (
      <React.Fragment key={id}>
        {' '}
        {i > 0 && <small aria-hidden="true">→</small>}
        <span data-i18n-skip="">{label(id)}</span>
      </React.Fragment>
    ))}
  </div>
)
const protocols = b =>
  ['tcp', 'udp']
    .filter(v => b.path.protocol === 'both' || b.path.protocol === v)
    .map(v => [v, v.toUpperCase()])
const metric = (x, digits = 2) => (Number.isFinite(x) ? Number(x.toFixed(digits)) : '—')
let current,
  timer,
  serial = 0,
  query = ''

function peak(x) {
  let last = {bytes: 0, elapsed_us: 0},
    best = 0
  for (const sample of x.samples || []) {
    const delta = sample.elapsed_us - last.elapsed_us
    if (delta > 0) best = Math.max(best, (8 * (sample.bytes - last.bytes)) / delta)
    last = sample
  }
  return best
}
function result(row, embedded = false) {
  const directions = [
    ['上传', row.upload],
    ['下载', row.download],
  ]
  const samples = directions.filter(([, v]) => v)
  const peakTop = Math.max(0, ...samples.map(([, x]) => peak(x)))
  return (
    <div className="carrier-result">
      <div className="between">
        <span>
          {mode(row)}
          {' · '}
          {row.protocol.toUpperCase()}
          {!embedded && ' · ' + row.transport}
        </span>
        {stage(row.status)}
      </div>
      {!embedded && path(row.steps.map(s => s.node))}
      <small>
        {stamp(row.finished || row.created)}
        {row.status === 'succeeded' && (
          <>
            {' '}
            {' · '}
            {t('握手耗时')} {row.handshake_ms}
            {' ms'}
          </>
        )}
      </small>
      {row.code && notice(issue(row.code), 'warn')}
      {row.mode === 'speed' && (
        <>
          {' '}
          <div className="carrier-meters">
            {directions.map(([word, v], index) => (
              <section key={index}>
                <div className="between">
                  <small>{t(word)}</small>
                  <b>{v ? metric(v.mbps) + ' Mbit/s' : '—'}</b>
                </div>
                {v && (
                  <>
                    {' '}
                    <progress value={v.mbps ?? ''} max={Math.max(1, peakTop, v.mbps)}></progress>
                    <small>
                      {t('平均')} {metric(v.mbps)}
                      {' · '}
                      {t('峰值')} {metric(peak(v))}
                      {' Mbit/s'}
                    </small>
                    <small>
                      {size(v.bytes)}
                      {' · '}
                      {metric(v.seconds, 3)}
                      {' s'}
                    </small>
                    {row.protocol === 'udp' && (
                      <small>
                        {t('丢包')} {metric(v.loss_pct)}
                        {'% · '}
                        {t('波动')} {metric(v.jitter_ms, 3)}
                        {' ms'}
                      </small>
                    )}
                  </>
                )}
              </section>
            ))}
          </div>
          {!embedded && speedCurve(row.upload, row.download)}
          <small>
            {'每方向目标 '}
            {row.profile.seconds}
            {' s · '}
            {row.profile.mbps}
            {' Mbit/s'}
          </small>
          <small>
            {t('双向实收')} {size((row.upload?.bytes || 0) + (row.download?.bytes || 0))}
            {' · '}
            {t('按接收端采样计算，峰值为相邻样本间平均值。')}
          </small>
        </>
      )}
      <details className="fold">
        <summary data-i18n="">节点状态</summary>
        {row.steps.map((x, index) => (
          <div key={index} className="between">
            <span data-i18n-skip="">{label(x.node)}</span>
            {stage(x.phase)}
          </div>
        ))}
      </details>
      <small data-i18n="">未覆盖客户到入口、出口到业务目标、现有业务会话和客户限速。</small>
      {row.finished &&
        !embedded &&
        row.mode === 'speed' &&
        button('carrier-export', '导出 JSON', 'backup', 'small plain', row.id)}
      {!row.finished && <div>{button('carrier-stop', '停止任务', 'pause', 'small red', row.id)}</div>}
    </div>
  )
}
function branchCard(b) {
  const can = b.approved && b.runtime
  return (
    <section className="probe-card" data-carrier={b.id ?? ''}>
      <div className="between">
        <strong data-i18n-skip="">{b.name}</strong>
        {status(t(b.enabled ? '独立检查已启用' : '尚未授权检测'), b.enabled ? 'ok' : 'muted')}
      </div>
      {path(b.path.nodes.map(v => v.id))}
      <span>
        {b.transport}
        {' · '}
        {t(b.path.reverse ? '反向回连' : '正向传输')}
        {' · '}
        {b.path.protocol === 'both' ? 'TCP + UDP' : b.path.protocol.toUpperCase()}
      </span>
      <div className="inline">
        {status(t(b.runtime ? '运行时已就绪' : '运行时未就绪'), b.runtime ? 'ok' : 'warn')}
        {status(t(b.approved ? '本机许可已齐' : '本机许可未齐'), b.approved ? 'ok' : 'muted')}
        {!b.last && status(t('未检测'), 'muted')}
      </div>
      {!!b.schedule && (
        <small>
          {t('独立检测计划')}
          {' · '}
          {b.schedule}
          {' min · '}
          {stamp(b.next * 1000)}
        </small>
      )}
      {!!b.reasons?.length && notice(b.reasons.map(issue).join(' · '), 'warn')}
      {b.interval_status && notice(issue(b.interval_status), 'warn')}
      {b.last && result(b.last, true)}
      <div className="actions">
        {can && b.enabled && !isBusy(current) && button('carrier-probe', '预览检测', 'pulse', 'small', b.id)}
        {can &&
          b.enabled &&
          !isBusy(current) &&
          button('carrier-speed', '预览测速', 'gauge', 'small primary', b.id)}
        {can && button('carrier-edit', b.enabled ? '检测设置' : '启用检测', 'settings', 'small', b.id)}
        {button('carrier-permit', '检查许可', 'lock', 'small plain', b.id)}
        {b.enabled && button('carrier-disable', '停止检测计划', 'pause', 'small plain red', b.id)}
      </div>
    </section>
  )
}
function draw(box) {
  const filtered = current.branches.filter(
    b =>
      !query.trim() ||
      [b.name, b.transport, ...b.path.nodes.map(p => label(p.id))].some(x =>
        x.toLowerCase().includes(query.trim().toLowerCase()),
      ),
  )
  mountRegion($('#carrier-active', box), current.active ? result(current.active) : '')
  $('#carrier-count', box).textContent = filtered.length + ' / ' + current.branches.length
  mountRegion(
    $('#carrier-branches', box),
    filtered.length
      ? filtered.map(branchCard)
      : empty(
          'route',
          '尚无可检测的隧道',
          '请配置自管 GOST、FXP、Nginx Stream 或托管 WireGuard 路径。无需创建业务规则。',
        ),
  )
  const old = $('#carrier-past', box)
  mountRegion(
    old,
    current.history.map((row, index) => (
      <details key={index} className="fold">
        <summary>
          {stamp(row.finished)}
          {' · '}
          {row.transport}
          {' · '}
          {row.protocol.toUpperCase()}
          {' · '}
          {stage(row.status)}
          {!current.branches.some(b => b.signature === row.signature) && status(t('路径已变更'), 'muted')}
        </summary>
        {result(row)}
      </details>
    )),
  )
  old.parentElement.hidden = !current.history.length
}
function view() {
  return (
    <>
      {' '}
      {title(
        '隧道与承载测速',
        '逐条核对自管隧道分支，使用该分支的实际传输运行时。',
        button('carrier-refresh', '刷新', 'refresh'),
      )}
      <section className="surface block network-tests" id="carrier-tests">
        {notice(
          t('新建专用测试通道，沿用选定模板的承载、必经中继和出口。原有独立端口测速保留在监控与测速。'),
        )}
        <div id="carrier-active" aria-live="polite"></div>
        <div className="probe-toolbar">
          {input('查找', 'carrier_query', query, {type: 'search', maxLength: '80'})}
          <span>
            {t('可用分支')}
            {' · '}
            <b id="carrier-count"></b>
          </span>
        </div>
        <div id="carrier-branches" className="probe-grid"></div>
        <details className="fold" hidden>
          <summary data-i18n="">最近任务</summary>
          <small data-i18n="">近次结果仅适用于当前路径和本机许可。</small>
          <div id="carrier-past"></div>
        </details>
      </section>
    </>
  )
}
async function refresh(live = '') {
  clearTimeout(timer)
  const host = $('#carrier-tests'),
    seq = ++serial
  if (!host) return
  const retry = () => {
    if (host.isConnected && seq === serial) refresh(current?.active?.id).catch(e => notify(e.message, true))
  }
  let data
  try {
    data = await request(uri + (live ? '?live=' + encodeURIComponent(live) : ''))
  } catch (e) {
    if (host.isConnected && seq === serial && live && ![401, 403, 404].includes(e.status)) {
      timer = setTimeout(retry, 2500)
      return
    }
    throw e
  }
  if (!host.isConnected || seq !== serial) return
  if (live && data.active?.id === live && current?.active?.id === live) {
    current.active = data.active
    mountRegion($('#carrier-active', host), result(data.active))
  } else {
    current = data
    draw(host)
  }
  const search = $('[name=carrier_query]', host)
  search.oninput = () => {
    query = search.value
    draw(host)
  }
  if (data.active) timer = setTimeout(retry, 950)
}
const branch = id => {
  const row = current?.branches.find(v => v.id === id)
  if (!row) throw new Error(t('路径已变更'))
  return row
}
const packet = (action, b) => ({
  action,
  branch: b.id,
  signature: b.signature,
  revision: current.revision,
  version: current.version,
})
const pathDetails = b =>
  details([
    ['新连接路径', path(b.path.nodes.map(n => n.id))],
    ['承载', b.transport],
    [
      '测试地址与专用端口',
      b.path.nodes.map((x, i) => (
        <div key={x.id ?? i}>
          <span data-i18n-skip="">{label(x.id)}</span>
          {' · '}
          <code data-i18n-skip="">
            {b.path.reverse && i === 1
              ? endpoint(b.path.nodes[0].address, x.port)
              : !i
                ? endpoint('127.0.0.1', x.port)
                : endpoint(x.address, x.port)}
          </code>
        </div>
      )),
    ],
    ...(b.path.driver === 'native' ? [] : [['接收端', endpoint('127.0.0.1', b.path.sink)]]),
  ])
async function submit(cmd) {
  await request(uri, cmd)
  close()
  await refresh()
}
function permission(id) {
  const b = branch(id)
  const manifest = {version: 1, carriers: [b.path]}
  open({
    title: '本机审批清单',
    wide: true,
    body: (
      <>
        {' '}
        {pathDetails(b)}
        {notice(
          t(
            '核对节点、端口和地址后，将此分支加入每个参与节点私有目录的 network-tests.json。文件须为普通文件，权限 0600。',
          ),
        )}
        {copyField('carrier-manifest', 'network-tests.json', JSON.stringify(manifest, null, 2))}
        <p data-i18n="">
          已有文件时只合并 carriers 条目。所有参与节点须批准完全一致的分支。端口调整后请同步每个节点。
        </p>
        <p data-i18n="">本机授权后刷新状态。服务不会自动写入节点许可文件。</p>
      </>
    ),
  })
}
function edit(id) {
  const b = branch(id),
    req = packet('enable', b)
  open({
    title: '检测设置',
    apply: '启用检测',
    body: (
      <>
        {' '}
        {pathDetails(b)}
        {select('协议', 'carrier_protocol', protocols(b), b.scheduled_protocol || protocols(b)[0][0])}
        {input(
          '定时间隔（分钟）',
          'carrier_schedule',
          b.schedule || 0,
          {type: 'number', step: '1', min: '0', max: '1440', required: true},
          '填 0 只手动检测，定时允许 5–1440 分钟。',
        )}
        {notice(t('每次独立握手只发送认证报文。'))}
        {check('我已确认所有节点、专用端口和检测范围', 'carrier_confirm', false)}
      </>
    ),
    confirm: d => {
      if (!d.has('carrier_confirm')) throw new Error(t('请确认已获授权，且所有地址都由您管理。'))
      return submit({
        ...req,
        protocol: d.get('carrier_protocol'),
        minutes: +d.get('carrier_schedule'),
        confirm: true,
      })
    },
  })
}
function choose(id, mode) {
  const b = branch(id),
    req = packet('preview', b)
  open({
    title: mode === 'probe' ? '预览检测' : '预览测速',
    apply: '预览',
    body: (
      <>
        {' '}
        {pathDetails(b)}
        {select('协议', 'carrier_protocol', protocols(b), protocols(b)[0][0])}
        {mode === 'speed' && (
          <div className="fields">
            {input('每方向速率（Mbit/s）', 'carrier_rate', 5, {
              type: 'number',
              min: '1',
              max: '100',
              step: '0.1',
              required: true,
            })}
            {input(
              '每方向时长（秒）',
              'carrier_seconds',
              3,
              {type: 'number', min: '1', max: b.long_speed ? 30 : 5, step: '1', required: true},
              b.long_speed
                ? '支持 1–30 秒，每方向最多 128 MiB。30 秒时请设置为 35.7 Mbit/s 以下。'
                : '当前路径限 1–5 秒，长时测速需升级全部参与节点。',
            )}
          </div>
        )}
        {notice(t('确认后只在当前分支执行。不会改选其他出口。'))}
        <p data-i18n="">未覆盖客户到入口、出口到业务目标、现有业务会话和客户限速。</p>
      </>
    ),
    confirm: async d => {
      const protocol = d.get('carrier_protocol'),
        profile =
          mode === 'speed' ? {mbps: +d.get('carrier_rate'), seconds: +d.get('carrier_seconds')} : undefined
      const review = await request(uri, {...req, mode, protocol, profile})
      const row = review.summary
      open({
        push: true,
        title: '确认本次路径',
        apply: '开始实测',
        body: (
          <>
            {' '}
            {pathDetails(b)}
            {details([
              ['任务', mode === 'probe' ? t('握手确认') : t('实际承载测速')],
              ['协议', protocol.toUpperCase()],
              ...(mode === 'speed'
                ? [
                    ['每方向速率（Mbit/s）', row.profile.mbps],
                    ['每方向时长（秒）', row.profile.seconds],
                    ['估计双向有效载荷', size(row.bytes_per_direction * 2)],
                  ]
                : []),
            ])}
            {notice(
              t(
                mode === 'speed'
                  ? '测速会占用宿主网络，未计入客户业务账单。先上行后下行，另有隧道协议开销。'
                  : '每次独立握手只发送认证报文。',
              ),
              'warn',
            )}
            {notice(t('未覆盖客户到入口、出口到业务目标、现有业务会话和客户限速。'))}
            {check('我已确认所有节点、专用端口和检测范围', 'carrier_confirm', false)}
          </>
        ),
        confirm: form => {
          if (!form.has('carrier_confirm')) throw new Error(t('请确认已获授权，且所有地址都由您管理。'))
          return submit({action: 'start', ticket: review.ticket, confirm: true})
        },
      })
    },
  })
  const proto = $('#sheet [name=carrier_protocol]'),
    rate = $('#sheet [name=carrier_rate]')
  if (rate) {
    proto.onchange = () => {
      rate.max = proto.value === 'udp' ? '50' : '100'
    }
    proto.onchange()
  }
}
function exportCarrier(id) {
  const row = current?.history.find(x => x.id === id && x.finished && x.mode === 'speed')
  if (!row) throw new Error('测速记录已更新，请刷新后重试')
  const {
    branch,
    revision,
    protocol,
    transport,
    profile,
    bytes_per_direction,
    created,
    finished,
    status,
    steps,
    code,
    handshake_ms,
    upload,
    download,
  } = row
  const data = {
    format: 'hopaxis-carrier-speed-v1',
    id,
    branch,
    revision,
    protocol,
    transport,
    profile,
    bytes_per_direction,
    created,
    finished,
    status,
    steps,
    code,
    handshake_ms,
    upload,
    download,
  }
  const link = document.createElement('a')
  link.href = URL.createObjectURL(
    new Blob([JSON.stringify(data, null, 2) + '\n'], {type: 'application/json'}),
  )
  link.download = 'hopaxis-carrier-' + id + '.json'
  document.body.append(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}
function stop(id) {
  ask('停止任务', notice(t('停止并清理临时路径。已有业务规则不变。'), 'warn'), '确认', () =>
    submit({action: 'stop', id}),
  )
}
function disable(id) {
  const data = packet('disable', branch(id))
  ask('停止检测计划', notice(t('此操作只关闭独立检测和计划，保留业务监听。'), 'warn'), '确认', () =>
    submit(data),
  )
}
export default {
  id: 'carrier-tests',
  label: '隧道与承载测速',
  group: '运行监控',
  icon: 'route',
  view,
  mount: () => refresh(),
  actions: {
    'carrier-export': exportCarrier,
    'carrier-refresh': () => refresh(),
    'carrier-permit': permission,
    'carrier-edit': edit,
    'carrier-disable': disable,
    'carrier-probe': id => choose(id, 'probe'),
    'carrier-speed': id => choose(id, 'speed'),
    'carrier-stop': stop,
  },
}
