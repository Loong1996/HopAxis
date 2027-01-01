import {mountRegion} from './react-root.js'
import {$, button, select, check, notice, status, details, title, stamp, empty} from './ui.js'
import {ui, request, driverName} from './state.js'
import {open, close, notify, report, copyField} from './sheet.js'
import {t} from './console-preferences.js'
import {english} from './i18n-en.js'
import {kernelLabels} from './kernels-en.js'

for (const [label, value] of Object.entries(kernelLabels))
  if (!Object.hasOwn(english, label)) english[label] = value

const endpoint = '/kernels'
const labels = {
  install: '安装',
  repair: '修复',
  upgrade: '升级',
  rollback: '回退',
  remove: '卸载',
  refresh: '重新检测',
}
const states = {
  ready: ['已就绪', 'ok'],
  missing: ['未安装', 'muted'],
  unavailable: ['不可用', 'bad'],
  unsupported: ['不支持', 'muted'],
  permission: ['缺权限', 'warn'],
  dependency: ['缺依赖', 'warn'],
  incompatible: ['版本不兼容', 'warn'],
  error: ['运行异常', 'bad'],
  unknown: ['尚未上报', 'muted'],
}
const phases = {
  pending: ['等待节点', 'warn'],
  running: ['正在执行', 'warn'],
  cancelling: ['正在取消', 'warn'],
  cancelled: ['已取消', 'muted'],
  succeeded: ['已确认', 'ok'],
  failed: ['执行失败', 'bad'],
  expired: ['任务已过期', 'muted'],
}
const sources = {
  controller: '控制器分发',
  offline: '本机离线目录',
  missing: '缺少同版驱动包',
  untrusted: '未指定可信清单',
}
const reasons = {
  missing_binary: '请安装兼容版本并核对程序路径。',
  probe_failed: '程序探测失败，请核对依赖库和运行权限。',
  runtime_missing: '请检查运行库和动态加载器。',
  not_executable: '请核对文件权限、所属用户和挂载执行权限。',
  version: '当前版本不在本版 HopAxis 的兼容范围内。',
  module: '请核对 Nginx Stream 模块或 socat 的 TCP 支持。',
  linux: '此驱动仅支持 Linux。',
  integrity: '程序校验失败，请检查数据卷后进行修复。',
  index: '本机安装记录异常，已保留现有文件。',
  net_admin: '缺少 CAP_NET_ADMIN。请在本机评估授权，不会自动修改防火墙。',
  forwarding: '本机尚未启用 IPv4 转发。',
  iptables_restore: '缺少 iptables-restore。',
  local_flag: '此功能已在节点本机关闭。',
  fxp_license: 'FXP 需要本机合法授权的程序、校验摘要和受信对端。',
  external_profile: '需要在本机配置已授权的外部传输服务。',
  worker_failed: '监听进程异常，请先核对该节点的服务日志。',
  legacy: '旧版节点仅显示已上报的能力。请先通过节点维护升级。',
}
const driver = key => (key === 'gost-relay' ? 'GOST Relay' : key === 'native' ? 'Native' : driverName(key))
const text = value => <span data-i18n="">{value}</span>
const code = value => (
  <code className="kernel-code" data-i18n-skip="">
    {value}
  </code>
)
const active = task => ['pending', 'running', 'cancelling'].includes(task.status)
const external = key => ['realm', 'gost'].includes(key)
const bundled = key => ['native', 'gost-relay'].includes(key)
let selected = '',
  filter = '',
  timer,
  sequence = 0
const data = () => $('#kernel-list')?.directory
const choose = () => data()?.nodes.find(n => n.id === selected)
const busy = node => data()?.tasks.some(job => job.node === node.id && active(job))

