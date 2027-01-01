import {ConnectionSettings} from './connection-settings.js'
import {button, check, input, select, notice, stamp, details} from './ui.js'
import {request, ui, name} from './state.js'
import {open, close, notify} from './sheet.js'

export function approvalCredentials() {
  return (
    <>
      {' '}
      {input('主管理员密码', 'password', '', {
        type: 'password',
        required: true,
        autoComplete: 'current-password',
      })}
      {input('动态码或恢复码（已启用两步验证时必填）', 'otp', '', {autoComplete: 'one-time-code'})}
    </>
  )
}

export function approval(label) {
  return (
    <>
      {' '}
      {approvalCredentials()}
      {check(label, 'confirm', false)}
    </>
  )
}

export async function approved(path, payload, d, form) {
  if (!d.has('confirm')) throw new Error('请核实影响范围并确认操作。')
  try {
    return await request(path, {
      ...payload,
      password: d.get('password'),
      otp: d.get('otp') || '',
      confirm: true,
    })
  } finally {
    form.elements.password.value = ''
    form.elements.otp.value = ''
  }
}

export async function origin(id) {
  const path = '/maintenance/origin/' + encodeURIComponent(id)
  const x = await request(path)
  const choices = x.addresses.filter(a => a !== x.address).map(a => [a, a])
  if (x.address && (!x.can_restore || x.previous)) choices.unshift(['startup', '回到节点启动配置'])
  if (x.can_restore) choices.unshift(['restore', '回切至 ' + (x.previous || '节点原启动地址')])
  const allowed = !x.block && choices.length
  open({
    title: name('nodes', id) + ' · 管理入口',
    body: (
      <>
        {' '}
        {details([
          ['当前策略', x.address || '沿用节点启动地址'],
          ['最近验证', x.state],
          ['节点指纹', <code>{x.key}</code>],
        ])}
        <ConnectionSettings id="panel-access" label="受信地址与端口" refresh={() => origin(id)} />
        {notice('选用已登记的管理根地址。节点复核控制器公钥和双向证书，失败时保留原连接。')}
        {x.block && notice(x.block, 'warn')}
        {allowed ? (
          <>
            {' '}
            {select('切换到', 'address', choices, choices[0][0])}
            {approval('已核对管理入口、主机指纹和回切路径')}
          </>
        ) : (
          notice('当前没有其他可用入口。')
        )}
      </>
    ),
    apply: '验证并改派',
    confirm: allowed
      ? async (d, form) => {
          const restore = d.get('address') === 'restore'
          const startup = d.get('address') === 'startup'
          await approved(
            path,
            {
              review: x.review,
              address: startup ? '' : restore ? x.previous : d.get('address'),
              restore,
              startup,
            },
            d,
            form,
          )
          close()
          notify('已派发，请重新打开管理入口核对回连。')
        }
      : null,
  })
}

export async function removal(id) {
  const path = '/maintenance/removal/' + encodeURIComponent(id)
  const x = await request(path)
  const labels = {cleanup: '下发在线清理', remove: '核对回执并移除', offline: '离线撤销并移除'}
  const offline = x.action === 'offline'
  open({
    title: name('nodes', id) + ' · 移除预检',
    danger: true,
    body: (
      <>
        {' '}
        {details([
          ['节点 ID', id],
          ['目录版本', x.node.catalog],
          ['心跳', x.node.online ? '在线' : '离线'],
          ['最近上报', stamp(x.node.last_seen)],
          ['节点指纹', <code>{x.node.node_key}</code>],
        ])}
        <h3>关联资源与待办</h3>
        {x.dependencies.length
          ? x.dependencies.map(item => notice(item, 'warn'))
          : notice('未发现阻断移除的依赖。')}
        {x.action === 'cleanup' &&
          notice(
            '在线清理只核对空监听并清除转发策略缓存，不会卸载程序、抹除计量或重启服务。收到回执后请在 5 分钟内重新打开预检完成移除。',
            'warn',
          )}
        {x.action === 'remove' &&
          notice(
            '节点已确认清理。移除后撤销主机证书并删除目录记录，宿主机上的程序和文件仍需本机维护。',
            'warn',
          )}
        {offline && (
          <>
            {' '}
            {notice(
              '离线只能收回凭据和删除目录记录。旧机可能仍在执行上次配置，不能据此认定清理成功。',
              'warn',
            )}
            {check('已在宿主机停机或隔离原实例', 'isolated', false)}
          </>
        )}
        {x.action && (
          <>
            {' '}
            {input('准确输入节点 ID', 'confirm_id', '', {required: true, autoComplete: 'off'})}
            {approval('确认执行' + labels[x.action])}
          </>
        )}
      </>
    ),
    apply: labels[x.action],
    confirm: x.action
      ? async (d, form) => {
          if (d.get('confirm_id') !== id || (offline && !d.has('isolated')))
            throw new Error('请准确输入节点 ID 并核对隔离情况。')
          await approved(
            path,
            {action: x.action, review: x.review, confirm_id: id, isolated: d.has('isolated')},
            d,
            form,
          )
          close()
          await ui.refresh()
          notify(x.action === 'cleanup' ? '已派发清理，请核对回执后完成移除。' : '已撤销并移除节点。')
        }
      : null,
  })
}

export async function waveStatus() {
  const p = await request('/maintenance/waves')
  if (!p.id) return open({title: '波次进度', body: notice('暂无滚动维护记录。')})
  const running = ['running', 'waiting'].includes(p.status)
  const label = {
    running: '等待本波回执',
    waiting: '等待下一波',
    succeeded: '全部完成',
    failed: '已因异常停止',
    stopped: '已手动停止',
  }
  open({
    title: '波次进度',
    body: (
      <>
        {' '}
        {details([
          ['目标', p.request.version || '本机上一版'],
          ['已派发', p.sent + ' / ' + p.request.nodes.length],
          ['每波', p.size + ' 台，间隔 ' + p.interval + ' 秒'],
          ['当前状态', label[p.status]],
          ['本波节点', Object.keys(p.tasks).join('、')],
          ['最早下一波', p.status === 'waiting' ? stamp(p.next) : '—'],
        ])}
        {p.detail && notice(p.detail, p.status === 'failed' ? 'warn' : '')}
        {button('wave-status', '重新检查', 'refresh', 'small')}
        {running && approval('停止尚未派发的波次，已派发任务继续执行')}
      </>
    ),
    apply: '停止后续波次',
    confirm: running
      ? async (d, form) => {
          await approved('/maintenance/waves/stop', {id: p.id}, d, form)
          close()
          notify('已停止后续波次。')
        }
      : null,
  })
}
