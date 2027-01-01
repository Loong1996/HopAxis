import {appendRegion} from './react-root.js'
import {paint} from './live-dom.js'
import {packageProgress, sshUpgrade} from './update-delivery.js'
import {updateLabel} from './node-permissions.js'
import {waveStatus, origin, removal} from './maintenance-actions.js'
import {chooseVersion, versionNodes} from './node-versions.js'
import {$, button, check, title, stamp, input, select, notice, status, empty} from './ui.js'
import {ui, name, request, catalog, node, nodeStatus} from './state.js'
import {open, close, notify, copyField} from './sheet.js'

import {showInstall} from './install-wizard.js'

const kinds = {proxy: '管理代理', upgrade: '版本升级', rollback: '版本回退'}
const actions = {...kinds, 'repair-exec': '升级权限修复', cleanup: '在线清理', downgrade: '指定版本回退'}
const states = {
  pending: ['等待节点', 'warn'],
  succeeded: ['已确认', 'ok'],
  failed: ['执行失败', 'bad'],
  expired: ['任务已过期', 'muted'],
  revoked: ['身份已撤销', 'muted'],
}
function manageable(n) {
  return n.online && !n.diverged && !n.update?.busy && n.drivers?.includes('maint-v1')
}
function view() {
  const nodes = catalog().nodes
  const ready = versionNodes().length
  const canProxy = ui.state.nodes.some(manageable)
  const create = button('new-nodes', '安装新节点', 'add', 'primary')
  const alternatives = (
    <div className="actions">
      {button('ssh-open', 'SSH 自动接入', 'key', 'small')}
      {button('discovery-open', '批量接入', 'link', 'small')}
      {button('page', '准备节点安装包', 'package', 'small', 'node-packages')}
    </div>
  )
  return (
    <>
      {' '}
      {title(
        '节点维护',
        nodes.length ? '升级或回退时可选择一次提交或分波执行。' : '',
        nodes.length > 0 && create,
      )}
      <section className="surface block module-group maintenance-work">
        {nodes.length ? (
          <>
            {' '}
            <div className="between">
              <h2 data-i18n="">批量操作</h2>
              <div className="actions">
                {!ui.state.staff && button('page', '功能开关', 'settings', 'small', 'features')}
                {ready > 0 && button('maintain', kinds.upgrade, 'up', 'small primary', 'upgrade')}
                {ready > 0 && button('ssh-upgrade', 'SSH 一键升级', 'tools', 'small')}
                {versionNodes(true).length > 0 &&
                  button('maintain', kinds.rollback, 'history', 'small', 'rollback')}
                {canProxy && button('maintain', kinds.proxy, 'link', 'small', 'proxy')}
              </div>
            </div>
            {!ready && <small data-i18n="">暂无可升级的在线节点，请检查节点版本、任务和更新授权。</small>}
            {nodes.map((n, index) => {
              const info = node(n.id)
              return (
                <div key={n.id ?? index} className="between record">
                  <div className="inline">
                    <strong data-i18n-skip="">{n.name || n.id}</strong>
                    {nodeStatus(info)}
                  </div>
                  <div className="inline">
                    <small>
                      <span data-i18n-skip="">{info.version}</span>
                      {!info.version && <span data-i18n="">尚未上报</span>}
                      {' · '}
                      <span data-i18n="">{updateLabel(info)}</span>
                    </small>
                    {info.enrolled &&
                      !ui.state.staff &&
                      info.online &&
                      info.drivers?.includes('maint-v1') &&
                      button('check-upgrade', '升级预检', 'tools', 'small', n.id)}
                    {info.enrolled && (
                      <>
                        {' '}
                        {button('host-origin', '管理入口', 'link', 'small', n.id)}
                        {button('host-removal', '移除预检', 'tools', 'small', n.id)}
                      </>
                    )}
                    {button('enroll', info.enrolled ? '换机恢复' : '安装与接入', 'link', 'small', n.id)}
                  </div>
                </div>
              )
            })}
            <details className="fold">
              <summary data-i18n="">更多接入方式与更新说明</summary>
              {alternatives}
              <p data-i18n="">
                新版原生和独立 Docker 节点默认更新程序。受管 Compose
                节点通过宿主机更新镜像。凭据、下载源和回滚版本由节点本机保管。
              </p>
            </details>
          </>
        ) : (
          <>
            {' '}
            {empty('node', '接入第一个节点', '接入后可管理版本、代理和主机更换。', create)}
            {alternatives}
          </>
        )}
      </section>
      <section className="surface block module-group">
        <div className="between">
          <h2>最近任务</h2>
          {nodes.length > 0 && button('wave-status', '波次进度', 'refresh', 'small')}
        </div>
        <div id="maintenance-jobs"></div>
      </section>
    </>
  )
}
let jobsTimer,
  jobsEpoch = 0
