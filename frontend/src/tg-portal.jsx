import {mountRegion} from './react-root.js'
import {botConsent, changeBotConsent} from './bot-consent.js'
import {$, button, notice, status} from './ui.js'
import {request} from './state.js'
import {ask, close, copyField} from './sheet.js'

const path = '/portal/telegram'
let serial = 0

function view(data) {
  return (
    <div id="tg-portal" data-account={data.accounts[0].id ?? ''} aria-live="polite">
      正在读取绑定状态…
    </div>
  )
}

function render(box, state) {
  const {enabled, writes, bound, code} = state
  box.botState = state
  mountRegion(
    box,
    <>
      {' '}
      <div className="between">
        <div className="inline">
          <h3>Telegram 私聊</h3>
          {status(bound ? '已绑定' : '未绑定', bound ? 'ok' : 'muted')}
        </div>
        {button('tg-refresh', '刷新状态', 'refresh', 'small')}
      </div>
      {!enabled && notice('个人机器人未开启，请联系管理员。')}
      {enabled &&
        !bound &&
        notice('请向管理员核实个人机器人的用户名。仅在与该机器人的私聊中发送绑定命令，切勿把命令交给他人。')}
      {enabled && bound && (
        <p>
          发送 /account 查询余额，/usage 查看本月订阅用量，/expiry 查看最近到期时间，/rules 列出自助规则。
        </p>
      )}
      {enabled &&
        notice(
          writes
            ? '绑定后可在私聊中申请启停本人的自助规则，每次都需发送一次性确认命令。'
            : '已配置为只读查询。',
        )}
      {botConsent('telegram', state)}
      {code && (
        <div className="record">
          {copyField('tg-command', '一次性绑定命令', '/bind ' + code, true)}
          <p>5 分钟内有效，仅显示一次。发送后请刷新状态。重新生成会使旧码失效。</p>
        </div>
      )}
      <div className="actions">
        {enabled && !bound && button('tg-issue', code ? '重新生成' : '生成绑定码', 'key', 'primary')}
        {(enabled || bound) && button('tg-revoke', bound ? '解除绑定' : '作废绑定码', 'trash', 'small plain')}
      </div>
    </>,
  )
  if (code) {
    const field = $('#tg-command')
    setTimeout(
      () => {
        if (field?.isConnected) {
          field.value = ''
          field.textContent = ''
          field.closest('.record').textContent = '绑定码已到期，请刷新状态或重新生成。'
        }
      },
      Math.max(0, Math.min(300000, state.expires * 1000 - Date.now())),
    )
  }
}

async function load(box, action) {
  if (!box?.isConnected) return
  const account = box.dataset.account
  const token = ++serial
  const state = await request(path, action ? {account, action} : undefined)
  if (!box.isConnected || token !== serial) return
  if (account !== state.account) throw Object.assign(new Error('登录状态已变更'), {status: 401})
  render(box, state)
}

async function mount(data, refresh) {
  const box = $('#tg-portal')
  try {
    await load(box)
  } catch (error) {
    if (!box?.isConnected) return
    if (error.status === 401) throw error
    mountRegion(
      box,
      <>
        {' '}
        {notice(error.message, 'warn')}
        {button('tg-refresh', '重试', 'refresh', 'small')}
      </>,
    )
  }
}

const actions = {
  'bot-login-telegram': () => changeBotConsent('telegram', $('#tg-portal'), () => load($('#tg-portal'))),
  'tg-refresh': () => load($('#tg-portal')),
  'tg-issue': () => load($('#tg-portal'), 'issue'),
  'tg-revoke': () => {
    const box = $('#tg-portal')
    ask(
      '撤销 Telegram 授权',
      notice('将解除当前绑定并作废绑定码和待确认命令。已提交的规则变更仍会继续执行。'),
      '确认撤销',
      async () => {
        await load(box, 'revoke')
        close()
      },
    )
  },
}

export default {id: 'telegram', label: 'Telegram', view, mount, actions}
