import {mountRegion} from './react-root.js'
import {mountCustomers, editCustomers} from './customer-external.js'
import {$, input, select, check, button, title, stamp, notice, empty, status, tabs} from './ui.js'
import {request, ui} from './state.js'
import {open, close, notify, ask} from './sheet.js'
import {mountOps, opsActions} from './notify-ops.js'
import {mountRules, ruleActions, resetHistory} from './notify-rules.js'

const modes = {telegram: 'Telegram', discord: 'Discord', smtp: 'SMTP 邮件', webhook: 'HTTPS Webhook'}
let panel = 'delivery'
function switchPanel(id, ruleID = '') {
  panel = id
  if (id === 'history') resetHistory(ruleID)
  ui.redraw()
}
function view() {
  return (
    <>
      {' '}
      {title(
        '通知与日报',
        '跟踪节点上下线、资源超限、动态限速、计量异常和本月用量。',
        button('notice-edit', '配置通知', 'settings', panel === 'delivery' ? 'primary' : ''),
      )}
      <div className="sb-root">
        <div className="between">
          {tabs(
            'notice-panel',
            {
              delivery: '通知渠道',
              rules: '告警规则',
              history: '告警历史',
              hosts: '主机台账',
              daily: '运维日报',
              customers: '客户提醒',
            },
            panel,
            '通知与日报',
          )}
        </div>
        <section id="notification-center" className="surface block">
          <p>正在读取通知记录…</p>
        </section>
      </div>
    </>
  )
}
function channelList(c) {
  return c.channels || (c.destination?.kind ? [{enabled: c.enabled, destination: c.destination}] : [])
}
async function mount() {
  const box = $('#notification-center')
  if (!box) return
  if (panel === 'customers') return mountCustomers(box)
  if (panel === 'daily' || panel === 'hosts') return mountOps(box, panel)
  if (panel !== 'delivery') return mountRules(box, panel)
  const {config: c, events, status: reports = {}} = await request('/notifications')
  if (!box.isConnected) return
  const channels = channelList(c)
  const active = channels.filter(ch => ch.enabled)
  mountRegion(
    box,
    <>
      {' '}
      <div className="between">
        <h2>{active.length ? '已启用 ' + active.length + ' 个渠道' : '通知已关闭'}</h2>
      </div>
      {active.length > 0 && (
        <p>
          {'资源告警阈值 '}
          {c.threshold}%，{c.daily ? '每天 UTC ' + c.hour + ' 时推送前一日统计' : '未开启日报'}。
        </p>
      )}
      {channels.map(({enabled, destination: d}, index) => {
        const s = reports[d.kind] || {}
        return (
          <div key={index} className="record">
            <div className="between">
              <div className="inline">
                <strong>{modes[d.kind]}</strong>
                {!enabled
                  ? status('已关闭', 'muted')
                  : s.error
                    ? status('投递失败', 'bad')
                    : status('已启用', 'ok')}
              </div>
              <div className="inline">
                {button('notice-channel', '编辑', 'settings', 'small', d.kind)}
                {enabled && button('notice-test', '发送测试通知', 'link', 'small', d.kind)}
              </div>
            </div>
            {enabled && (
              <small>
                {'自动投递 '}
                {stamp(s.last)}
                {'　待解除告警 '}
                {s.open || 0}
                {' 条'}
              </small>
            )}
            {enabled &&
              s.error &&
              notice(s.error + (s.retry_at ? ' · 下次重试 ' + stamp(s.retry_at) : ''), 'warn')}
          </div>
        )
      })}
      {events.length
        ? events.map((e, index) => (
            <div key={index} className="record">
              <div className="between">
                <small>{stamp(e.at)}</small>
                <strong>{e.result}</strong>
              </div>
              <p className="event-lines">{e.message}</p>
            </div>
          ))
        : empty('pulse', '暂无发送记录', '请先配置渠道，启用后仅在状态变化时推送。')}
    </>,
  )
  for (const btn of box.querySelectorAll('[data-do=notice-test]')) btn.dataset.version = c.version
}
function channelFields(ch, configured) {
  const d = ch.destination
  return (
    <>
      {' '}
      {check('启用通知', 'enabled', ch.enabled, '保存并启用后，会将状态变化发送至所选渠道。')}
      <div id="smtp-settings" hidden={!!(d.kind !== 'smtp')}>
        {input('SMTP 地址与端口', 'server', d.server)}
        {input('发信邮箱', 'user', d.user)}
      </div>
      <div id="notify-recipient" hidden={!!!['smtp', 'telegram'].includes(d.kind)}>
        {input('收件邮箱或 Telegram 会话 ID', 'recipient', d.recipient)}
      </div>
      {input(
        'Bot Token、Webhook 完整地址或 SMTP 授权码',
        'secret',
        d.secret || '',
        {type: 'password', autoComplete: 'new-password'},
        configured ? '同一渠道留空可保留先前的密钥。' : '仅支持 HTTPS 或加密 SMTP。',
      )}
    </>
  )
}
async function settings(selected) {
  const {config: c, status: reports = {}} = await request('/notifications')
  const drafts = new Map(channelList(c).map(ch => [ch.destination.kind, ch]))
  let kind = selected || c.destination.kind || 'telegram'
  const fields = () =>
    channelFields(drafts.get(kind) || {enabled: false, destination: {kind}}, reports[kind]?.configured)
  function update(data) {
    const destination = {
      kind,
      secret: data.get('secret').trim(),
      server: kind === 'smtp' ? data.get('server').trim() : '',
      user: kind === 'smtp' ? data.get('user').trim() : '',
      recipient: ['telegram', 'smtp'].includes(kind) ? data.get('recipient').trim() : '',
    }
    if (drafts.has(kind) || data.has('enabled') || destination.secret)
      drafts.set(kind, {enabled: data.has('enabled'), destination})
  }
  open({
    title: '配置通知',
    apply: '保存设置',
    body: (
      <>
        {' '}
        {select(
          '发送方式',
          'kind',
          Object.entries(modes).map(([k, v]) => [k, v + (drafts.get(k)?.enabled ? ' · 已启用' : '')]),
          kind,
        )}
        <div id="notify-fields">{fields()}</div>
        <div className="fields">
          {input('资源预警百分比', 'threshold', c.threshold, {
            type: 'number',
            min: '1',
            max: '100',
            required: true,
          })}
          {input('日报小时 (UTC)', 'hour', c.hour, {type: 'number', min: '0', max: '23', required: true})}
        </div>
        {check(
          '线路异常与恢复',
          'route_alerts',
          c.route_alerts,
          '使用已启用的渠道，持续 30 秒且至少三个采样周期异常才提醒，收到回传后解除。',
        )}
        {select(
          '线路告警协议',
          'route_protocol',
          [
            ['both', 'TCP + UDP'],
            ['tcp', 'TCP'],
            ['udp', 'UDP'],
          ],
          c.route_protocol || 'both',
        )}
        {check('发送每日用量报告', 'daily', c.daily)}
        {notice('渠道共用默认阈值和日报时间。已启用的告警规则优先于相同节点和指标的默认预警。')}
        {notice('通知记录和配置保存在控制器。密钥会随备份一起导出，请加密保管。')}
      </>
    ),
    confirm: async data => {
      update(data)
      const channels = [...drafts.values()]
      const active = channels.filter(x => x.enabled).map(x => modes[x.destination.kind])
      const payload = {
        version: c.version,
        route_alerts: data.has('route_alerts'),
        route_protocol: data.get('route_protocol'),
        daily: data.has('daily'),
        threshold: +data.get('threshold'),
        hour: +data.get('hour'),
        channels,
      }
      const commit = async () => {
        await request('/notifications', payload)
        close()
        notify('通知设置已保存')
        await mount()
      }
      if (active.length)
        ask(
          '保存设置',
          notice('运维告警和已启用的日报将发送到 ' + active.join('、') + '。请核对所有接收方。'),
          '确认保存',
          commit,
          false,
        )
      else await commit()
    },
  })
  const type = $('#sheet [name=kind]')
  type.onchange = () => {
    update(new FormData(type.form))
    kind = type.value
    mountRegion($('#notify-fields'), fields())
  }
}
export default {
  id: 'notifications',
  label: '通知与日报',
  icon: 'bell',
  group: '通知与集成',
  view,
  mount,
  actions: {
    'notice-customer-policy': editCustomers,
    ...opsActions,
    ...ruleActions(switchPanel),
    'notice-panel': id => switchPanel(id),
    'notice-edit': settings,
    'notice-channel': settings,
    'notice-test': (kind, el) =>
      ask(
        '发送测试通知',
        <>
          {' '}
          <strong>{modes[kind]}</strong>
          {notice('将向已配置的接收方实际发送一条测试消息。')}
        </>,
        '确认发送',
        async () => {
          await request('/notifications/test', {kind, version: +el.dataset.version})
          close()
          notify('通知已发送')
          await mount()
        },
        false,
      ),
  },
}
