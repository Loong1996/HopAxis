import {textPart} from './react-root.js'
import {button, notice, size, details, status} from './ui.js'
import {ui, name, node} from './state.js'
import {t} from './i18n.js'

const label = id => name('nodes', id)
const seriesName = {upload: '上传', download: '下载'}
const rounded = x => (Number.isFinite(x) ? +x.toFixed(2) : '—')
const profile = {tcp: '100', udp: '9.6'}
const settings = {relay: 0, exit: '', load: 'default', seconds: 2}

// Recover the server's selected route and load, never reuse a prior session's settings.
export function restoreSpeed(row) {
  settings.relay = row?.speed?.relay_path || 0
  settings.exit = row?.speed?.exit || ''
  settings.load = row?.speed?.load ? 'custom' : 'default'
  settings.seconds = row?.speed?.load?.seconds || 2
  if (!row) Object.assign(profile, {tcp: '100', udp: '9.6'})
  if (row?.speed?.load) profile[row.kind.slice(0, 3)] = String(row.speed.load.mbps)
}

export function changeSpeed(key, value, kind) {
  switch (key) {
    case 'route':
      settings.relay = 0
      settings.exit = ''
      return
    case 'relay':
      settings.relay = Number(value)
      settings.exit = ''
      return
    case 'exit':
      settings.exit = value
      return
    case 'load':
      settings.load = value
      return
    case 'seconds':
      settings.seconds = Number(value)
      return
    case 'mbps':
      profile[kind.slice(0, 3)] = value
  }
}

// Build the selector exclusively from the committed plan. Only the path
// index and explicit exit ID are submitted. Addresses are display-only.
export function speedPlan(route, kind, hop) {
  const chain = kind.endsWith('-chain-rate')
  const udp = kind.startsWith('udp-')
  const paths = [route, ...(route.relay_paths || [])]
  if (!paths[settings.relay]) settings.relay = 0
  const picked = paths[settings.relay],
    exits = picked.exits || []
  const branch = exits.find(e => e.node_id === settings.exit) || exits[0]
  settings.exit = branch?.node_id || ''
  const ids = [...picked.listener_ids],
    via = [...(picked.via || [])]
  if (branch) {
    ids[ids.length - 1] = branch.listener_id
    via[ids.length - 2] = branch.endpoint
  }
  const byID = new Map(ui.state.plan.listeners.map(l => [l.id, l]))
  const hops = ids.map(id => byID.get(id)?.node_id)
  const first = chain ? 0 : hop
  const participants = chain ? hops : hops.slice(hop, hop + 2)
  const edges = participants.slice(1).map((id, i) => ({
    from: participants[i],
    to: id,
    endpoint: via[first + i],
    port: node(id).resources?.probe_port,
    auto: node(id).drivers?.includes('observe-auto-port-v1'),
  }))
  const missing = edges.filter(e => !e.port).map(e => label(e.to))
  const offline = participants.filter(id => {
    const n = node(id)
    return !n.online || !n.enrolled || n.diverged || n.error || !n.resources
  })
  const collisions = edges.filter(e =>
    ui.state.plan.listeners.some(l => l.node_id === e.to && l.port === e.port),
  )
  const live = participants.every(id => node(id).resources?.speed_v2)
  const maxSeconds =
    live && participants.every(id => node(id).drivers?.includes('observe-speed-30-v1')) ? 30 : 5
  const canSelect = live || (settings.relay === 0 && branch === exits[0])
  const eligible =
    participants.length < 2
      ? '这条路径没有相邻的自管节点。'
      : ids.some(id => !byID.has(id) || byID.get(id).external_profile || byID.get(id).driver === 'external')
        ? '此路径缺少有效监听或使用本机传输服务。'
        : offline.length
          ? '请确认 ' + offline.map(label).join('、') + ' 已连接、应用成功且已上报监控能力。'
          : chain && participants.some(id => !node(id).resources?.chain)
            ? '请将参与节点升级到支持整链测速的版本。'
            : missing.length
              ? '请为 ' +
                missing.join('、') +
                ' 核对测速端口。新版默认启用，显式关闭或旧版节点需检查本机设置。'
              : collisions.length
                ? '请为 ' +
                  collisions.map(e => label(e.to)).join('、') +
                  ' 设置与业务监听不同的专用测速端口。'
                : !canSelect
                  ? '测试备用路径或出口需要升级全部参与节点。旧节点仅支持主路径和固定负载。'
                  : ''
  const custom = live && settings.load === 'custom'
  const mbps = custom ? Number(profile[udp ? 'udp' : 'tcp']) : udp ? 9.6 : 100
  const seconds = Math.min(settings.seconds, maxSeconds),
    max = udp ? 50 : 500
  let bytes = custom ? Math.round(mbps * 10) * 12500 * seconds : udp ? 1200000 : 8 * 1024 * 1024
  if (udp) bytes -= bytes % 1200
  const error =
    eligible ||
    (custom && (!Number.isInteger(seconds) || seconds < 1 || settings.seconds > maxSeconds)
      ? '当前路径仅支持每方向 1–' + maxSeconds + ' 秒，请重新选择。'
      : !Number.isFinite(mbps) || mbps < 1 || mbps > max || Math.round(mbps * 10) !== mbps * 10
        ? '请输入 1–' + max + ' Mbit/s，最多一位小数。'
        : bytes > 128 * 1024 * 1024
          ? '每方向最多 128 MiB，请降低速率或缩短时长。'
          : '')
  const request = {revision: ui.state.revision}
  if (settings.relay) request.relay_path = settings.relay
  if (live && branch) request.exit = branch.node_id
  if (custom) request.load = {mbps, seconds}
  const relays = paths.map((p, i) => [
    String(i),
    (i ? '备用 ' + i : '主路径') +
      ' · ' +
      p.listener_ids
        .slice(1, -1)
        .map(id => label(byID.get(id)?.node_id))
        .join(' → '),
  ])
  const choices = exits.map((e, i) => [
    e.node_id,
    (i ? '出口 ' + (i + 1) : '主出口') + ' · ' + label(e.node_id),
  ])
  const budget = error
    ? ''
    : (custom ? '每方向目标 ' + seconds + ' 秒' : '固定负载') +
      ' · ' +
      mbps +
      ' Mbit/s · 每方向 ' +
      size(bytes) +
      (udp ? '（' + (bytes / 1200).toLocaleString('zh-CN') + ' 包）' : '') +
      ' · ' +
      edges.length +
      ' 段双向合计 ' +
      size(bytes * edges.length * 2)
  return {
    hops,
    edges,
    relays,
    choices,
    participants,
    error,
    live,
    custom,
    udp,
    max,
    maxSeconds,
    budget,
    request,
  }
}

