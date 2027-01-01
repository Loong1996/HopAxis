import {mountRegion} from './react-root.js'
import {$, input, select, check, details, stamp, status, notice, button} from './ui.js'
import {request, ui, find, name} from './state.js'
import {open, close, notify, copyField} from './sheet.js'
import {nodeDefaults} from './install-command.js'
import {showInstall} from './install-wizard.js'

export {quote} from './install-command.js'
const endpoint = id => '/onboarding/' + encodeURIComponent(id)
const updateCheck =
  'sh ./setup-updates.sh docker node --project hopaxis-node --file /etc/hopaxis/compose-node/compose.yaml'

const phases = {
  new: ['尚未签发', 'muted'],
  pending: ['等待登记', 'warn'],
  expired: ['令牌已过期', 'bad'],
  registered: ['已登记，等待首次上报', 'warn'],
  offline: ['已登记，当前离线', 'warn'],
  online: ['已收到心跳', 'ok'],
  revoked: ['身份已撤销', 'muted'],
}
function progress(data) {
  return (
    <>
      {' '}
      <div className="between">
        <strong>{data.id}</strong>
        {status(...phases[data.phase])}
        <small>
          {data.expires_at
            ? '令牌有效至 ' + stamp(data.expires_at)
            : data.last_seen
              ? '上次上报 ' + stamp(data.last_seen)
              : ''}
        </small>
      </div>
      {data.online && (
        <p>
          {'管理连接在线 · '}
          {data.version || '未报告版本'}
          {' · 节点配置版本 '}
          {data.revision || 0}。请在节点详情核对驱动和线路可用性。
        </p>
      )}
      {data.issue && notice('节点上次报告了配置或计量问题，请打开节点详情检查。', 'warn')}
    </>
  )
}

function composeUpdates(version, drivers = []) {
  if (nodeDefaults(version) && version !== 'dev') {
    if (drivers.includes('docker-updates-v1'))
      return notice('已接入 Compose 镜像更新，可前往更新中心升级和回滚。')
    if (drivers.includes('updates-v1')) return notice('已接入节点程序更新，基础镜像保持不变。')
    return notice('请在节点详情核对更新授权与宿主机服务状态。')
  }
  if (version === 'dev') return notice('开发版仅用于测试，换到支持更新中心的正式版后再授权。')
  return (
    <>
      {' '}
      <h3>可选 · 接入更新中心</h3>
      <p>向导部署的 Compose 默认关闭更新权限。仅支持正式版和本机 systemd。</p>
      <p>
        {'管理员备份后，用干净的 root 终端进入已核验的同版 Linux 离线包目录。缺少宿主机程序时先运行 '}
        <code>sh ./install.sh --offline .</code>。
      </p>
      {copyField('join-update-check', '只预检，不重建容器', updateCheck)}
      <small>在维护窗口确认授权后，给预检命令追加 --apply。首次授权会重建该节点并断开连接。</small>
    </>
  )
}

// Identity replacement has its own review. The installation wizard takes
// over once a new credential is issued.
function watch(data) {
  const box = $('#join-progress')
  const submit = $('button[type="submit"]', box.closest('form'))
  const poll = async () => {
    if (!box.isConnected) return
    try {
      if (!document.hidden) {
        const latest = await request(endpoint(data.id))
        if (!box.isConnected) return
        const changed = latest.review !== data.review
        mountRegion(
          box,
          <>
            {' '}
            {progress(latest)}
            {changed && notice('凭据或目录已改变，请重新打开向导核对。', 'warn')}
          </>,
        )
        if (changed) {
          submit.disabled = true
          return
        }
      }
    } catch (err) {
      if (!box.isConnected) return
      if (err.status === 401) return window.dispatchEvent(new Event('session-expired'))
      if (err.status === 404 || err.status === 403) {
        submit.disabled = true
        mountRegion(box, notice(err.message, 'warn'))
        return
      }
      mountRegion(box, notice('暂时无法读取接入进度，将自动重试。' + err.message, 'warn'))
    }
    setTimeout(poll, 3000)
  }
  setTimeout(poll, 2500)
}

