import {mountRegion} from './react-root.js'
import './bot-settings-en.js'
import {$, input, check, select, notice, button, title, status, stamp, details} from './ui.js'
import {ui, request} from './state.js'
import {open, close, copyField, notify} from './sheet.js'

const path = '/bots/control'
const channels = ['telegram', 'discord']
const label = {telegram: 'Telegram', discord: 'Discord'}
const scopes = {
  routes: '普通线路',
  accounts: '客户账号',
  grants: '套餐授权',
  hosts: '节点资料',
  templates: '隧道模板',
  groups: '入口及出口组',
  chains: '转发链',
  plans: '套餐上下架',
  subscriptions: '订阅续期',
  ledger: '查询账务',
  adjust: '受控调账',
  bulletins: '客户公告',
  settings: '普通设置',
}
const host = () => $('#bot-hub')
const summary = st => (st ? status('已允许', 'ok') : status('未开启', 'muted'))
const getForm = (data, title) => (
  <section className="surface block">
    <h3 data-i18n="">{title}</h3>
    {input('管理员密码', 'password', '', {
      type: 'password',
      required: true,
      maxLength: '72',
      autoComplete: 'current-password',
    })}
    {data.mfa &&
      input('动态码或恢复码', 'otp', '', {required: true, maxLength: '128', autoComplete: 'one-time-code'})}
    {check('已核对用户范围、私聊通道与操作影响', 'confirm', false)}
  </section>
)
const credentials = form => ({
  password: form.get('password'),
  otp: form.get('otp') || '',
  confirm: form.has('confirm'),
})
function WatchBotSettings() {
  React.useEffect(() => {
    function changed({detail}) {
      if (channels.includes(detail) || detail === 'bot-portal') mount().catch(e => notify(e.message, true))
    }
    window.addEventListener('configuration-saved', changed)
    return () => window.removeEventListener('configuration-saved', changed)
  }, [])
  return null
}
function view() {
  return (
    <>
      {' '}
      {title(
        '私聊与助手权限',
        '机器人命令、分步助手和更新确认分别授权。',
        button('bot-reload', '刷新', 'refresh'),
      )}
      <WatchBotSettings />
      <div id="bot-hub" className="sb-root">
        {notice('正在载入…')}
      </div>
    </>
  )
}
function channelView(data, k) {
  const p = data.policy[k],
    caps = data[k]
  return (
    <section className="surface block">
      <div className="between">
        <h2 translate="no">{label[k]}</h2>
        {p.paused
          ? status('已暂停', 'warn')
          : !caps.inbound
            ? status('未配置', 'muted')
            : summary(p.personal || p.operations)}
      </div>
      {details([
        ['入站验证', caps.inbound ? '已配置' : '未启用或缺少凭据'],
        ['私聊投递', caps.outbound ? '已配置' : '未启用或缺少凭据'],
        ['用户命令', summary(!p.paused && p.personal && caps.inbound)],
        ['用户写入', summary(!p.paused && p.writes && caps.writes)],
        ['一次性网页登录', summary(!p.paused && p.login && caps.login)],
        ['管理员操作', summary(!p.paused && p.operations && caps.admin)],
        ['分步助手', summary(!p.paused && p.guide)],
        ['撤回助手答复', p.recall ? p.recall + ' s' : '不自动撤回'],
      ])}
      <p>
        {k === 'telegram'
          ? '用户私聊和独立授权的管理员命令使用个人机器人。旧管理员机器人仍可使用原查询和草稿命令。'
          : '请注册 hx、ops 和 ai 私聊命令。参数 command 为一段文本。'}
      </p>
      <div className="between">
        {button('settings-edit', '接入凭据', 'settings', 'small primary', k)}
        <small data-i18n="">
          {caps.web ? '网页接入设置' : caps.inbound || caps.outbound ? '部署环境' : '未配置凭据'}
        </small>
      </div>
      <details className="fold">
        <summary>回调路径</summary>
        {details(
          k === 'telegram'
            ? [
                ['个人机器人回调', '/api/v2/bots/telegram'],
                ['管理员机器人回调', '/api/v2/telegram/webhook'],
              ]
            : [['Discord 交互端点', '/api/v2/bots/discord']],
        )}
      </details>
    </section>
  )
}
async function mount() {
  const box = host()
  if (!box) return
  const data = await request(path)
  if (!box.isConnected) return
  box.data = data
  const p = data.policy
  const can = channels.some(k => p[k].updates && !p[k].paused && data[k].admin)
  mountRegion(
    box,
    <>
      {' '}
      {(!data.bots || !data.assistant) &&
        notice('在应用中心分别启用个人机器人和运维助手。对应应用关闭时，授权不会生效。')}
      <section className="surface block">
        <div className="between">
          <h2>分步操作</h2>
          {button('bot-edit', '调整授权', 'settings', 'small primary')}
        </div>
        {details([
          ['管理员助手', summary(p.admin_guide && data.assistant)],
          ['个人规则助手', summary(p.user_guide && data.assistant)],
          ['调账上限', p.max_cents + ' 分'],
          ['授权版本', p.version],
        ])}
        <div className="inline">{p.scopes?.map(k => status(scopes[k], 'muted'))}</div>
        {button('bot-help', '查看命令', 'info', 'small')}
      </section>
      <section className="surface block">
        <div className="between">
          <h2>机器人门户地址</h2>
          {button('settings-edit', '设置门户地址', 'settings', 'small', 'bot-portal')}
        </div>
        <p translate="no">{data.portal || '—'}</p>
        <p>在本页配置机器人和门户地址。保存凭据不会主动联系平台，开通接收、私聊投递和业务授权需分别确认。</p>
      </section>
      <div className="hx-bot-grid">{channels.map(k => channelView(data, k))}</div>
      {data.inbound && data.bots && telegramView(data.inbound)}
      <section className="surface block">
        <div className="between">
          <h2>私聊更新确认</h2>
          {data.bots && can && button('bot-upgrade', '授权一次更新', 'up', 'small')}
        </div>
        <p>
          管理员可从私聊申请升级或节点回退。网页复核目标、版本与本机授权后，仍须在指定私聊确认。助手无权发起更新。
        </p>
        {!can && notice('请先配置管理员身份并单独开启更新确认。')}
        {data.approvals?.map(v => (
          <div className="between key-line">
            <div>
              <strong translate="no">
                {label[v.channel]}
                {' · '}
                {v.node || 'Controller'}
                {' · '}
                {v.from}
                {' → '}
                {v.target}
              </strong>
              <br />
              <small translate="no">
                {v.id.slice(0, 8)}
                {'　'}
                {stamp(v.expires * 1000)}
                {'　'}
                {v.status}
              </small>
            </div>
            {v.status === 'proposed' &&
              button(
                'bot-review-update',
                v.action === 'rollback' ? '复核回退' : '复核升级',
                'eye',
                'small primary',
                v.id,
              )}
            {['waiting', 'proposed'].includes(v.status) &&
              button('bot-cancel-update', '撤销', 'close', 'small red', v.id)}
          </div>
        ))}
        {button('page', '更新中心', 'up', 'plain small', 'updates')}
      </section>
    </>,
  )
}
const transports = {webhook: 'Webhook', poll: '长轮询', off: '本机停止'}
function telegramView({settings: v, changed, webhook}) {
  return (
    <section className="surface block">
      <div className="between">
        <h2>Telegram 个人机器人接收</h2>
        <div className="actions">
          {button('bot-inbound', '切换方式', 'settings', 'small')}
          {button('bot-check', '在线自检', 'pulse', 'small')}
        </div>
      </div>
      {details([
        ['接收方式', transports[v.mode]],
        ['回调地址', webhook || '需要 HTTPS 端口 443、80、88 或 8443'],
        ['上次轮询', v.last ? stamp(v.last * 1000) : '暂无'],
      ])}
      {changed && notice('令牌已变化，请重新配置接收方式。', 'warn')}
      {v.error && notice(v.error, 'warn')}
      <p>高位端口可使用长轮询。先配置个人回调密钥与令牌，再选择接收方式。在线自检需要明确确认。</p>
    </section>
  )
}
function transport(checkOnly) {
  const data = host().data,
    v = data.inbound.settings
  open({
    title: checkOnly ? '在线核对机器人身份与回调' : '切换 Telegram 入站方式',
    apply: checkOnly ? '确认自检' : '确认切换',
    body: (
      <>
        {' '}
        {!checkOnly && select('接收方式', 'mode', Object.entries(transports), v.mode)}
        {notice(
          checkOnly
            ? '将请求 getMe 和 getWebhookInfo，不发送测试消息。'
            : 'Webhook 会覆盖现有回调，长轮询会删除回调并保留待收消息。本机停止仅拒收，不改远端。先核实机器人专供本站使用。',
          'warn',
        )}
        {getForm(data, '验证管理员身份')}
      </>
    ),
    confirm: async form => {
      const state = await request('/bots/telegram/mode', {
        mode: checkOnly ? 'check' : form.get('mode'),
        revision: v.revision,
        ...credentials(form),
      })
      if (!checkOnly) {
        close()
        notify('已保存接收方式。')
        await mount()
        return
      }
      open({
        title: 'Telegram 自检结果',
        body: (
          <>
            {' '}
            {details([
              ['机器人', state.username],
              ['回调', state.matches ? '与本站一致' : state.registered ? '指向其他地址' : '未注册'],
              ['待收消息', state.pending],
              ['消息与按钮', state.messages && state.callbacks ? '均可接收' : '检查 allowed_updates'],
              ['最近错误', state.last_error ? stamp(state.last_error * 1000) : '暂无'],
            ])}
            {((v.mode === 'poll' && state.registered) || (v.mode === 'webhook' && !state.matches)) &&
              notice('远端状态与本机模式不一致，请重新切换。', 'warn')}
          </>
        ),
      })
    },
  })
}
function edit() {
  const data = host().data,
    p = data.policy
  const settings = [
    ['paused', '暂停此通道'],
    ['personal', '个人服务与规则查询'],
    ['writes', '允许本人规则变更和兑换'],
    ['login', '开放网页一次性登录，仍需客户本人同意'],
    ['operations', '授权指定的管理员查询、续期和重置用量'],
    ['drafts', '允许指定管理员生成线路草稿，执行仍需网页确认'],
    ['alerts', '向指定管理员私聊发送作业异常提醒'],
    ['updates', '允许管理员发起升级、节点回退并确认网页复核的维护任务'],
    ['guide', '开放私聊分步助手'],
  ]
  open({
    title: '调整私聊与助手权限',
    wide: true,
    body: (
      <>
        {' '}
        {notice(
          '私聊内容会经过对应平台。仅授权本人控制的私聊账号，切勿在对话里发送密码、密钥或动态码。',
          'warn',
        )}
        {data.legacy_writes &&
          data.telegram.writes &&
          notice(
            '现有 Telegram 规则启停按本机许可执行。首次保存本页后，还需勾选个人服务和本人规则写入才能继续使用。',
            'warn',
          )}
        <div className="hx-bot-grid">
          {channels.map((k, index) => (
            <section key={index} className="surface block">
              <h3 translate="no">{label[k]}</h3>
              {settings.map(([field, title]) => check(title, k + '-' + field, p[k][field]))}
              {input(
                '自动撤回助手答复（秒）',
                k + '-recall',
                p[k].recall,
                {type: 'number', min: '0', max: '1200', step: '1', required: true},
                '0 为关闭。可设 30–1200 秒，需机器人令牌及删除权限。',
              )}
            </section>
          ))}
        </div>
        <section className="surface block">
          <h3>助手可用范围</h3>
          {check('客户可用助手管理本人获权的普通规则', 'user_guide', p.user_guide)}
          {check('开放管理员分步操作', 'admin_guide', p.admin_guide)}
          <div className="hx-bot-scopes">
            {data.scopes.map(k => check(scopes[k], 'scope-' + k, p.scopes?.includes(k)))}
          </div>
          {input(
            '单笔调账上限（分）',
            'max_cents',
            p.max_cents,
            {required: true, min: '0', max: '10000000', type: 'number', step: '1'},
            '必须同时勾选受控调账。每步逐项确认。',
          )}
        </section>
        {getForm(data, '重新验证身份')}
      </>
    ),
    apply: '保存权限',
    confirm: async form => {
      const policy = {
        version: p.version,
        user_guide: form.has('user_guide'),
        admin_guide: form.has('admin_guide'),
        max_cents: +form.get('max_cents'),
        scopes: data.scopes.filter(k => form.has('scope-' + k)),
      }
      for (const k of channels)
        policy[k] = {
          ...Object.fromEntries(settings.map(([f]) => [f, form.has(k + '-' + f)])),
          recall: +form.get(k + '-recall'),
        }
      await request(path, {policy, ...credentials(form)})
      close()
      notify('授权已更新。原确认将失效。')
      await mount()
    },
  })
}
function handoff(proposal) {
  const data = host().data,
    p = data.policy
  const ready = ui.state.nodes.filter(
    n =>
      n.enrolled &&
      n.online &&
      !n.diverged &&
      !n.update?.busy &&
      ['maint-v1', 'updates-v1'].every(d => n.drivers?.includes(d)),
  )
  const version = ui.state.version,
    revision = ui.state.revision
  const eligible = channels.filter(k => !p[k].paused && p[k].updates && data[k].admin)
  if (proposal) {
    const v = data.approvals.find(x => x.id === proposal && x.status === 'proposed')
    if (!v || revision !== v.revision) throw new Error('请刷新后核对申请和目录版本。')
    return review(v.node, v.channel, v.target, v.from, v.action)
  }
  open({
    title: '授权一次更新',
    body: (
      <>
        {' '}
        {select(
          '确认通道',
          'channel',
          eligible.map(k => [k, label[k]]),
        )}
        {select('升级对象', 'node', [
          ['', '控制器 · ' + version],
          ...ready.map(n => [n.id, n.id + ' · ' + n.version]),
        ])}
        {input('目标版本', 'version', '', {required: true, placeholder: 'v2.x.y'})}
        {notice('只显示已连接并在本机开启更新服务的节点。升级时服务可能短暂停顿。')}
      </>
    ),
    apply: '预览更新',
    confirm: async form => {
      const node = form.get('node'),
        channel = form.get('channel'),
        target = form.get('version').trim()
      const current = node ? ready.find(n => n.id === node)?.version : version
      return review(node, channel, target, current)
    },
  })
  async function review(node, channel, target, current, action) {
    const ticket = node
      ? ''
      : (await request('/updates/preview', {action: 'upgrade', version: target, current, revision})).ticket
    open({
      title: action === 'rollback' ? '确认回退授权' : '确认更新授权',
      push: !proposal,
      body: (
        <>
          {' '}
          {details([
            ['申请', proposal?.slice(0, 8) || '网页发起'],
            ['通道', label[channel]],
            ['对象', node || 'Controller'],
            ['版本', current + ' → ' + target],
            ['目录版本', revision],
          ])}
          {getForm(data, '确认后仍须私聊核准')}
        </>
      ),
      apply: '签发一次性命令',
      confirm: async values => {
        const res = await request('/bots/update', {
          proposal,
          node,
          channel,
          target,
          current,
          ticket,
          revision,
          policy: p.version,
          ...credentials(values),
        })
        open({
          title: '仅发送给本人管理的机器人',
          body: (
            <>
              {' '}
              {notice('请先核对机器人身份。此命令仅显示一次，过期后需重新授权。', 'warn')}
              {details([
                ['通道', label[channel]],
                ['有效至', stamp(res.expires * 1000)],
              ])}
              {copyField('bot-approval', '一次性命令', res.command, true)}
            </>
          ),
        })
        const field = $('#bot-approval')
        setTimeout(
          () => {
            if (field.isConnected) {
              field.value = ''
              field.textContent = ''
              field.closest('.copy-field').textContent = '命令已过期。'
            }
          },
          Math.max(0, Math.min(120000, res.expires * 1000 - Date.now())),
        )
        await mount()
      },
    })
  }
}
function revoke(cancel) {
  const data = host().data
  open({
    title: '撤销待确认更新',
    body: getForm(data, '核对管理员身份'),
    apply: '撤销授权',
    confirm: async form => {
      await request('/bots/update', {cancel, ...credentials(form)})
      close()
      notify('更新授权已撤销。')
      await mount()
    },
  })
}
function help() {
  open({
    title: '私聊命令与授权',
    body: (
      <>
        {' '}
        <h3 data-i18n="">个人服务</h3>
        <p>
          先在用户中心绑定，再私聊发送 /hx help。使用 rules 或 grants 获取本人的编号。敏感变更会返回确认按钮及
          90 秒一次性命令。
        </p>
        <pre translate="no">
          {
            '/hx rules 2 /hx usage /hx start <rule> /hx create <name> <grant> <template> auto <host:port> tcp inherit /hx redeem <code> /hx login /hx mobile <code> /hx profile (Discord) /hx unlink'
          }
        </pre>
        <h3 data-i18n="">管理员</h3>
        <p>管理员命令使用独立的 /ops。续期按赠送一期处理，不扣客户余额。展示统计重置不清除原始账单。</p>
        <pre translate="no">
          {
            '/ops users 1 /ops user <id> /ops reset <id> display /ops renew <id> <plan> /ops upgrade panel v2.x.y /ops upgrade <node> v2.x.y /ops rollback <node> /ops receipts'
          }
        </pre>
        <p>Discord 先选斜杠命令，再在 command 中输入剩余文字。未核实回执前请勿重新提交。</p>
      </>
    ),
  })
}
export default {
  id: 'bot-hub',
  label: '私聊与助手权限',
  group: '通知与集成',
  icon: 'people',
  view,
  mount,
  actions: {
    'bot-check': () => transport(true),
    'bot-inbound': () => transport(false),
    'bot-reload': mount,
    'bot-edit': edit,
    'bot-upgrade': () => handoff(),
    'bot-review-update': handoff,
    'bot-cancel-update': revoke,
    'bot-help': help,
  },
}