export function speedSelectors(p, choose) {
  return (
    <>
      {' '}
      {p.relays.length > 1 && choose('中转路径', 'relay', p.relays, String(settings.relay))}
      {p.choices.length > 1 && choose('测速出口', 'exit', p.choices, settings.exit)}
    </>
  )
}
export function speedControls(p, choose) {
  if (ui.state.staff || p.participants.length < 2) return ''
  return (
    <div className="observe-load">
      {p.live ? (
        <div className="observe-select">
          {choose(
            '测试负载',
            'load',
            [
              ['default', '默认负载'],
              ['custom', '自定义速率和时长'],
            ],
            settings.load,
          )}
          {p.custom && (
            <>
              {' '}
              <label>
                <span>
                  {p.udp ? 'UDP' : 'TCP'}
                  {' 速率上限（Mbit/s）'}
                </span>
                <input
                  data-observe="mbps"
                  type="number"
                  min="1"
                  max={p.max}
                  step="0.1"
                  required
                  inputMode="decimal"
                  defaultValue={profile[p.udp ? 'udp' : 'tcp'] ?? ''}
                  aria-describedby="observe-budget"
                />
              </label>
              {choose(
                '每方向目标时长',
                'seconds',
                Array.from({length: p.maxSeconds}, (_, i) => [String(i + 1), i + 1 + ' 秒']),
                String(settings.seconds),
              )}
            </>
          )}
          {p.custom && (
            <small>
              {'每方向最多 '}
              {p.maxSeconds}
              {' 秒，限 128 MiB。'}
              {p.maxSeconds === 5 ? '长时测速需要升级全部参与节点。' : ''}
            </small>
          )}
        </div>
      ) : (
        <small>旧版节点仅支持默认负载，完成后显示汇总。升级全部参与节点后可调速并查看实时曲线。</small>
      )}
      <div id="observe-budget" aria-live="polite">
        {speedBudget(p)}
      </div>
    </div>
  )
}
export function speedBudget(p) {
  return p.error ? (
    notice(p.error, 'warn')
  ) : (
    <div className="observe-budget">
      <strong>{p.budget}</strong>
      <small>
        {p.edges
          .map(
            e =>
              label(e.from) +
              ' → ' +
              label(e.to) +
              ' · ' +
              (e.auto ? t('自动选择，优先已核验端口') : '测速端口 ' + e.port),
          )
          .join('　')}
      </small>
    </div>
  )
}
function edgeText(e) {
  const local = e.port || e.probe_port,
    external = e.external || e.external_port || local
  const host = e.endpoint.replace(/:\d+$/, '')
  return (
    host + ':' + external + ' → ' + local + ' · ' + (e.verified ? t('已核验的相邻端口') : '测速端口 ' + local)
  )
}

