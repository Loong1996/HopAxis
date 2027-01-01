import {attributeProps} from './react-root.js'
import {input, button, notice, status} from './ui.js'
import {open, close, copyField, notify} from './sheet.js'
import {request} from './state.js'

const labels = {google: 'Google', telegram: 'Telegram'}
const password = () =>
  input('当前登录密码', 'password', '', {type: 'password', autoComplete: 'current-password', required: true})
const code = (optional = false) =>
  input('动态码或恢复码', 'code', '', {
    autoComplete: 'one-time-code',
    autoCapitalize: 'off',
    maxLength: '80',
    ...attributeProps(optional ? '' : 'required'),
  })
const api = (name, body) => request('/portal/federation/' + name, body)
let available = []
export function loginActions() {
  return (
    <>
      {' '}
      <details className="fold">
        <summary>已开启两步验证</summary>
        {code(true)}
      </details>
      {available.length > 0 && (
        <div className="inline">
          {available.map(id => button('external', labels[id] + ' 登录', 'link', '', id))}
        </div>
      )}
    </>
  )
}
export const googleEnabled = () => available.includes('google')
export async function externalStart(provider, link, additional = {}) {
  const result = await api('start', {provider, link, ...additional})
  const url = new URL(result.url)
  if (url.protocol !== 'https:' || !['accounts.google.com', 'oauth.telegram.org'].includes(url.host))
    throw new Error('授权地址无效')
  location.assign(url.href)
}
async function security() {
  const data = await api('status')
  const ids = Object.keys(labels).filter(p => data.bound.includes(p) || data.providers.includes(p))
  open({
    title: '账户安全',
    body: (
      <>
        {' '}
        <div className="between">
          <h3>两步验证</h3>
          {status(data.totp ? '已开启' : '未开启', data.totp ? 'ok' : 'muted')}
        </div>
        <p>开启后，每次使用密码或第三方账号登录都要提供动态码或一次性恢复码。</p>
        {button(
          data.totp ? 'otp-disable' : 'otp-setup',
          data.totp ? '关闭两步验证' : '设置验证器',
          'lock',
          data.totp ? 'red' : 'primary',
        )}
        {ids.length > 0 && (
          <>
            {' '}
            <h3>第三方账号</h3>
            {ids.map((p, index) => (
              <div key={index} className="between">
                <strong>{labels[p]}</strong>
                {data.bound.includes(p)
                  ? button('unbind', '解除绑定', 'link', 'red', p)
                  : button('bind', '绑定', 'link', '', p)}
              </div>
            ))}
            <small>绑定需要在本机确认当前密码。解除绑定会注销其他登录会话。</small>
          </>
        )}
      </>
    ),
  })
}
function setup() {
  open({
    title: '设置验证器',
    body: (
      <>
        {' '}
        {password()}
        {notice('请先验证密码，再在验证器中手动添加 HopAxis 账户。')}
      </>
    ),
    apply: '下一步',
    confirm: async d => {
      const pass = d.get('password')
      const {secret} = await api('setup', {password: pass})
      open({
        title: '添加 HopAxis 到验证器',
        body: (
          <>
            {' '}
            <p>选择基于时间的 6 位动态码，每 30 秒更新。密钥 5 分钟内有效，请勿转发。</p>
            {copyField('totp-secret', '设置密钥', secret, true)}
            {input('验证器中的动态码', 'code', '', {
              inputMode: 'numeric',
              pattern: '[0-9]{6}',
              autoComplete: 'one-time-code',
              required: true,
            })}
          </>
        ),
        apply: '验证并开启',
        confirm: async values => {
          const {recovery} = await api('enable', {password: pass, code: values.get('code')})
          open({
            title: '两步验证已开启',
            body: (
              <>
                {' '}
                {notice(
                  '请立即安全保存以下 8 个恢复码。每个仅能使用一次，关闭后无法重新查看。其他会话已退出。',
                  'warn',
                )}
                {copyField('recovery', '一次性恢复码', recovery.join('\n'), true)}
              </>
            ),
          })
        },
      })
    },
  })
}
async function remove(id) {
  const {totp} = await api('status')
  const title = id ? '解除 ' + labels[id] + ' 绑定' : '关闭两步验证'
  open({
    title,
    body: (
      <>
        {' '}
        {password()}
        {totp && code()}
        {notice('操作会注销当前账户的其他会话。', 'warn')}
      </>
    ),
    apply: '确认' + title,
    danger: true,
    confirm: async d => {
      await api(id ? 'unlink' : 'disable', {...Object.fromEntries(d), provider: id || ''})
      close()
      notify(id ? '已解除绑定' : '两步验证已关闭')
    },
  })
}
export const securityActions = {
  security,
  external: id => externalStart(id, false),
  bind: id => externalStart(id, true),
  unbind: remove,
  'otp-setup': setup,
  'otp-disable': () => remove(''),
}
export async function loadSecurity() {
  const data = await api('status')
  available = data.providers
  return data
}
export function callback(data, refresh, invite = '') {
  const hash = location.hash
  if (hash !== '#auth-confirm' && hash !== '#auth-failed') return
  history.replaceState(null, '', '/portal')
  if (hash !== '#auth-confirm' || !data.pending) return notify('身份验证失败或已过期，请重新授权。', true)
  const link = data.link
  open({
    title: data.signup
      ? '通过 Google 注册'
      : link
        ? '确认绑定 ' + labels[data.pending]
        : labels[data.pending] + ' 登录',
    apply: data.signup ? '确认注册' : link ? '确认绑定' : '继续登录',
    body: (
      <>
        {' '}
        {link && password()}
        {data.signup ? (
          <>
            {' '}
            <p>
              {'已验证邮箱 · '}
              {data.email}
            </p>
            {notice(
              '首次注册需设置独立登录密码。已有同邮箱账户请先用原方式登录，再到「账户安全」绑定 Google。',
            )}
            {input(
              '设置登录密码',
              'password',
              '',
              {
                type: 'password',
                autoComplete: 'new-password',
                minLength: '12',
                maxLength: '72',
                required: true,
              },
              '12–72 字节',
            )}
            {input(
              '邀请码（可选）',
              'invite',
              invite,
              {maxLength: '96', autoComplete: 'off'},
              '提交前可修改或清空。',
            )}
          </>
        ) : link ? (
          data.totp && code()
        ) : (
          <>
            {' '}
            <p>若已开启两步验证，请填写验证码。未开启时留空即可。</p>
            {code(true)}
          </>
        )}
        {notice('确认请求有效期为 2 分钟。验证失败后需重新授权。')}
      </>
    ),
    confirm: async d => {
      if (data.signup) {
        const value = d.get('password')
        if (!value.trim() || new TextEncoder().encode(value).length > 72)
          throw new Error('请设置 12–72 字节的非空密码。')
        d.set('invite', d.get('invite').trim())
        if (d.get('invite') && !/^[A-Za-z0-9_-]{12,96}$/.test(d.get('invite'))) throw new Error('邀请码无效')
      }
      await api('finish', {...Object.fromEntries(d), link, ...(data.signup ? {signup: true} : {})})
      close()
      await refresh()
      notify(link ? '已绑定 ' + labels[data.pending] : '登录成功')
    },
  })
}
