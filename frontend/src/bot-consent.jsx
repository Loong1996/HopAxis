import {$, button, input, notice} from './ui.js'
import {open, close, notify} from './sheet.js'
import {request} from './state.js'

export function botConsent(channel, state) {
  if (!state.bound) return ''
  const action = 'bot-login-' + channel
  return (
    <>
      {' '}
      {state.personal &&
        notice(
          state.writes
            ? '发送 /hx help 可查看本人用量、创建和修改获权的普通规则及兑换。'
            : '发送 /hx help 可查询本人规则和用量。',
        )}
      {(state.login || state.login_available) && (
        <div className="inline">
          {button(action, state.login ? '关闭私聊登录' : '开启私聊登录', 'key', 'small', state.binding)}
          {state.login && (
            <>
              {' '}
              <small data-i18n="">私聊发送 /hx login，可申请两分钟内有效的网页登录链接。</small>
              <a className="btn small" href="/api/v2/bots/signin">
                打开私聊登录页
              </a>
            </>
          )}
        </div>
      )}
    </>
  )
}
export function changeBotConsent(channel, box, reload) {
  if (!box?.isConnected) return
  const state = box.botState
  if (!state?.bound) return
  const {account, binding: review} = state,
    enable = !state.login
  open({
    title: enable ? '允许此绑定申请网页登录' : '停止私聊登录',
    apply: '确认修改',
    body: (
      <>
        {' '}
        {notice(
          '必须由本人控制此私聊账号。授权范围包括私聊链接、手机配对和 Telegram 网页组件及小程序。链接会经过聊天平台，请勿转发。已启用的第二步验证仍生效。',
          'warn',
        )}
        {input('当前登录密码', 'password', '', {
          type: 'password',
          required: true,
          autoComplete: 'current-password',
        })}
        {input('动态码或恢复码（已开启两步验证时必填）', 'code', '', {
          autoComplete: 'one-time-code',
          maxLength: '80',
        })}
      </>
    ),
    confirm: async form => {
      await request('/portal/bots/login', {
        account,
        channel,
        review,
        enable,
        password: form.get('password'),
        code: form.get('code'),
      })
      if (!box.isConnected) return
      close()
      await reload()
      notify('私聊登录授权已更新。')
    },
  })
}
