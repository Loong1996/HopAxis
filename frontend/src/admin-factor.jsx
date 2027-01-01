import {button, input, notice, status} from './ui.js'
import {open, close, copyField, notify} from './sheet.js'
import {request} from './state.js'

const api = (action = '', data) => request('/admin/factor' + (action ? '/' + action : ''), data)
const password = () =>
  input('管理员密码', 'password', '', {type: 'password', autoComplete: 'current-password', required: true})
const proof = () =>
  input(
    '动态码或恢复码',
    'otp',
    '',
    {
      autoComplete: 'one-time-code',
      autoCapitalize: 'off',
      spellCheck: 'false',
      maxLength: '80',
      required: true,
    },
    '使用刚刷新的动态码，或一枚尚未使用的恢复码。',
  )

async function settings() {
  const {enabled, remaining} = await api()
  open({
    title: '管理员两步验证',
    body: (
      <>
        {' '}
        <div className="between">
          <h3>验证器</h3>
          {status(enabled ? '已开启' : '未开启', enabled ? 'ok' : 'muted')}
        </div>
        {enabled ? (
          <>
            {' '}
            <p>
              {'剩余 '}
              {remaining}
              {' 枚一次性恢复码。只在管理员登录和验证器设置时使用。'}
            </p>
            {remaining <= 2 && notice('恢复码即将用完，请在退出前重新生成并保存。', 'warn')}
            <div className="inline">
              {button('admin-rotate', '重新生成恢复码', 'refresh')}
              {button('admin-disable', '关闭两步验证', 'lock', 'red')}
            </div>
          </>
        ) : (
          <>
            {' '}
            <p>开启后，管理面板、管理员命令和在线交接在密码登录时都要提供动态码或恢复码。</p>
            {button('admin-setup', '设置验证器', 'lock', 'primary')}
          </>
        )}
      </>
    ),
  })
}

function recovery(codes, title) {
  open({
    title,
    body: (
      <>
        {' '}
        {notice(
          '请立即将这 8 枚一次性恢复码单独存放在安全位置，关闭后无法再次查看。其他管理员会话已退出。',
          'warn',
        )}
        {copyField('admin-recovery', '一次性恢复码', codes.join('\n'), true)}
        <p>
          每个动态码只能使用一次，请等待下一次刷新后再登录。验证器遗失时，登录和关闭验证各需一枚恢复码，请至少保留两枚。
        </p>
      </>
    ),
  })
}

function setup() {
  open({
    title: '设置管理员验证器',
    apply: '下一步',
    body: (
      <>
        {' '}
        {password()}
        {notice('请先确认管理命令和自动化任务可提供动态码。设置完成后，其他管理员会话将退出。')}
      </>
    ),
    confirm: async data => {
      const {secret, ticket} = await api('setup', Object.fromEntries(data))
      open({
        title: '添加 HopAxis 管理员到验证器',
        apply: '验证并开启',
        body: (
          <>
            {' '}
            <p>请手动添加基于时间的密钥，选择 6 位数字，每 30 秒更新。5 分钟内完成验证，切勿分享密钥。</p>
            {copyField('admin-secret', '设置密钥', secret, true)}
            {input('验证器中的动态码', 'otp', '', {
              inputMode: 'numeric',
              pattern: '[0-9]{6}',
              autoComplete: 'one-time-code',
              required: true,
            })}
          </>
        ),
        confirm: async values => {
          const result = await api('enable', {ticket, otp: values.get('otp')})
          recovery(result.recovery, '管理员两步验证已开启')
        },
      })
    },
  })
}

function change(action) {
  const disable = action === 'disable'
  open({
    title: disable ? '关闭管理员两步验证' : '重新生成恢复码',
    apply: disable ? '确认关闭' : '确认重新生成',
    danger: true,
    body: (
      <>
        {' '}
        {password()}
        {proof()}
        {notice(
          disable
            ? '关闭后只需密码即可登录，其他管理员会话将退出。'
            : '原恢复码将全部失效，其他管理员会话将退出。',
          'warn',
        )}
      </>
    ),
    confirm: async data => {
      const result = await api(action, Object.fromEntries(data))
      if (!disable) return recovery(result.recovery, '恢复码已更新')
      close()
      notify('管理员两步验证已关闭')
    },
  })
}

export const adminFactorActions = {
  'admin-factor': settings,
  'admin-setup': setup,
  'admin-disable': () => change('disable'),
  'admin-rotate': () => change('rotate'),
}