Object.assign(english, {
  可选传输组件: 'Optional transports',
  '仅在受管原生 Node 上操作。先核对本版 install.sh，再在节点终端执行所需的命令。安装后手动重启节点。':
    'Run only on a managed native Node. Verify install.sh for your release, run the chosen command on the node and restart it manually.',
  'FXP 使用固定版本及摘要，要求隔离本机并信任出口和全部相邻对端。不要在共享主机上启用。':
    'FXP uses an exact version and digest. Isolate the host and trust every adjacent peer and exit. Keep it off on shared hosts.',
  '独立组件包含对应源码。启用专网和批准对端仍需另行授权。':
    'The standalone component includes its source. Enabling a private network and its allowed peers requires separate authorization.',
  '离线安装需在命令末尾补充 --offline 和可信目录。FXP 程序需单独从上游准备。':
    'Append --offline and the trusted directory for offline installation. Obtain the FXP runtime separately from its publisher.',
})
function transportHelp() {
  open({
    title: '可选传输组件',
    body: (
      <>
        {' '}
        <p data-i18n="">
          仅在受管原生 Node 上操作。先核对本版 install.sh，再在节点终端执行所需的命令。安装后手动重启节点。
        </p>
        {notice(
          text('FXP 使用固定版本及摘要，要求隔离本机并信任出口和全部相邻对端。不要在共享主机上启用。'),
          'warn',
        )}
        {copyField(
          'install-fxp',
          'FXP · amd64 / arm64',
          'sudo sh ./install.sh --tools-only --tools fxp --fxp-release --trusted-fxp-peers',
        )}
        <p data-i18n="">独立组件包含对应源码。启用专网和批准对端仍需另行授权。</p>
        {copyField(
          'install-fxwg',
          'ForwardxWG · amd64 / arm64 / armv7',
          'sudo sh ./install.sh --tools-only --tools forwardxwg --allow-forwardxwg',
        )}
        <small data-i18n="">离线安装需在命令末尾补充 --offline 和可信目录。FXP 程序需单独从上游准备。</small>
      </>
    ),
  })
}
function view() {
  return (
    <>
      {' '}
      {title(
        '转发内核管理',
        '查看节点实际驱动，单独管理外置 Realm 和 GOST。HopAxis 本体升级仍在节点维护中进行。',
        <div className="page-actions inline kernel-actions">
          {button('kernel-transports', '可选传输组件', 'package', 'small')}
          {button('page', '全站转发方式', 'lock', 'small', 'target-policy')}
          {button('kernel-batch', '批量维护', 'layers')}
          {button('kernel-batch', '仅安装缺失内核', 'package', 'primary', 'install')}
        </div>,
      )}
      <div id="kernel-list">
        <p role="status" data-i18n="">
          正在读取内核状态…
        </p>
      </div>
    </>
  )
}

function allowed(node, item, action) {
  if (!node?.supported || busy(node)) return false
  if (action === 'refresh') return true
  if (!external(item.driver) || node.os !== 'linux' || !['amd64', 'arm64', 'armv7'].includes(node.arch))
    return false
  if (!node.allowed?.includes(['install', 'remove'].includes(action) ? action : 'upgrade')) return false
  if (action === 'remove') return item.managed && !item.active
  if (action === 'rollback') return !!(item.managed && item.previous)
  if (!['controller', 'offline'].includes(node.source)) return false
  if (action === 'install') return item.state === 'missing' && !item.active
  if (action === 'repair') return item.state !== 'missing' || item.managed
  return action === 'upgrade' && item.state === 'incompatible' && item.latest && item.version !== item.latest
}

function operations(node, item) {
  return ['install', 'upgrade', 'repair', 'rollback', 'remove'].filter(a => allowed(node, item, a))
}

function renderRow(n, item) {
  const list = operations(n, item)
  const available = list.includes('install')
    ? 'install'
    : list.includes('upgrade')
      ? 'upgrade'
      : list.includes('repair') && item.state !== 'ready'
        ? 'repair'
        : ''
  return (
    <div className="kernel-row" role="row" data-kernel={item.driver ?? ''}>
      <div role="cell">
        <strong>{driver(item.driver)}</strong>
        <small data-i18n="">
          {bundled(item.driver)
            ? '内置'
            : item.managed
              ? '本机受管'
              : external(item.driver)
                ? '外置程序'
                : '本机依赖'}
        </small>
      </div>
      <div role="cell">{status(...(states[item.state] || states.unknown))}</div>
      <div role="cell">
        <small className="kernel-mobile" data-i18n="">
          当前 / 最新兼容
        </small>
        {code((item.version || '—') + ' / ' + (item.latest || '—'))}
      </div>
      <div role="cell">
        <small className="kernel-mobile" data-i18n="">
          监听数
        </small>
        {item.active || 0}
      </div>
      <div role="cell" className="inline">
        {available &&
          button('kernel-operate', labels[available], 'package', 'small', available + '/' + item.driver)}
        {button('kernel-details', '详情', 'eye', 'small plain', item.driver)}
      </div>
    </div>
  )
}