export function speedConfirm(p) {
  return (
    <>
      {' '}
      {details([
        ['线路版本', p.request.revision],
        ['测速路径', p.participants.map(label).join(' → ')],
        ...p.edges.map(e => [label(e.from) + ' → ' + label(e.to), edgeText(e)]),
        ['负载预算', p.budget],
      ])}
      {p.preview && (
        <small data-i18n="">
          显示外部端口与本机端口。测试只使用空闲端口，执行时会复核。未验证的端口需要已有映射及防火墙放行。
        </small>
      )}
      {notice(
        '我已获得所有参与节点的测速授权。先上传再下载，合计用量按各段有效载荷计算，另有协议开销。测试不受业务限速控制，可能影响其他连接并计入主机用量。',
        'warn',
      )}
    </>
  )
}

// A stair step covers exactly one measured interval. Short final samples
// remain visible and inspection uses their actual elapsed time.
function intervals(samples = []) {
  let bytes = 0,
    start = 0
  return samples.map(p => {
    const value = {start, end: p.elapsed_us, mbps: (8 * (p.bytes - bytes)) / (p.elapsed_us - start)}
    bytes = p.bytes
    start = p.elapsed_us
    return value
  })
}

export function speedCurve(up, down) {
  const series = [
    ['upload', intervals(up?.samples)],
    ['download', intervals(down?.samples)],
  ]
  const points = series.flatMap(([, items]) => items)
  if (!points.length) return ''
  const seconds = Math.max(...points.map(p => p.end)) / 1e6
  const ceiling = Math.ceil(Math.max(1, ...points.map(p => p.mbps)) * 1.08)
  const x = t => ((100 * t) / (seconds * 1e6)).toFixed(3)
  const y = p => (99 - (98 * p.mbps) / ceiling).toFixed(3)
  return (
    <div className="observe-chart observe-curve">
      <div className="observe-legend">
        <span>
          {ceiling}
          {' Mbit/s'}
        </span>
        <span>按各方向接收时长对齐 · 每段为实测区间速率</span>
      </div>
      <svg viewBox="0 0 100 100" preserveAspectRatio="none" role="img" aria-label="上传与下载实测速率">
        <path
          d="M0 25H100M0 50H100M0 75H100"
          stroke="currentColor"
          opacity=".16"
          vectorEffect="non-scaling-stroke"
        />
        {series.map(
          ([dir, items], index) =>
            items.length > 0 && (
              <g key={index} className={'observe-' + textPart(dir)}>
                <path
                  d={items.map((p, i) => (i ? 'V' + y(p) : 'M0 ' + y(p)) + 'H' + x(p.end)).join(' ')}
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="2.5"
                  vectorEffect="non-scaling-stroke"
                />
                {items.map((p, index) => (
                  <path
                    key={index}
                    d={'M' + textPart(x(p.start)) + ' ' + textPart(y(p)) + ' H' + textPart(x(p.end))}
                    stroke="transparent"
                    strokeWidth="12"
                    vectorEffect="non-scaling-stroke"
                  >
                    <title>
                      {seriesName[dir]}
                      {' · '}
                      {rounded(p.start / 1e6)}–{rounded(p.end / 1e6)}
                      {' 秒 · '}
                      {rounded(p.mbps)}
                      {' Mbit/s'}
                    </title>
                  </path>
                ))}
              </g>
            ),
        )}
      </svg>
      <div className="observe-legend">
        <span>0 秒</span>
        <span>
          {rounded(seconds / 2)}
          {' 秒'}
        </span>
        <span>
          {rounded(seconds)}
          {' 秒'}
        </span>
      </div>
    </div>
  )
}

