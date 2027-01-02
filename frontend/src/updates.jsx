import {paint} from './live-dom.js'
import {browse, historyWave} from './updates-history.js'
import {versionNodes, versionHint, chooseVersion} from './node-versions.js'
import {$, icon, symbol, title, button, input, check, notice, status, stamp, details} from './ui.js'
import {ui, request, name} from './state.js'
import {open, close, notify, copyField} from './sheet.js'

const sources = {
  github: 'GitHub 正式发布',
  offline: '本机离线目录',
  index: '自建版本索引',
  manual: '仅手动指定版本',
  mirrors: '镜像优先',
  'mirrors-only': '仅使用镜像',
}
const phases = {
  starting: '正在连接更新服务',
  downloading: '获取并校验制品',
  preparing: '暂停写入并备份',
  switching: '切换版本并检查健康状态',
  recovering: '目标版本未就绪，正在恢复',
  blocked: '需要检查宿主机',
}
const resultNames = {succeeded: '已完成', failed: '未执行', reverted: '已自动恢复'}
let timer
const records = new WeakMap()
function section() {
  return $('#updates')
}
function view() {
  return (
    <>
      {' '}
      {title(
        '更新中心',
        '管理控制器版本、转发节点和更新记录。',
        <div className="actions">
          {button('settings-edit', '检查来源', 'settings', 'plain', 'updates-source')}
          {button('updates-check', '检查更新', 'refresh', 'primary')}
        </div>,
      )}
      <div id="updates" aria-busy="true">
        <section className="surface block">正在获取版本…</section>
      </div>
    </>
  )
}
function row(title, detail, action) {
  return (
    <div className="up-row">
      <div>
        <h3>{title}</h3>
        <p>{detail}</p>
      </div>
      <div className="actions">{action}</div>
    </div>
  )
}
function instructions(d) {
  const label = d.index === 'manual' ? '当前只接受手动指定版本。可在“检查来源”设置 HTTPS 版本索引。' : ''
  return (
    <>
      {' '}
      <h3>原生部署</h3>
      <p>
        <span data-i18n="">
          在主机部署工作台准备更新权限配置，再在本机应用。服务保留上一版程序，仅支持 Linux 正式版本。
        </span>
        {button('host-settings', '主机部署工作台', 'settings', 'small', 'panel')}
      </p>
      {copyField(
        'update-enable-native',
        'Linux 安装目录 · 仅预检',
        'sudo sh setup-updates.sh native controller',
      )}
      <h3>Docker Compose</h3>
      <p>
        一次性配置控制器专用通信目录和宿主机更新服务。只允许操作明确授权的 Compose 服务。请勿将 Docker
        套接字挂载给面板。
      </p>
      {copyField(
        'update-enable-docker',
        'Linux 宿主机 · 仅预检',
        'sudo sh setup-updates.sh docker controller --project hopaxis-panel --file /opt/hopaxis/compose.yaml',
      )}
      <p>
        {'先核对安装包和主机配置，替换实际项目名和绝对路径。确认预检通过后，加 '}
        <code>--apply</code>
        {' 执行首次接入。会短暂重启对应服务。'}
      </p>
      <p>{label}</p>
      <p>
        {'完整步骤请查看发行包中的 '}
        <code>docs/update-center.md</code>。
      </p>
    </>
  )
}
export function upgradeReady(d) {
  return (
    !!d?.connected &&
    d.supported &&
    d.host.version === d.current &&
    !d.submitted &&
    !d.host.task &&
    d.host.phase === 'idle'
  )
}
export function releaseIndicator(info) {
  if (info.release_state) return info.release_state
  if (!info.supported || info.index === 'manual' || info.settings.error || !info.settings.release?.tag_name)
    return 'unknown'
  return info.available
    ? 'available'
    : info.settings.release.tag_name === info.current
      ? 'current'
      : 'unknown'
}
let generation = 0
function broadcast(d) {
  ui.releaseState = releaseIndicator(d)
  window.dispatchEvent(new CustomEvent('hopaxis-release', {detail: d}))
}
function render(box, d) {
  if (!box?.isConnected || ui.page !== 'updates') return
  records.set(box, d)
  broadcast(d)
  const {host: h, settings: s, available, current, connected} = d
  const release = s.release || {}
  const busy = !!d.submitted || !!h.task || h.phase === 'starting'
  const authorized = upgradeReady(d)
  const checked = stamp(s.checked_at) !== '—'
  const latest = d.index === 'manual' ? '' : release.tag_name
  const previous = h.previous
  const mode = h.mode === 'docker' ? 'Docker Compose' : h.mode === 'native' ? 'Linux 原生' : '未接入更新服务'
  const checkedText =
    d.index === 'manual'
      ? '未配置版本索引'
      : s.error
        ? '上次检查未成功'
        : !checked
          ? '尚未检查版本'
          : !d.supported
            ? '开发版本'
            : available
              ? '有新版本'
              : '已是最新版本'
  const ready = versionNodes()
  const manual = d.index === 'manual'
  const checkNow = $('main [data-do=updates-check]')
  if (checkNow) checkNow.hidden = manual
  const kept = $('details.up-notes', box)?.open
  const last = h.history?.[0]
  box.setAttribute('aria-busy', 'false')
  paint(
    box,
    <>
      {' '}
      <section className="surface up-overview">
        <div className="up-release">
          {symbol('up')}
          <div className="up-copy">
            <div className="inline">
              <h2>
                {'HopAxis '}
                {current}
              </h2>
              {status(checkedText, s.error ? 'warn' : checked && d.supported ? 'ok' : 'muted')}
            </div>
            <p>
              {mode}
              {' · '}
              {connected ? '更新服务在线' : h.mode ? '更新服务离线' : '仅检查版本'}
            </p>
            <small>
              {sources[d.index]}
              {!manual && checked ? ' · ' + stamp(s.checked_at) : ''}
            </small>
          </div>
          {authorized &&
            !manual &&
            available &&
            button(
              'updates-preview',
              <>
                {' '}
                {'升级到 '}
                {latest}
              </>,
              'up',
              'primary',
              latest,
            )}
          {!authorized && !busy && button('updates-help', '启用方式', 'info', 'plain')}
        </div>
        {s.error && notice(s.error, 'warn')}
        {h.error && notice(h.error, 'warn')}
        {busy && (
          <div className="up-progress" role="status">
            {icon('refresh')} <strong>{phases[h.phase] || '已提交，等待本机接收'}</strong>
            {h.task && (
              <span>
                {h.task.from}
                {' → '}
                {h.task.target}
              </span>
            )}
            <p>切换期间面板会短暂断开。恢复后请重新登录，以更新记录为准。</p>
          </div>
        )}
        {latest && (
          <details className="up-notes" open={!!kept}>
            <summary>
              {latest}
              {'　发布说明'}
            </summary>
            <pre data-i18n-skip="">{release.body || '此版本未提供说明。'}</pre>
          </details>
        )}
        {manual && notice('当前只接受手动指定版本。可在“检查来源”设置 HTTPS 版本索引。')}
        {(!manual || s.automatic) &&
          row(
            '自动检查',
            <> 每 12 小时检查一次，有新版本时显示提醒。安装前需要你确认。</>,
            button('updates-auto', s.automatic ? '关闭自动检查' : '开启自动检查', 'bell', 'small plain'),
          )}
        {authorized &&
          row(
            '指定版本',
            '可输入更高的正式版本号。只接受本机配置的可信发布源。',
            button('updates-target', '选择版本', 'package', 'small plain'),
          )}
        {row(
          '版本历史',
          '浏览正式版说明，分别选择控制器和节点版本并核对回退影响。',
          button('history-page', '浏览与回退', 'history', 'small', '1'),
        )}
        {row(
          '回退兼容性',
          '核对 v2.2.0 无法安全接管的授权、监听和交易。',
          button('updates-compat', '检查兼容性', 'history', 'small'),
        )}
        {row(
          '回滚控制器',
          previous ? (
            <>
              {' '}
              {'可返回 '}
              {previous}，保留现有数据。
            </>
          ) : (
            '首次成功升级后，此处会保留上一版程序。'
          ),
          authorized && previous && button('updates-rollback', '回滚到上一版', 'history', 'small', previous),
        )}
      </section>
      <section className="surface block">
        <div className="between">
          <h2>转发节点</h2>
          {button('page', '维护记录', 'next', 'plain small', 'maintenance')}
        </div>
        <p>
          {ready.length}
          {' / '}
          {ui.state.nodes.length}
          {' 个节点在线且已授权升级。更新会短暂中断所选节点的转发。'}
        </p>
        {ready.length > 0 && (
          <div className="actions">
            {button('updates-nodes', '升级节点', 'up', 'small primary', 'upgrade')}
            {versionNodes(true).length > 0 &&
              button('updates-nodes', '回滚节点', 'history', 'small', 'rollback')}
          </div>
        )}
        {ready.slice(0, 8).map(n =>
          row(
            name('nodes', n.id),
            n.drivers.includes('docker-updates-v1') ? 'Docker Compose' : 'Linux 原生',
            <small data-i18n-skip="">
              {n.version}
              {n.update ? ' · ' + versionHint(n) : ''}
            </small>,
          ),
        )}
        {ready.length > 8 && (
          <small>
            {'另有 '}
            {ready.length - 8}
            {' 个节点可在节点维护中查看。'}
          </small>
        )}
      </section>
      <section className="surface block">
        <h2>控制器更新记录</h2>
        {!last && <p>暂无记录。切换前会自动备份，回滚不会覆盖现有数据库。</p>}
        {(h.history || []).map((r, index) => (
          <details key={index} className="up-notes">
            <summary>
              {status(resultNames[r.status] || r.status, r.status === 'succeeded' ? 'ok' : 'warn')} {r.from}
              {' → '}
              {r.target} <small>{stamp(r.finished)}</small>
            </summary>
            <p>{r.detail}</p>
            {r.backup && (
              <p>
                {'备份文件　'}
                <code>update-backups/{r.backup}</code>
              </p>
            )}
          </details>
        ))}
      </section>
    </>,
  )
  clearTimeout(timer)
  if (busy && connected)
    timer = setTimeout(() => {
      if (box.isConnected)
        load(box).catch(e => {
          if (!box.isConnected) return
          if (e.status === 401) window.dispatchEvent(new Event('session-expired'))
          else $('#unavailable').hidden = false
        })
    }, 1500)
}
async function load(box) {
  const current = ++generation
  const info = await request('/updates')
  if (current === generation) render(box, info)
}
async function mount() {
  const box = section()
  if (box) await load(box)
}
window.addEventListener('configuration-saved', event => {
  if (event.detail === 'updates-source' && section()) mount().catch(e => notify(e.message, true))
})
export async function checkNow() {
  const box = section()
  const trigger = $('main [data-do=updates-check]')
  if (trigger) trigger.setAttribute('data-checking', 'true')
  try {
    const updated = await request('/updates/check', {})
    generation++
    if (box?.isConnected && ui.page === 'updates') render(box, updated)
    else if (ui.state) broadcast(updated)
    if (updated.settings.error) notify(updated.settings.error, true)
    else notify(updated.available ? '发现新版本' : '已完成版本检查')
    return updated
  } finally {
    trigger?.removeAttribute('data-checking')
  }
}
function automatic() {
  const box = section(),
    d = records.get(box)
  if (!d) return
  const enable = !d.settings.automatic
  open({
    title: enable ? '开启自动检查' : '关闭自动检查',
    apply: enable ? '开启' : '关闭',
    body: notice(
      enable ? <> 将定期读取{sources[d.index]}。只检查版本，不会自动安装或重启。</> : '关闭后仍可手动检查。',
    ),
    confirm: async () => {
      const next = await request('/updates/settings', {revision: d.settings.revision, automatic: enable})
      close()
      render(box, next)
      notify(enable ? '已开启自动检查' : '已关闭自动检查')
    },
  })
}
export async function preview(action, version, source) {
  const box = section(),
    d = source || records.get(box)
  if (!d) return
  const p = await request('/updates/preview', {
    action,
    version,
    current: d.current,
    revision: ui.state.revision,
  })
  if (!ui.state || (!source && !box.isConnected)) return
  const back = action === 'rollback' || action === 'downgrade'
  open({
    title: back ? '确认回滚控制器' : '确认升级控制器',
    apply: back ? '备份并回滚' : '备份并升级',
    danger: back,
    body: (
      <>
        {' '}
        {details([
          ['当前版本', p.current],
          ['目标版本', p.version],
          ['配置版本', p.revision],
          ['执行方式', d.host.mode === 'docker' ? 'Docker Compose' : 'Linux 原生'],
          ['发布制品', action === 'rollback' ? '本机上一版' : sources[d.host.source]],
        ])}
        {notice(
          '切换前自动备份。面板会短暂断开，独立 Node 按已确认的配置继续转发。未通过启动检查时将尝试自动恢复。',
          'warn',
        )}
        {back && notice('仅回滚程序，数据库不会还原。请确认目标版本能读取现有数据。', 'warn')}
        {input('管理员密码', 'password', '', {
          type: 'password',
          required: true,
          autoComplete: 'current-password',
        })}
        {p.mfa && input('动态码或恢复码', 'otp', '', {required: true, autoComplete: 'one-time-code'})}
        {!back && d.sync_host && notice('面板启动成功后，同步升级宿主机命令和监管服务。')}
        {check('已核对目标版本和切换影响', 'confirm', false)}
      </>
    ),
    confirm: async (values, form) => {
      if (!values.has('confirm')) throw new Error('请确认版本和影响范围。')
      try {
        await request('/updates/apply', {
          ticket: p.ticket,
          ...(!back && d.sync_host ? {sync_host: true} : {}),
          password: values.get('password'),
          otp: values.get('otp') || '',
          confirm: true,
        })
      } finally {
        form.elements.password.value = ''
        if (form.elements.otp) form.elements.otp.value = ''
      }
      close()
      notify('已提交更新任务，正在等待本机确认。')
      if (source && !section()) ui.navigate('updates')
      else await mount()
    },
  })
}
function target() {
  open({
    title: '指定正式版本',
    apply: '核对版本',
    body: input(
      '目标版本',
      'version',
      '',
      {required: true, placeholder: 'v2.x.y', pattern: 'v2[.][0-9]{1,4}[.][0-9]{1,4}'},
      '输入版本号即可，不接受自定义下载地址。',
    ),
    confirm: v => preview('upgrade', v.get('version').trim()),
  })
}
function updateNodes(kind) {
  const d = records.get(section())
  if (d)
    chooseVersion(
      kind,
      d.supported ? d.current : '',
      true,
      d.available && d.index !== 'manual' ? d.settings.release.tag_name : '',
    )
}
export default {
  id: 'updates',
  label: '更新中心',
  group: '系统运维',
  icon: 'up',
  view,
  mount,
  actions: {
    'history-page': page => browse(+page, records.get(section())?.index === 'manual'),
    'history-panel': v => {
      $('#sheet [name=panel]').value = v
    },
    'history-node': v => {
      $('#sheet [name=node]').value = v
    },
    'history-back': v => preview('downgrade', v),
    'history-wave': historyWave,
    'updates-check': checkNow,
    'updates-auto': automatic,
    'updates-target': target,
    'updates-nodes': updateNodes,
    'updates-compat': async () => {
      const d = await request('/updates/compatibility')
      open({
        title: '回退兼容性',
        body: (
          <>
            {' '}
            <p>{d.target}</p>
            {d.blocking.length
              ? d.blocking.map(x => notice(x, 'warn'))
              : notice('当前未发现阻断项。切换前仍需备份并核对节点版本。')}
          </>
        ),
      })
    },
    'updates-preview': v => preview('upgrade', v),
    'updates-rollback': v => preview('rollback', v),
    'updates-help': () => {
      const d = records.get(section())
      if (d) open({title: '启用一键升级与回滚', body: instructions(d)})
    },
  },
}
