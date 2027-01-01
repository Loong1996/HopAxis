import {status, button, notice, stamp} from './ui.js'
import {request, name} from './state.js'
import {open, ask, notify} from './sheet.js'
const labels = {
  confirmed: '已同步',
  offline: '节点离线',
  unsupported: '需升级',
  failed: '异常',
  pending: '待确认',
}
export async function entryControls(id) {
  const state = await request('/entry-gates?id=' + encodeURIComponent(id))
  const action = state.stop ? 'resume' : 'stop'
  const next = state.stop ? '恢复入口组' : '停用入口组'
  const rows = state.members || []
  const todo = rows.filter(m => m.status !== 'confirmed')
  open({
    title: '入口组运行状态',
    apply: next,
    body: (
      <>
        {' '}
        <div className="between">
          <strong translate="no">{name('entry_groups', id) || id}</strong>
          {status(state.stop ? '组已停用' : '组已启用', state.stop ? 'warn' : 'ok')}
        </div>
        <p>
          {state.services}
          {' 条关联线路 · '}
          {state.manual}
          {' 条原已停用 · '}
          {todo.length}
          {' 台待确认'}
        </p>
        {rows.map((m, index) => (
          <article key={index} className="record">
            <div className="between">
              <span translate="no">{name('nodes', m.node)}</span>{' '}
              {status(labels[m.status], m.status === 'confirmed' ? 'ok' : 'warn')}
            </div>
            {m.quota && notice('节点已达调度阈值，仍拒绝新连接。', 'warn')}
            {m.error && notice(m.error, 'warn')}
            {m.status !== 'confirmed' && (
              <small>
                {'重试 '}
                {m.failures}
                {' 次 · '}
                {m.retry ? stamp(new Date(m.retry * 1000).toISOString()) : '下次心跳重新核对'}
              </small>
            )}
          </article>
        ))}
        {notice(
          '停用会中断该组的入口会话并保留端口。恢复只解除组停用，不会启用已暂停、欠费、到期或受限规则。',
        )}
        <div className="inline">
          {button('entry-gates', '重新读取', 'refresh', 'small', id)}
          {todo.length > 0 && button('entry-retry', '重试待确认成员', 'play', 'small', id)}
        </div>
      </>
    ),
    confirm: () =>
      ask(
        next,
        <>
          {' '}
          <p>
            {name('entry_groups', id)}
            {' · '}
            {state.services}
            {' 条关联线路'}
          </p>
          {notice(
            action === 'stop' ? '仅在线入口可立即停用。离线成员重连后执行。' : '已有其他限制的线路仍不可用。',
            'warn',
          )}
        </>,
        '确认',
        () => apply(state, action),
        action === 'stop',
      ),
  })
}
async function apply(state, action) {
  const next = await request('/entry-gates', {id: state.id, review: state.review, action, confirm: true})
  notify(next.members.every(m => m.status === 'confirmed') ? '成员均已确认' : '策略已保存，等待节点确认')
  await entryControls(state.id)
}
export const gateActions = {
  'entry-gates': entryControls,
  'entry-retry': async id => {
    const state = await request('/entry-gates?id=' + encodeURIComponent(id))
    ask('重试未同步的成员', notice('仅重发当前入口组策略。'), '确认重试', () => apply(state, 'retry'), false)
  },
}
