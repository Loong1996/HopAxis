import {$, button, details, input, select, check, notice, makeID} from './ui.js'
import {request} from './state.js'
import {open, close, copyField, notify} from './sheet.js'
import {editProfile} from './customer-profile.js'

const labels = {
  promote: '授予管理身份',
  demote: '撤销管理身份',
  password: '重设客户密码',
  remove_mfa: '移除客户两步验证',
  offboard: '清退客户',
  delete: '永久销户',
}
const help = {
  promote: '生成独立管理账号、随机密码和验证器密钥。仅允许只读角色。请核实客户身份，并分别安全交付凭据。',
  demote: '删除关联的子管理员账号并撤销其全部会话。客户本人的门户登录和订阅保持不变。',
  password: '请先独立核对客户身份。所有门户会话将失效，现有两步验证和第三方绑定保留。',
  remove_mfa:
    '请先独立核对客户身份。客户验证器和恢复码立即失效，所有门户会话退出。请提醒客户重新绑定验证器。',
  offboard:
    '禁止登录，注销门户和支持会话，撤销关联的管理身份。余额、账单、订阅、线路及验证方式保留。请单独核对服务和自动续费。',
  delete: '永久删除客户、头像、资料、第三方登录和验证器。仅限已停用、零余额且无业务依赖的账户，无法撤销。',
}
const read = id => request('/commerce/customer?account=' + encodeURIComponent(id))
const target = v =>
  details([
    ['客户邮箱', v.email],
    ['账户 ID', v.id],
  ])
function operation(v, action, reload) {
  const title = labels[action]
  open({
    title,
    apply: '确认' + title,
    danger: action !== 'promote',
    push: true,
    body: (
      <>
        {' '}
        {target(v)}
        {notice(help[action], 'warn')}
        {action === 'promote' && (
          <>
            {' '}
            {input(
              '子管理员名',
              'username',
              '',
              {required: true, minLength: '3', maxLength: '32', pattern: '[a-z][a-z0-9_\\-]{2,31}'},
              '小写字母开头，可含数字、下划线或短横线。',
            )}
            {select('独立角色', 'role', [
              ['observer', '运行观察员 · 线路、监控与用量'],
              ['auditor', '审计员 · 作业与操作记录'],
            ])}
          </>
        )}
        {action === 'password' &&
          input(
            '客户新密码',
            'new_password',
            '',
            {
              type: 'password',
              autoComplete: 'new-password',
              required: true,
              minLength: '12',
              maxLength: '72',
            },
            '12–72 字节',
          )}
        {action === 'delete' &&
          input('输入目标邮箱确认永久删除', 'email', '', {required: true, autoComplete: 'off'})}
        {input('操作原因', 'reason', '', {required: true, maxLength: '160'}, '将记入审计，请勿填写凭据。')}
        {input('超级管理员密码', 'password', '', {
          type: 'password',
          required: true,
          maxLength: '72',
          autoComplete: 'current-password',
        })}
        {input(
          '管理员动态码或恢复码',
          'otp',
          '',
          {autoComplete: 'one-time-code', maxLength: '80'},
          '已启用管理员两步验证时必填。',
        )}
        {check('已核对目标客户及操作影响', 'confirm', false)}
      </>
    ),
    confirm: async d => {
      if (!d.has('confirm') || (action === 'delete' && d.get('email') !== v.email))
        throw new Error('请确认操作影响并核对目标账户。')
      const saved = await request('/commerce/customer', {
        ...Object.fromEntries(d),
        confirm: true,
        account: v.id,
        action,
        revision: v.revision,
      })
      if (action === 'promote') {
        open({
          title: '已创建独立子管理员',
          body: (
            <>
              {' '}
              {details([
                ['子管理员名', saved.username],
                ['客户 ID', v.id],
              ])}
              {notice(
                '仅本次显示。请分别通过安全渠道交付密码和独立验证器密钥，首次登录后请立即改密。',
                'warn',
              )}
              {copyField('customer-staff-password', '初始管理密码', saved.password, true)}
              {copyField('customer-staff-totp', '验证器密钥（6 位，30 秒）', saved.secret, true)}
            </>
          ),
        })
      } else {
        close()
        notify(title + '已完成')
      }
      await reload()
    },
  })
}

function mail(v) {
  const key = makeID('mail')
  open({
    title: '单独发送邮件',
    push: true,
    apply: '预览邮件',
    body: (
      <>
        {' '}
        {target(v)}
        {notice('自定义标题将作为邮件主题。仅发送纯文本，24 小时内相同内容只提交一次。')}
        {input('正文标题', 'title', '', {required: true, maxLength: '80'})}
        <label className="field">
          <span>正文</span>
          <textarea name="text" required maxLength="1700" rows="7"></textarea>
        </label>
      </>
    ),
    confirm: d => {
      const title = d.get('title').trim(),
        text = d.get('text').trim()
      if (!title || !text) throw new Error('标题和正文不能为空。')
      open({
        title: '确认发送邮件',
        push: true,
        apply: '发送至已验证邮箱',
        body: (
          <>
            {' '}
            {target(v)}
            <h3 translate="no">{title}</h3>
            <p className="event-lines" translate="no">
              {text}
            </p>
            {notice('仅发送给此客户，提交后无法撤回。请勿发送密码或验证码。', 'warn')}
          </>
        ),
        confirm: async () => {
          const receipt = await request('/commerce/customer/mail', {
            account: v.id,
            revision: v.revision,
            key,
            title,
            text,
            confirm: true,
          })
          close()
          notify('已提交至 SMTP · ' + receipt.receipt)
        },
      })
    },
  })
}

export function customerActions(reload) {
  return {
    'biz-reset': async id => operation(await read(id), 'password', reload),
    'customer-edit': id => editProfile(id, reload),
    'customer-manage': async id => {
      const v = await read(id)
      const actions = [
        v.staff ? 'demote' : v.enabled ? 'promote' : '',
        'password',
        v.mfa ? 'remove_mfa' : '',
        v.enabled ? 'offboard' : !v.blockers?.length ? 'delete' : '',
      ].filter(Boolean)
      open({
        title: '管理身份与账户恢复',
        push: true,
        body: (
          <>
            {' '}
            {target(v)}
            {details([
              ['登录', v.enabled ? '可登录' : '已停用'],
              ['客户两步验证', v.mfa ? '已开启' : '未开启'],
              ['关联管理员', v.staff ? v.staff.username + ' · ' + v.staff.role : '无'],
            ])}
            <div className="actions">
              {actions.map(action =>
                button(
                  'customer-operation',
                  labels[action],
                  action === 'delete' ? 'trash' : 'lock',
                  action === 'promote' ? '' : 'red',
                  action,
                ),
              )}
            </div>
            {v.blockers?.length > 0 &&
              notice('禁止永久销户。' + v.blockers.join('、') + '。请保留业务记录。', 'warn')}
            {!v.enabled && v.staff && notice('请先撤销管理身份。')}
          </>
        ),
      })
      const form = $('#sheet form')
      for (const el of form.querySelectorAll('[data-do=customer-operation]'))
        el.onclick = () => operation(v, el.dataset.id, reload)
    },
    'customer-mail': async id => {
      const v = await read(id)
      if (!v.mail) throw new Error('请先配置并启用 SMTP 通道。')
      if (!v.enabled || !v.verified) throw new Error('仅可向已启用客户的已验证邮箱投递。')
      mail(v)
    },
  }
}