function history(jobs) {
  return (
    <section className="surface block">
      <div className="between">
        <h2 data-i18n="">内核任务</h2>
        {button('kernel-reload', '刷新', 'refresh', 'small plain')}
      </div>
      {jobs.length
        ? jobs.map((j, index) => (
            <div key={index} className="between record">
              <div className="kernel-summary">
                <strong data-i18n-skip="">{j.node}</strong>
                <span>
                  {text(labels[j.action])}
                  {' · '}
                  {j.targets.map(x => driver(x.driver)).join(' / ')}
                </span>
                <small>{stamp(j.updated)}</small>
                {j.error && (
                  <small className="kernel-error" data-i18n="">
                    {j.error}
                  </small>
                )}
              </div>
              <div className="inline">
                {status(...(phases[j.status] || phases.pending))}
                {['pending', 'running'].includes(j.status) &&
                  button('kernel-cancel', '取消任务', 'close', 'small red', j.id)}
                {['failed', 'expired', 'cancelled'].includes(j.status) &&
                  button('kernel-retry', '重试', 'refresh', 'small', j.id)}
                {button('kernel-log', '回执', 'layers', 'small plain', j.id)}
              </div>
            </div>
          ))
        : empty('layers', '暂无内核任务', '提交后可在这里确认每台节点的结果。')}
    </section>
  )
}

function render() {
  const box = $('#kernel-list'),
    directory = data()
  if (!box || !directory) return
  const {nodes, tasks} = directory
  if (!nodes.length) {
    mountRegion(
      box,
      empty('node', '暂无节点', '请先接入节点。', button('page', '节点维护', 'tools', '', 'maintenance')),
    )
    return
  }
  const n = choose() || nodes.find(node => node.online) || nodes[0]
  selected = n.id
  const rows = n.items.filter(
    item =>
      !filter ||
      (filter === 'attention' && item.state !== 'ready') ||
      (filter === 'ready' && item.state === 'ready') ||
      (filter === 'active' && item.active),
  )
  mountRegion(
    box,
    <>
      {' '}
      <section className="surface block kernel-card">
        <div className="kernel-selectors">
          {select(
            '节点',
            'kernelNode',
            nodes.map(v => [v.id, (v.name || v.id) + (v.name && v.name !== v.id ? ' · ' + v.id : '')]),
            n.id,
          )}
          {select(
            '筛选',
            'kernelFilter',
            [
              ['', '全部内核'],
              ['attention', '需检查'],
              ['ready', '已就绪'],
              ['active', '使用中'],
            ],
            filter,
          )}
          {n.supported && !busy(n)
            ? button('kernel-scan', '重新检测', 'refresh')
            : button('kernel-reload', '刷新', 'refresh')}
        </div>
        <div className="between">
          <div className="inline">
            {status(n.online ? '在线' : '离线', n.online ? 'ok' : 'warn')}
            {code([n.os, n.arch, n.version].filter(Boolean).join(' · ') || '—')}
            <small data-i18n="">{sources[n.source] || sources.missing}</small>
          </div>
          <small>
            {text('最近检测')}
            {'　'}
            {n.checked ? stamp(n.checked) : '—'}
          </small>
        </div>
        {!n.supported
          ? notice(
              text(n.online ? '正在等待可维护的节点上报。旧版节点需先升级。' : '节点离线，显示上次报告。'),
              'warn',
            )
          : !n.allowed?.length
            ? notice(text('本机仅允许检测。要更改外置驱动，请先在节点上授权。'))
            : n.source === 'missing' || n.source === 'untrusted'
              ? notice(
                  <>
                    {' '}
                    {text('请配置本机可信清单，并准备与 HopAxis 版本匹配的驱动包。')}
                    {button('page', '准备节点安装包', 'package', 'small plain', 'node-packages')}
                  </>,
                  'warn',
                )
              : ''}
        <div className="kernel-table" role="table" aria-label="转发内核">
          <div className="kernel-row kernel-head" role="row">
            {['内核', '状态', '当前 / 最新兼容', '监听数', '操作'].map((k, index) => (
              <strong key={index} role="columnheader" data-i18n="">
                {k}
              </strong>
            ))}
          </div>
          {rows.map(i => renderRow(n, i))}
        </div>
        {!rows.length && empty('search', '没有匹配的内核', '请调整筛选条件。')}
        <small data-i18n="">GOST Relay 为内置自管隧道。仅外置 GOST 直转依赖独立程序。</small>
      </section>
      {history(tasks.slice(0, 100))}
    </>,
  )
  $('[name=kernelNode]', box).onchange = e => {
    selected = e.target.value
    render()
  }
  $('[name=kernelFilter]', box).onchange = e => {
    filter = e.target.value
    render()
  }
}

