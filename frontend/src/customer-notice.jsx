import {mountRegion} from './react-root.js'
import {externalOptions} from './customer-external.js'
import {$, button, check, input, notice, status, stamp} from './ui.js'
import {request} from './state.js'
import {open, close, notify} from './sheet.js'
import {row, empty, money, cents} from './commerce-view.js'

const path = '/portal/notices'
const sessions = new WeakMap()
function view(data) {
  return (
    <div id="customer-inbox" data-account={data.accounts[0].id ?? ''}>
      <p role="status">正在读取站内通知…</p>
    </div>
  )
}
function sessionSupport(box) {
  return sessions.get(box).support
}
function render(box) {
  const {state, unreadOnly} = sessions.get(box)
  const p = state.settings
  const list = state.items.filter(item => !unreadOnly || !item.read)
  mountRegion(
    box,
    <>
      {' '}
      <div className="between">
        <h3 aria-live="polite">
          {'收件箱 · '}
          {state.unread}
          {' 条未读'}
        </h3>
        <div className="actions">
          {!sessionSupport(box) && button('customer-notice-external', '站外提醒与公告订阅', 'bell', 'small')}
          {button('customer-notice-filter', unreadOnly ? '查看全部' : '只看未读', '', 'small')}
          {state.unread > 0 && button('customer-notice-all', '全部已读', 'done', 'small')}
          {button('customer-notice-options', p.enabled ? '提醒设置' : '开启提醒', 'bell', 'small primary')}
        </div>
      </div>
      {notice(
        p.enabled
          ? '仅站内提醒 · 到期前 ' +
              p.days +
              ' 天 · 入口额度使用达 ' +
              p.percent +
              '%' +
              (p.balance_cents ? ' · 余额低于 ' + money(p.balance_cents) : '') +
              '。在用户中心刷新时检查，保留最近 100 条。'
          : '提醒已关闭。开启后，可在这里查看余额、套餐到期、入口额度、按量异常、订单结果和工单回复。站外订阅单独设置。',
      )}
      {list.map(item =>
        row(
          <>
            {' '}
            {status(item.read ? '已读' : '未读', item.read ? 'muted' : 'warn')} {item.title}
          </>,
          <>
            {' '}
            {item.detail}
            <br />
            <small>{stamp(item.at * 1000)}</small>
          </>,
          !item.read && button('customer-notice-read', '标为已读', 'done', 'small', item.id),
        ),
      )}
      {!list.length && empty(unreadOnly ? '没有未读通知。' : '暂无站内通知。')}
    </>,
  )
}

async function mount(data, refresh) {
  const box = $('#customer-inbox')
  const account = data.accounts[0]
  if (!box || box.dataset.account !== account.id) return
  try {
    const state = await request(path + '?account=' + encodeURIComponent(account.id))
    if (!box.isConnected) return
    if (state.account !== account.id)
      throw Object.assign(new Error('登录状态已变更，请重新登录。'), {status: 401})
    sessions.set(box, {account, state, support: data.support, refresh, unreadOnly: false})
    render(box)
  } catch (error) {
    if (!box.isConnected) return
    box.textContent = error.message
    if (error.status === 401) throw error
  }
}

// Bind commands to the rendered element. A detached panel cannot act
// against a newly logged-in user or mark newly arrived messages as read.
function run(action) {
  return (id, button) => {
    const box = button?.closest('#customer-inbox')
    const session = sessions.get(box)
    if (!box?.isConnected || !session) return
    return action(session, box, id)
  }
}
async function update(session, box, payload) {
  if (!box.isConnected) throw new Error('页面已更新，请关闭后重新操作。')
  await request(path, {...payload, account: session.account.id, version: session.state.version})
  if (!box.isConnected) return
  if (payload.action === 'settings') {
    close()
    notify('提醒设置已保存')
  }
  await session.refresh()
}
function options(session, box) {
  const p = session.state.settings
  open({
    title: '站内提醒设置',
    apply: '保存设置',
    body: (
      <>
        {' '}
        <p>{session.account.email}</p>
        {check('接收站内提醒', 'enabled', p.enabled, '关闭后停止新增，已收到的记录仍可查看。')}
        {input(
          '余额低于（元）',
          'balance',
          (p.balance_cents / 100).toFixed(2),
          {type: 'number', min: '0', max: '1000000000', step: '0.01', required: true},
          '填 0 关闭固定余额提醒。自动续费余额不足仍会提醒。',
        )}
        {input('到期提前天数', 'days', p.days, {type: 'number', min: '1', max: '30', required: true})}
        {input('入口额度已用（%）', 'percent', p.percent, {
          type: 'number',
          min: '1',
          max: '100',
          required: true,
        })}
        {notice(
          '刷新用户中心时检查。额度与按量异常每 5 分钟最多检查一次。不开启自动扣费，也不会发送邮件或聊天消息。',
        )}
      </>
    ),
    confirm: d =>
      update(session, box, {
        action: 'settings',
        settings: {
          enabled: d.has('enabled'),
          balance_cents: cents(d.get('balance')),
          days: Number(d.get('days')),
          percent: Number(d.get('percent')),
        },
      }),
  })
}
const actions = {
  'customer-notice-external': run(externalOptions),
  'customer-notice-options': run(options),
  'customer-notice-read': run((session, box, id) => update(session, box, {action: 'read', id})),
  'customer-notice-all': run((session, box) => update(session, box, {action: 'read_all'})),
  'customer-notice-filter': run((session, box) => {
    session.unreadOnly = !session.unreadOnly
    render(box)
  }),
}
export default {id: 'notices', label: '站内通知', view, mount, actions}