async function mount() {
  clearTimeout(jobsTimer)
  const box = $('#maintenance-jobs'),
    epoch = ++jobsEpoch
  const active = () => box?.isConnected && ui.page === 'maintenance' && epoch === jobsEpoch
  if (!active()) return
  async function read() {
    const list = await request('/maintenance')
    if (!active()) return
    paint(
      box,
      list.length ? (
        list.map((j, index) => (
          <div key={index} className="record">
            <div className="between">
              <strong>
                <span data-i18n-skip="">{name('nodes', j.node)}</span>
                {' · '}
                <span data-i18n="">{actions[j.action]}</span> {j.version}
              </strong>
              {status(...states[j.status])}
            </div>
            {packageProgress(j)}
            {j.status === 'failed' &&
              j.action === 'upgrade' &&
              /noexec|版本与目标不匹配|执行权限/.test(j.result) && (
                <>
                  {' '}
                  <p data-i18n="">候选程序可能无法在本机运行。请先检查升级目录，避免重复下载。</p>
                  {button('check-upgrade', '升级预检', 'tools', 'small', j.node)}
                </>
              )}
            <small data-i18n-skip="">
              {stamp(j.created)}
              {'　'}
              {j.result}
            </small>
          </div>
        ))
      ) : (
        <p data-i18n="">暂无维护记录</p>
      ),
    )
    if (list.some(j => j.status === 'pending' && ['upgrade', 'downgrade'].includes(j.action))) schedule()
  }
  function schedule() {
    jobsTimer = setTimeout(async () => {
      if (!active()) return
      if (document.hidden || ui.editing || ui.busy || window.getSelection()?.toString()) return schedule()
      try {
        await read()
      } catch (error) {
        if (!active()) return
        if (error.status === 401) return window.dispatchEvent(new Event('session-expired'))
        if (!$('.delivery-retry', box))
          appendRegion(
            box,
            <small className="delivery-retry" role="status" data-i18n>
              进度暂时无法刷新，将自动重试。
            </small>,
            true,
          )
        schedule()
      }
    }, 2500)
  }
  await read()
}
export async function manageConnection(id, method) {
  const relay = await request('/management-relays')
  if (relay.paths?.some(path => path.node === id && path.primary)) {
    const {openManagementRelay} = await import('./management-relays.js')
    return openManagementRelay(id)
  }
  return maintain('proxy', id, method)
}
function maintain(action, only, method) {
  if (action === 'upgrade' || action === 'rollback') return chooseVersion(action, '', false, '', only)
  const available = catalog().nodes.filter(item => (!only || item.id === only) && manageable(node(item.id)))
  if (!available.length)
    return open({title: kinds[action], body: notice('没有满足条件的在线节点。请检查节点版本及本机授权。')})
  open({
    title: kinds[action],
    body: (
      <>
        {' '}
        {select(
          '连接方式',
          'mode',
          [
            ['proxy', '指定代理'],
            ['system', '系统环境变量'],
            ['direct', '直接连接'],
          ],
          method === 'direct' ? 'direct' : 'proxy',
        )}
        {input(
          '代理地址',
          'proxy',
          '',
          {type: 'password', autoComplete: 'new-password', placeholder: 'socks5h://host:1080'},
          '支持 SOCKS5、SOCKS5H、HTTP 和 HTTPS。切换前测试控制器连通性。',
        )}
        <h3>选择节点</h3>
        <div className="checks">
          {available.map((n, index) => (
            <label key={index} className="check">
              <input type="checkbox" name="ids" defaultValue={n.id ?? ''} defaultChecked={!!only} />
              <span>
                {n.name}
                <small>{node(n.id).version}</small>
              </span>
            </label>
          ))}
        </div>
        {check('已核对选择范围和影响', 'confirm', false)}
      </>
    ),
    apply: '提交任务',
    confirm: async d => {
      if (!d.has('confirm')) throw new Error('请核对选择范围和影响。')
      const nodes = d.getAll('ids')
      if (!nodes.length) throw new Error('至少选择一台节点。')
      const mode = d.get('mode')
      await request('/maintenance', {
        action,
        nodes,
        proxy: (mode === 'proxy' ? d.get('proxy').trim() : mode) || '',
      })
      close()
      notify('已提交 ' + nodes.length + ' 个维护任务，请查看节点回执')
      await mount()
    },
  })
}
async function discovery() {
  const state = await request('/discovery')
  return showInstall({id: '', fingerprint: ui.state.fingerprint, phase: 'new'}, true, state)
}
async function revoke(review) {
  await request('/discovery', {count: 0, review: review || undefined})
  close()
  notify('批量接入密钥已撤销')
}
export default {
  id: 'maintenance',
  label: '节点维护',
  group: '节点运维',
  icon: 'tools',
  view,
  mount,
  actions: {
    'check-upgrade': async id => (await import('./upgrade-check.js')).preflight(id),
    'ssh-upgrade': sshUpgrade,
    'ix-upgrade': id => maintain('upgrade', id),
    'host-origin': origin,
    'host-removal': removal,
    'wave-status': waveStatus,
    maintain: action => maintain(action),
    'discovery-open': discovery,
    'discovery-clear': revoke,
  },
}