async function mount() {
  clearTimeout(timer)
  const box = $('#kernel-list'),
    id = ++sequence
  if (!box) return
  const directory = await request(endpoint)
  if (id !== sequence || !box.isConnected) return
  box.directory = directory
  render()
  if (directory.tasks.some(active) || directory.nodes.some(n => n.online && !n.checked)) {
    timer = setTimeout(() => {
      if (box.isConnected) mount().catch(report)
    }, 3000)
  }
}

function showDetails(id) {
  const n = choose(),
    item = n?.items.find(i => i.driver === id)
  if (!item) return
  const ops = operations(n, item)
  open({
    title: driver(id) + ' · ' + (n.name || n.id),
    body: (
      <>
        {' '}
        {details([
          ['状态', status(...(states[item.state] || states.unknown))],
          ['当前版本', code(item.version || '—')],
          ['最新兼容版本', code(item.latest || '—')],
          ['回退版本', code(item.previous || '—')],
          ['程序路径', item.path ? code(item.path) : bundled(id) ? text('内置') : '—'],
          ['监听数', item.active || 0],
          ['最近检测', n.checked ? stamp(n.checked) : '—'],
          ['安装来源', text(sources[n.source] || sources.missing)],
          ['本机授权', n.allowed?.length ? n.allowed.map(k => t(labels[k])).join(' / ') : text('仅检测')],
        ])}
        {item.reason && notice(text(reasons[item.reason] || '请核对节点日志。'), 'warn')}
        {item.active > 0 && notice(text('使用中的内核禁止直接卸载。切换前须确认监听影响。'), 'warn')}
        {!external(id) && notice(text('此项由本体或本机系统维护，面板只读取状态。'))}
        {external(id) &&
          !item.managed &&
          item.state === 'ready' &&
          notice(text('已有系统程序由本机维护，不会被直接删除或覆盖。'))}
        {item.latest &&
          ops.some(a => ['install', 'upgrade', 'repair'].includes(a)) &&
          select(
            '指定兼容版本',
            'kernelVersion',
            [[item.latest, driver(id) + ' ' + item.latest]],
            item.latest,
          )}
        <div className="inline kernel-ops">
          {ops.map(action =>
            button(
              'kernel-operate',
              labels[action],
              action === 'remove' ? 'trash' : 'package',
              action === 'remove' ? 'red' : '',
              action + '/' + id,
            ),
          )}
        </div>
      </>
    ),
  })
}

function target(n, item, action) {
  const version =
    action === 'rollback'
      ? item.previous
      : ['install', 'upgrade', 'repair'].includes(action)
        ? item.latest
        : ''
  return {node: n.id, driver: item.driver, ...(version ? {version} : {})}
}

async function preview(action, targets, push = false) {
  if (!targets.length) throw new Error(t('请至少选择一项内核。'))
  const requestBody = {action, targets}
  const plan = await request(endpoint + '/preview', requestBody)
  const impact = plan.impact || []
  open({
    title: '内核变更预览',
    push,
    danger: action === 'remove' || !!impact.length,
    body: (
      <>
        {' '}
        <p>
          {text(labels[action])}
          {' · '}
          {text('确认有效至')} {stamp(plan.expires)}
        </p>
        {plan.targets.map((row, index) => (
          <div key={index} className="between record">
            <strong data-i18n-skip="">{row.node}</strong>
            <span>
              {driver(row.driver)} {code(row.version || '')}
            </span>
          </div>
        ))}
        {plan.skipped?.length > 0 && notice(text('已就绪的内核将跳过。'))}
        {impact.length > 0 && (
          <>
            {' '}
            {notice(text('切换可能中断下列监听的现有连接。'), 'warn')}
            {impact.map((x, index) => (
              <p key={index}>
                {code(x.node)}
                {' · '}
                {driver(x.driver)}
                {' · '}
                {text('监听数')} {x.count}
              </p>
            ))}
            {check('我已确认连接影响和维护窗口', 'impact', false)}
          </>
        )}
        {plan.targets.length > 0 && check('已核对节点、版本和操作范围', 'approved', false)}
      </>
    ),
    apply: '确认执行',
    confirm: plan.targets.length
      ? async d => {
          if (!d.has('approved') || (impact.length && !d.has('impact')))
            throw new Error(t('请逐项核对影响并确认。'))
          await request(endpoint + '/apply', {
            ...requestBody,
            review: plan.review,
            confirm_impact: !!impact.length,
          })
          close()
          notify(t('内核任务已提交，请查看节点回执。'))
          await mount()
        }
      : null,
  })
}

