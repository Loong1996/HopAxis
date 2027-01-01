import {t as tr} from './i18n.js'
import {$, input, check, select, button, notice, details, list} from './ui.js'
import {open, close, notify, ask} from './sheet.js'
import {request} from './commerce-request.js'
import './commerce-next-en.js'

const actionNames = {
  create: '创建规则',
  update: '修改规则',
  start: '启用规则',
  stop: '停用规则',
  restart: '重启规则',
  copy: '复制规则',
  delete: '删除规则',
}
const access = '/commerce/access'
const amount = (label, name, value, low, high) =>
  input(label, name, value, {type: 'number', min: low, max: high, step: '1', required: true})
function permissions(enabled, actions = [], allowed = Object.keys(actionNames)) {
  return (
    <fieldset className="access-choices">
      <legend data-i18n="">可授权的单条规则操作</legend>
      {allowed.map(action =>
        check(
          <span data-i18n="">{actionNames[action]}</span>,
          'support_actions',
          enabled && actions.includes(action),
        ),
      )}
    </fieldset>
  )
}
function wirePermissions(allowed = Object.keys(actionNames)) {
  document.querySelectorAll('#sheet [name=support_actions]').forEach((input, i) => {
    input.value = allowed[i]
  })
}
async function securitySettings() {
  const {policy: p, cap, smtp, telegram} = await request(access)
  const ready = yes => <span data-i18n="">{yes ? '已配置' : '未配置'}</span>
  open({
    title: '账户安全策略',
    wide: true,
    apply: '保存策略',
    body: (
      <>
        {' '}
        {details([
          ['邮件通道', ready(smtp)],
          ['Telegram 私聊', ready(telegram)],
          ['Cap', ready(cap)],
        ])}
        <h3 data-i18n="">注册与恢复</h3>
        {notice(
          <span data-i18n="">注册总开关在用户中心设置。邮箱验证复用通知设置中已启用的 SMTP 通道。</span>,
        )}
        {input(
          '允许的邮箱域名',
          'domains',
          p.domains?.join(', ') || '',
          {placeholder: 'example.com, example.org', spellCheck: 'false', autoComplete: 'off'},
          '留空允许所有域名。国际化域名请用 Punycode。',
        )}
        {check('同时允许子域名', 'subdomains', p.subdomains)}
        {check('注册时验证邮箱', 'require_email', p.require_email)}
        {check(
          '允许 Google 首次注册',
          'google_registration',
          p.google_registration,
          '仅信任已验证的 Gmail 或 Google Workspace 地址，不会合并已有账户。',
        )}
        {check('允许通过已验证邮箱找回密码', 'recover_email', p.recover_email)}
        {check(
          '允许通过已绑定的 Telegram 找回密码',
          'recover_telegram',
          p.recover_telegram,
          '旧版仅用于查询的绑定需要重新授权私聊。',
        )}
        <div className="fields">
          {amount('验证码有效期（秒）', 'verification_ttl', p.verification_ttl, 60, 1800)}
          {amount('重发间隔（秒）', 'cooldown', p.cooldown, 15, 600)}
          {amount('最多尝试次数', 'attempts', p.attempts, 1, 10)}
        </div>
        <div className="access-mail-test">
          {input('测试收件邮箱', 'test_email', '', {type: 'email', autoComplete: 'off'})}
          {button('access-test', '测试邮件通道', 'next', 'small')}
        </div>
        <h3 data-i18n="">人机验证与登录</h3>
        {select(
          '验证方式',
          'captcha',
          [
            ['none', '关闭'],
            ['image', '图片验证码'],
            ['cap', 'Cap'],
          ],
          p.captcha,
        )}
        {check('注册时进行人机验证', 'register_challenge', p.register_challenge)}
        {amount('连续登录失败后验证（0 表示关闭）', 'login_threshold', p.login_threshold, 0, 8)}
        {check(
          '单设备登录',
          'single_session',
          p.single_session,
          '新登录将注销该账号其他客户会话，不影响转发或支持会话。',
        )}
        <h3 data-i18n="">管理员临时支持</h3>
        {check('允许短时进入客户门户', 'support', p.support, '每次都需填写原因。默认仅可查看，最长 5 分钟。')}
        {permissions(p.support, p.support_actions)}
        {notice(
          <span data-i18n="">
            仅允许以下范围内单独勾选的普通操作。支持会话无法付款、提现、导出、查看密钥或变更认证。
          </span>,
          'warn',
        )}
      </>
    ),
    confirm: async d => {
      const policy = {
        revision: p.revision,
        domains: list(d.get('domains')),
        captcha: d.get('captcha'),
        support_actions: d.has('support') ? d.getAll('support_actions') : [],
      }
      for (const name of ['verification_ttl', 'cooldown', 'attempts', 'login_threshold'])
        policy[name] = Number(d.get(name))
      for (const name of [
        'subdomains',
        'require_email',
        'google_registration',
        'recover_email',
        'recover_telegram',
        'register_challenge',
        'single_session',
        'support',
      ])
        policy[name] = d.has(name)
      const save = async signout => {
        await request(access, {policy, signout})
        close()
        notify(tr('账户安全策略已保存'))
      }
      if (policy.single_session && !p.single_session) {
        ask(
          '注销全部客户会话',
          notice(<span data-i18n="">启用后所有已登录客户都需要重新登录。节点和转发不受影响。</span>, 'warn'),
          '确认并启用',
          () => save(true),
        )
      } else await save(false)
    },
  })
  wirePermissions()
  const box = $('#sheet .access-choices'),
    control = $('#sheet [name=support]')
  const update = () => {
    box.disabled = !control.checked
  }
  control.addEventListener('change', update)
  update()
}
async function support(id, account) {
  const {policy: p} = await request(access)
  if (!p.support) throw new Error(tr('请在账户安全策略中开启临时支持。'))
  const allowed = p.support_actions || []
  open({
    title: '进入客户门户',
    apply: '确认进入',
    body: (
      <>
        {' '}
        {details([
          ['客户', account.email],
          ['权限', <span data-i18n="">默认只读</span>],
          ['最长时间', <span data-i18n="">5 分钟</span>],
        ])}
        {input(
          '诊断原因',
          'reason',
          '',
          {required: true, maxLength: '160', autoComplete: 'off'},
          '记录在管理员审计中，请勿填写凭据。',
        )}
        {allowed.length > 0 && permissions(false, [], allowed)}
        {notice(
          <span data-i18n="">
            只选择客户本次明确授权的操作。进入后有独立的退出入口，客户本人的会话保持登录。
          </span>,
        )}
      </>
    ),
    confirm: async d => {
      const result = await request('/commerce/support', {
        account: id,
        revision: p.revision,
        reason: d.get('reason').trim(),
        actions: d.getAll('support_actions'),
      })
      sessionStorage.setItem('hopaxis.support.entry', result.entry)
      location.assign('/portal#support')
    },
  })
  wirePermissions(allowed)
}
export function nextAccountActions(snapshot) {
  return {
    'access-settings': securitySettings,
    'access-test': async () => {
      const field = $('#sheet [name=test_email]')
      if (!field.value || !field.reportValidity()) throw new Error(tr('请填写测试收件邮箱。'))
      const email = field.value
      ask('确认发送测试邮件', <p>{email}</p>, '确认发送', async () => {
        await request(access + '/mail-test', {email})
        close()
        notify(tr('测试邮件已提交'))
      })
    },
    'access-support': id =>
      support(
        id,
        snapshot().accounts.find(a => a.id === id),
      ),
  }
}
