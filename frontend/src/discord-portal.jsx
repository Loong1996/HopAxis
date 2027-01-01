import {mountRegion} from './react-root.js'
import {botConsent, changeBotConsent} from './bot-consent.js'
import {$, button, input, notice, stamp, status} from './ui.js'
import {close, copyField, notify, open} from './sheet.js'
import {request} from './state.js'

const path = '/portal/discord'
function view(data) {
  return (
    <div id="discord-portal" data-account={data.accounts[0].id ?? ''} aria-live="polite">
      正在读取 Discord 绑定状态…
    </div>
  )
}

function render(box, state) {
  if (!box.isConnected) return
  if (box.dataset.account !== state.account) {
    throw Object.assign(new Error('登录账户已变更，请重新登录。'), {status: 401})
  }
  box.botState = state
  const pending = state.expires > Date.now() / 1000
  const label = state.bound ? '已绑定 · 尾号 ' + state.tail : pending ? '等待绑定' : '未绑定'
  mountRegion(
    box,
    <>
      {' '}
      <div className="between">
        <h3>Discord 私聊查询</h3>
        {status(label, state.bound ? 'ok' : pending ? 'warn' : 'muted')}
      </div>
      {!state.enabled && notice('管理员尚未启用 Discord 机器人。已有绑定仍可解除。')}
      {state.enabled && (
        <>
          {' '}
          <p>
            {'请核对机器人应用 ID '}
            <code>{state.application_id}</code>。使用网页一次性登录需要在此另行确认。
          </p>
          <p>
            {'在机器人私聊中使用 '}
            <code>/status</code>
            {' 查看状态，'}
            <code>/traffic</code>
            {' 查本月流量，'}
            <code>/plan</code>
            {' 查套餐和到期时间，'}
            <code>/tickets</code>
            {' 查工单进度。'}
          </p>
        </>
      )}
      {botConsent('discord', state)}
      {state.bound &&
        state.personal &&
        notice('如同意同步本人显示名，请在私聊发送 /hx profile。每次仅同步本条已验签消息的显示名。')}
      {state.bound && state.profile && (
        <p>
          {'显示名 · '}
          <strong translate="no">{state.profile}</strong>
          {' · '}
          {stamp(state.refreshed * 1000)} {button('discord-forget', '清除资料', 'trash', 'small')}
        </p>
      )}
      {pending && notice('绑定码有效至 ' + stamp(state.expires * 1000) + '。重新生成后旧码立即失效。')}
      <div className="actions">
        {state.enabled &&
          !state.bound &&
          button('discord-issue', pending ? '重新生成绑定码' : '生成绑定码', 'key', 'primary')}
        {(state.bound || pending) &&
          button('discord-unlink', state.bound ? '解除绑定' : '撤销绑定码', 'link', 'red')}
        {button('discord-refresh', '刷新状态', 'refresh', 'small')}
      </div>
    </>,
  )
}

async function mount(data, refresh) {
  const box = $('#discord-portal')
  if (!box) return
  try {
    render(box, await request(path))
  } catch (error) {
    if (!box.isConnected) return
    box.textContent = error.message
    throw error
  }
}

function change(action) {
  const box = $('#discord-portal')
  if (!box) return
  const account = box.dataset.account
  const issue = action === 'issue'
  const forget = action === 'forget'
  const title = forget ? '清除已同步显示名' : issue ? '生成 Discord 绑定码' : '解除 Discord 绑定或撤销绑定码'
  open({
    title,
    apply: forget ? '清除资料' : issue ? '生成绑定码' : '确认解除',
    danger: !issue,
    body: (
      <>
        {' '}
        {notice(
          forget
            ? '仅移除已同步的显示名，保留绑定和登录授权。'
            : issue
              ? '持码人可绑定并查询你的套餐、流量和工单状态。仅在本人 Discord 中使用。'
              : '解除后，原 Discord 不再能查询此账户，未使用的绑定码也将失效。',
          'warn',
        )}
        {input('当前登录密码', 'password', '', {
          type: 'password',
          autoComplete: 'current-password',
          required: true,
        })}
        {input('动态码或恢复码（已开启两步验证时必填）', 'code', '', {
          autoComplete: 'one-time-code',
          autoCapitalize: 'off',
          maxLength: '80',
        })}
      </>
    ),
    confirm: async values => {
      const result = await request(path, {
        action,
        account,
        password: values.get('password'),
        code: values.get('code'),
      })
      const current = $('#discord-portal')
      if (!current || current.dataset.account !== account) return
      render(current, result)
      close()
      if (forget) return notify('已清除资料。')
      if (!issue) return notify('已解除绑定，绑定码已失效。')
      open({
        title: '在 Discord 私聊中完成绑定',
        body: (
          <>
            {' '}
            <p>
              {'核对应用 ID '}
              <code>{result.application_id}</code>
              {'，在与该机器人的私聊中选择 '}
              <code>/bind</code>
              {'，将绑定码粘贴到 '}
              <code>code</code>
              {' 参数。'}
            </p>
            {copyField('discord-code', '一次性绑定码', result.code, true)}
            {notice(
              '仅显示一次，有效至 ' +
                stamp(result.expires * 1000) +
                '。请勿转发。完成后关闭此窗口并刷新状态。',
              'warn',
            )}
          </>
        ),
      })
    },
  })
}

const actions = {
  'bot-login-discord': () => changeBotConsent('discord', $('#discord-portal'), mount),
  'discord-issue': () => change('issue'),
  'discord-forget': () => change('forget'),
  'discord-unlink': () => change('unlink'),
  'discord-refresh': () => mount(),
}
export default {id: 'discord', label: 'Discord', view, mount, actions}