function operate(key) {
  const [action, id] = key.split('/'),
    n = choose(),
    item = n?.items.find(v => v.driver === id)
  if (!item || !allowed(n, item, action)) throw new Error(t('节点状态已变化，请刷新。'))
  const row = target(n, item, action)
  const version = $('#sheet [name=kernelVersion]')?.value
  if (version && ['install', 'repair', 'upgrade'].includes(action)) {
    if (version !== item.latest) throw new Error(t('节点状态已变化，请刷新。'))
    row.version = version
  }
  return preview(action, [row], !!$('#sheet')?.open)
}

function batch(initial) {
  const directory = data()
  if (!directory) return
  const entries = Object.entries(labels)
  open({
    title: '批量内核维护',
    apply: '预览变更',
    body: (
      <>
        {' '}
        {select('操作', 'kernelAction', entries, initial || 'install')}
        <div id="kernel-batch-list"></div>
      </>
    ),
    confirm: d => {
      const targets = d.getAll('kernelTarget').map(value => JSON.parse(value))
      return preview(d.get('kernelAction'), targets, true)
    },
  })
  const selectAction = $('#sheet [name=kernelAction]')
  const refresh = () => {
    const action = selectAction.value
    const choices = directory.nodes.flatMap(n =>
      n.items
        .filter(i => allowed(n, i, action) && (action !== 'refresh' || i.driver === 'native'))
        .map(i => target(n, i, action)),
    )
    mountRegion(
      $('#kernel-batch-list'),
      choices.length ? (
        <div className="checks">
          {choices.map((row, index) => (
            <label key={index} className="check">
              <input name="kernelTarget" type="checkbox" defaultValue={JSON.stringify(row) ?? ''} />
              <span>
                <strong data-i18n-skip="">{row.node}</strong>
                <small>
                  {action === 'refresh' ? text('全部内核') : driver(row.driver)} {row.version || ''}
                </small>
              </span>
            </label>
          ))}
        </div>
      ) : (
        notice(text('没有符合条件的内核。请核对节点状态、授权和安装包。'))
      ),
    )
  }
  selectAction.onchange = refresh
  refresh()
}

function task(id) {
  return data()?.tasks.find(j => j.id === id)
}
function log(id) {
  const j = task(id)
  if (!j) return
  open({
    title: '内核任务回执',
    body: (
      <>
        {' '}
        {details([
          ['任务 ID', code(j.id)],
          ['节点', code(j.node)],
          ['操作', text(labels[j.action])],
          ['状态', status(...phases[j.status])],
          ['内核', j.targets.map(t => driver(t.driver) + ' ' + (t.version || '')).join(' / ')],
          ['创建时间', stamp(j.created)],
          ['最近更新', stamp(j.updated)],
        ])}
        {j.error && notice(text(j.error), 'warn')}
      </>
    ),
  })
}
function cancel(id) {
  const j = task(id)
  if (!j || !active(j)) return
  open({
    title: '取消内核任务',
    apply: '确认取消',
    danger: true,
    body: notice(text('已完成的切换不会被自动撤销。请等待节点确认取消结果。'), 'warn'),
    confirm: async () => {
      await request(endpoint + '/' + encodeURIComponent(id) + '/cancel', {})
      close()
      await mount()
    },
  })
}
export function showKernelNode(id) {
  selected = id
  filter = ''
  close()
  return ui.navigate('kernels')
}
export const kernels = {
  id: 'kernels',
  label: '转发内核管理',
  group: '节点运维',
  icon: 'stack',
  view,
  mount,
  actions: {
    'kernel-transports': transportHelp,
    'kernel-node': showKernelNode,
    'kernel-batch': batch,
    'kernel-details': showDetails,
    'kernel-operate': operate,
    'kernel-scan': () => preview('refresh', [{node: selected, driver: 'native'}]),
    'kernel-reload': mount,
    'kernel-log': log,
    'kernel-cancel': cancel,
    'kernel-retry': id => {
      const j = task(id)
      if (j) return preview(j.action, j.targets)
    },
  },
}
export default kernels