function install(data, options) {
  return showInstall(data, false, null, composeUpdates, options)
}

function review(data, revokeOnly) {
  const {id, node_key: key} = data
  const action = revokeOnly ? 'revoke' : key ? 'replace' : data.phase === 'revoked' ? 'restore' : 'rotate'
  const reuse = action === 'replace' || action === 'restore'
  const apply = {
    revoke: '确认撤销',
    replace: '撤销旧身份并换机',
    restore: '复用配置并签发',
    rotate: '作废并重新签发',
  }[action]
  const item = find('nodes', id)
  open({
    title: name('nodes', id) + ' · ' + (revokeOnly ? '撤销凭据' : reuse ? '换机恢复' : '接入进度'),
    danger: true,
    apply,
    body: (
      <>
        {' '}
        <div id="join-progress" aria-live="polite">
          {progress(data)}
        </div>
        {details([
          ['业务地址', item.address],
          ['配置的监听', ui.state.plan.listeners.filter(l => l.node_id === id).length],
          ...(key ? [['原节点公钥指纹', <code>{key}</code>]] : []),
        ])}
        {key &&
          notice(
            '撤销会立即拒绝旧证书并取消待处理的维护和插件任务。原机转发仍会继续，请先停机或隔离原机。',
            'warn',
          )}
        {reuse &&
          notice(
            '新机将继承同一节点 ID、端口和线路配置。请核对新机业务地址、监听、NAT 和驱动。使用全新数据目录，切勿复制原机密钥。',
            'warn',
          )}
        {!key &&
          !reuse &&
          notice('未使用的令牌只显示一次。若已在终端输入，请等待首次上报。作废后原令牌将无法登记。', 'warn')}
        {!revokeOnly &&
          select(
            '专属一次性恢复凭据有效期',
            'minutes',
            [
              ['1', '1 分钟'],
              ['3', '3 分钟'],
              ['5', '5 分钟'],
              ['10', '10 分钟'],
            ],
            '10',
          )}
        {input('输入节点 ID 确认 · ' + id, 'confirmID', '', {
          required: true,
          autoComplete: 'off',
          spellCheck: 'false',
        })}
        {action !== 'restore' && check(key ? '我确认撤销原机身份' : '我确认作废旧令牌', 'revoke', false)}
        {reuse && check('我确认在新机复用此节点 ID 和现有配置', 'reuse', false)}
      </>
    ),
    secondary: !revokeOnly && data.phase !== 'revoked' && button('revoke', '只撤销', 'lock', 'red', id),
    confirm: async d => {
      if (
        d.get('confirmID') !== id ||
        (action !== 'restore' && !d.has('revoke')) ||
        (reuse && !d.has('reuse'))
      ) {
        throw new Error('请逐项确认，并准确输入节点 ID。')
      }
      const result = await request(endpoint(id), {
        action,
        ...(!revokeOnly && d.get('minutes') !== '10' ? {minutes: +d.get('minutes')} : {}),
        review: data.review,
        confirm_id: d.get('confirmID'),
        revoke: d.has('revoke'),
        reuse: d.has('reuse'),
      })
      if (!revokeOnly) return install(result)
      close()
      await ui.refresh()
      notify('已撤销「' + name('nodes', id) + '」的接入凭据')
    },
  })
  watch(data)
}
async function inspectIdentity(id) {
  const data = await request(endpoint(id))
  if (data.catalog !== ui.state.revision) {
    await ui.refresh()
    throw new Error('目录已有更新，请重新核对节点。')
  }
  return data
}
export async function enroll(id, options) {
  const data = await inspectIdentity(id)
  if (!['new', 'pending', 'expired', 'registered'].includes(data.phase)) return review(data, false)
  return install(data, options)
}
export async function revoke(id) {
  const data = await inspectIdentity(id)
  if (data.phase === 'new' || data.phase === 'revoked') throw new Error('该节点已无可撤销的身份或令牌。')
  review(data, true)
}
