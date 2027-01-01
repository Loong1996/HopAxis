import {mountRegion, attributeProps, textPart} from './react-root.js'
import {$, button, input, check, notice, stamp} from './ui.js'
import {request} from './state.js'
import {open, close, notify} from './sheet.js'

const channels = {email: '已验证账户邮箱', telegram: 'Telegram', discord: 'Discord'}
const events = {expiry: '套餐到期', quota: '入口额度', news: '公告订阅'}
const endpoint = '/notifications/customers'
export async function externalOptions(session, box) {
  const account = session.account.id
  const state = await request('/portal/reminders?account=' + encodeURIComponent(account))
  if (!box.isConnected || state.account !== account) return
  const p = state.preferences
  open({
    title: '站外提醒与公告订阅',
    apply: '保存订阅',
    body: (
      <>
        {' '}
        <p translate="no">{session.account.email}</p>
        {!state.active && notice('管理员尚未开启站外提醒。可先保存偏好，启用后生效。', 'warn')}
        {state.stale && notice('邮箱或私聊绑定已变化，原授权暂停。请核对后重新保存。', 'warn')}
        {input('到期前天数', 'days', p.days, {type: 'number', required: true, min: '1', max: '30'})}
        {input('入口已用比例（%）', 'percent', p.percent, {
          type: 'number',
          required: true,
          min: '1',
          max: '100',
        })}
        {Object.entries(events).map(([k, label]) => (
          <React.Fragment key={k}>
            {' '}
            <h3>{label}</h3>
            <div className="checks">
              {Object.entries(channels).map(([ch, name]) =>
                k === 'news' && ch === 'email' ? (
                  ''
                ) : (
                  <label key={ch} className="check">
                    <input
                      type="checkbox"
                      name={textPart(k) + '-' + textPart(ch)}
                      {...attributeProps(state.available[ch] && p[k][ch] ? 'checked' : '')}
                      {...attributeProps(state.available[ch] ? '' : 'disabled')}
                    />
                    <span>
                      {name}
                      {state.available[ch] ? '' : '（不可用）'}
                    </span>
                  </label>
                ),
              )}
            </div>
          </React.Fragment>
        ))}
        {check(
          '同意将到期和额度副本另发给管理员',
          'copy',
          p.copy,
          state.policy.copy ? '含账户编号和套餐提醒，不含私聊地址。' : '当前管理员未开启抄送。',
        )}
        {notice(
          '每个渠道至少间隔 ' +
            state.policy.hours +
            ' 小时。请先验证邮箱或绑定个人机器人。勾选后平台可见相应信息，取消全部勾选即可退订。',
        )}
      </>
    ),
    confirm: async d => {
      if (!box.isConnected) throw new Error('页面已更新，请重新核对。')
      const prefs = {
        version: p.version,
        days: +d.get('days'),
        percent: +d.get('percent'),
        copy: d.has('copy'),
      }
      for (const k of Object.keys(events))
        prefs[k] = Object.fromEntries(Object.keys(channels).map(ch => [ch, d.has(k + '-' + ch)]))
      await request('/portal/reminders', {account, preferences: prefs, review: state.review})
      close()
      notify('站外订阅已更新。')
    },
  })
}

export async function mountCustomers(box) {
  const data = await request(endpoint)
  if (!box.isConnected) return
  const p = data.policy
  box.customerPolicy = p
  mountRegion(
    box,
    <>
      {' '}
      <div className="between">
        <h2>
          {'客户站外提醒 · '}
          {p.enabled ? '运行中' : '已暂停'}
        </h2>
        {button('notice-customer-policy', '投递策略', 'settings', 'small')}
      </div>
      {notice(
        '仅投递本人订阅的渠道，每个账户每个渠道至少间隔 ' +
          p.hours +
          ' 小时。管理员抄送' +
          (p.copy ? '已启用，仍须本人同意。' : '已关闭。'),
      )}
      {!data.items.length && <p>暂无订阅。客户可在站内通知中设置。</p>}
      {data.items.map(({account, preferences: v, status}, index) => (
        <article key={index} className="record">
          <strong translate="no">{account}</strong>
          <p>
            {'提前 '}
            {v.days}
            {' 天 · 已用 '}
            {v.percent}
            {'% · '}
            {v.copy ? '同意抄送' : '不抄送'}
          </p>
          {Object.entries(events).map(([k, name]) => (
            <div key={k}>
              {name}
              {' · '}
              {Object.keys(channels)
                .filter(c => v[k][c])
                .map(c => channels[c])
                .join('、') || '未订阅'}
            </div>
          ))}
          {Object.entries(status).map(([k, l]) => (
            <div key={k}>
              <small>
                {k === 'copy' ? '管理员副本' : k}
                {' · '}
                {l.last ? stamp(l.last * 1000) : '尚未送达'}{' '}
                {l.next ? '· 重试或处理中 ' + stamp(l.next * 1000) : ''}
              </small>
            </div>
          ))}
        </article>
      ))}
    </>,
  )
}
export function editCustomers() {
  const box = $('#notification-center'),
    p = box.customerPolicy
  open({
    title: '站外提醒策略',
    apply: '保存',
    body: (
      <>
        {' '}
        {check('后台发送到期、入口额度及公告提醒', 'enabled', p.enabled)}
        {check('另发到期和额度副本至 SMTP 管理收件人', 'copy', p.copy)}
        {input('每个渠道最短间隔（小时）', 'hours', p.hours, {
          required: true,
          type: 'number',
          min: '1',
          max: '168',
        })}
        {notice('邮件复用已启用的 SMTP 渠道。机器人须开启个人服务并在本机配置令牌。管理员无法替客户订阅。')}
      </>
    ),
    confirm: async d => {
      await request(endpoint, {
        version: p.version,
        enabled: d.has('enabled'),
        copy: d.has('copy'),
        hours: +d.get('hours'),
      })
      close()
      notify('提醒策略已更新。')
      await mountCustomers(box)
    },
  })
}