export function speedReport(row) {
  const speed = row.speed
  const failed = row.steps.some(s => s.result.status === 'failed')
  const up = row.steps[0]?.result.upload
  const down = row.steps.at(-1)?.result.download
  const hasData = !!(up || down)
  const progressing = row.steps.some(s => s.result.status === 'running')
  const phase = speed?.cancelled
    ? '测速已取消'
    : failed
      ? '测速未完成'
      : row.finished
        ? '测速完成'
        : down
          ? '正在下载'
          : progressing
            ? '已收到上传样本'
            : row.steps.some(s => s.result.status === 'ready')
              ? '等待连接'
              : '等待节点就绪'
  const direction = (dir, data) => (
    <div className={'observe-' + textPart(dir)}>
      <small>
        {seriesName[dir]}
        {' · '}
        {row.finished && !failed ? '平均' : '已接收平均'}
      </small>
      <strong>
        {data ? rounded(data.mbps) : '—'} <small>Mbit/s</small>
      </strong>
    </div>
  )
  return (
    <div className="observe-speed" data-finished={String(row.finished) ?? ''}>
      <div className="between">
        <div className="inline">
          {status(phase, failed ? 'bad' : row.finished ? 'ok' : 'muted')}
          {speed && (
            <small>
              {speed.relay_path ? '备用路径 ' + speed.relay_path : '主路径'}
              {speed.exit ? ' · 出口 ' + label(speed.exit) : ''}
              {' · '}
              {speed.mbps}
              {' Mbit/s · 每方向 '}
              {size(speed.bytes_per_direction)}
            </small>
          )}
        </div>
        {!row.finished &&
          speed &&
          !ui.state.staff &&
          button('observe-stop', '停止测速', 'pause', 'small red', row.id)}
        {row.finished &&
          !ui.state.staff &&
          button('observe-export', '导出 JSON', 'backup', 'small plain', row.id)}
      </div>
      {speed?.path?.length > 0 && !ui.state.staff && (
        <div className="measured-hops">
          {speed.path.map((e, index) => (
            <small key={index}>
              <b>
                {label(e.from)}
                {' → '}
                {label(e.to)}
              </b>
              {'　'}
              {edgeText(e)}
            </small>
          ))}
        </div>
      )}
      {failed && !speed?.cancelled && speed?.path?.length > 0 && !ui.state.staff && (
        <small>
          若中转仅映射部分端口，请在接收节点的端口池中指定空闲核验端口，并在上游节点重新核验中转来源。
        </small>
      )}
      {(hasData || speed?.live) && (
        <div className="observe-duplex">
          {direction('upload', up)}
          {direction('download', down)}
        </div>
      )}
      {speed?.live ? speedCurve(up, down) : <small>旧版测试仅提供汇总结果，未采集实时曲线。</small>}
      {failed && hasData && <small className="warn">仅保留中止前收到的读数。请检查各节点错误后重试。</small>}
    </div>
  )
}

export function exportSpeed(row) {
  if (!row?.finished || ui.state.staff || !row.kind.endsWith('-rate'))
    throw new Error('没有可导出的已结束测速记录')
  // Persisted snapshot, independent of any later route edits. No catalog,
  // listener credentials, per-step command IDs or other tests are exported.
  const {id, revision, service_id, entry, kind, hop, created, expires, finished, speed, steps} = row
  const data = {
    format: 'hopaxis-speed-v2',
    id,
    revision,
    service_id,
    entry,
    kind,
    hop,
    created,
    expires,
    finished,
    cancelled: !!speed?.cancelled,
    path: speed?.path ?? null,
    exit: speed?.exit ?? null,
    relay_path: speed?.relay_path ?? 0,
    load: speed
      ? {
          mbps: speed.mbps,
          seconds: speed.load?.seconds ?? null,
          bytes_per_direction: speed.bytes_per_direction,
        }
      : null,
    steps: steps.map(({node, target, receiver, relay, result}) => ({
      node,
      target,
      role: relay ? 'relay' : receiver ? 'receiver' : 'sender',
      status: result.status,
      error: result.error,
      upload: result.upload,
      download: result.download,
    })),
  }
  const link = document.createElement('a')
  link.href = URL.createObjectURL(
    new Blob([JSON.stringify(data, null, 2) + '\n'], {type: 'application/json'}),
  )
  link.download = 'hopaxis-speed-' + id + '.json'
  document.body.append(link)
  link.click()
  link.remove()
  setTimeout(() => URL.revokeObjectURL(link.href), 1000)
}
