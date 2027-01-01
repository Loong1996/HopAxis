import {mountRegion, appendRegion} from './react-root.js'
import {$, button, check, input, select, notice, empty, status, stamp, makeID, details} from './ui.js'
import {catalog, request, name} from './state.js'
import {open, ask, close, notify} from './sheet.js'

const hosts = '/notifications/hosts',
  daily = '/notifications/daily'
const cycles = {
  daily: '每天',
  weekly: '每周',
  monthly: '每月',
  quarterly: '每季度',
  annual: '每年',
  custom: '自定义周期',
}
const states = {normal: '有效', expired: '已到期', soon: '即将到期', absent: '待登记'}
const messages = {sent: '已发送', retry: '待重试', sending: '结果待核实'}
const methods = {smtp: 'SMTP', telegram: 'Telegram', discord: 'Discord', webhook: 'HTTPS Webhook'}
const local = () => Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
const amount = (n, c) => c + ' ' + (n / 100).toFixed(2)
const renderTime = ms => {
  const t = new Date(ms)
  return new Date(ms - t.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}
const recipient = (v = {}, channels = []) => (
  <div data-recipient="" className="record">
    <div className="fields">
      {input('管理员标识', 'operator', v.name, {required: true, maxLength: '48'})}
      {select(
        '通知渠道',
        'ops-method',
        channels.map(k => [k, methods[k]]),
        v.channel,
      )}
      {input(
        '指定收件人',
        'operator-target',
        v.recipient,
        {maxLength: '254'},
        'SMTP 或 Telegram 可指定收件邮箱或会话 ID。留空使用已配置的接收人。',
      )}
    </div>
    {button('ops-drop-recipient', '移除接收人', 'close', 'small plain')}
  </div>
)
function summary(v) {
  return (
    <div className="record">
      <strong translate="no">
        {v.day}
        {' · '}
        {v.zone}
      </strong>
      <p data-i18n="">
        {'管理在线 '}
        {v.online}
        {' / '}
        {v.hosts}
        {' · 监测覆盖 '}
        {v.observed_seconds}
        {' / '}
        {v.period_seconds}
        {' s'}
      </p>
      {details([
        ['实际上传', v.traffic.rx + ' B'],
        ['实际下载', v.traffic.tx + ' B'],
        [
          '在线实收',
          v.receipts_enabled
            ? Object.entries(v.amounts || {})
                .map(([c, n]) => c + ' ' + n)
                .join(' · ') || '暂无入账'
            : '未启用收款统计',
        ],
      ])}
      {v.traffic.missing && notice('该时段有入口采样缺口，所示用量为已收到的部分。', 'warn')}
    </div>
  )
}
function showReports(root, d) {
  const c = d.schedule
  const active = (d.channels || []).length
  root.ops = d
  mountRegion(
    root,
    <>
      {' '}
      <div className="between">
        <h2>运维日报</h2>
        {button('ops-settings', '推送设置', 'settings', 'small primary')}
      </div>
      <p>
        {c.enabled
          ? c.zone +
            ' · ' +
            String(c.hour).padStart(2, '0') +
            ':' +
            String(c.minute).padStart(2, '0') +
            ' · ' +
            c.recipients.length +
            ' 位接收人'
          : '高级日报未启用，沿用原通知设置。'}
      </p>
      {!active && notice('请先配置可用的通知渠道。预览不会投递。')}
      <div className="inline">
        {input('完整自然日', 'ops-day', d.report.day, {type: 'date', required: true})}
        {button('ops-preview', '查看预览', 'eye', 'small')}
      </div>
      {summary(d.report)}
      <details className="fold" open>
        <summary>实际发送内容</summary>
        <div>
          {d.preview.split('\n').map((line, index) => (
            <p key={index} translate="no">
              {line}
            </p>
          ))}
        </div>
      </details>
      <small>
        流量仅包含已上报的入口流量。非 UTC
        日按控制器的本地日界线记录。金额按入账时间和原币种统计，不重复计入余额消费。
      </small>
      <h3>投递记录</h3>
      {Object.entries(d.deliveries || {})
        .sort(([, a], [, b]) => b.at - a.at)
        .map(([id, x]) => (
          <div key={id} className="record">
            <div className="between">
              <strong translate="no">
                {x.day}
                {' · '}
                {x.admin}
                {' · '}
                {methods[x.channel]}
              </strong>
              {status(messages[x.state], x.state === 'sent' ? 'ok' : 'warn')}
            </div>
            <small>
              {stamp(new Date(x.at * 1000))}
              {' · '}
              {x.attempts}
              {' 次'}
            </small>
            {x.state === 'sending' && (
              <div className="inline">
                {button('ops-sent', '标记已送达', 'done', 'small', id)}
                {button('ops-retry', '允许重试', 'refresh', 'small', id)}
              </div>
            )}
          </div>
        ))}
    </>,
  )
}
async function viewReport(root, day = '') {
  const d = await request(daily + (day ? '?day=' + encodeURIComponent(day) : ''))
  if (root.isConnected && root.mode === 'daily') showReports(root, d)
}
function openReport(root) {
  const d = root.ops,
    c = d.schedule
  const rows = c.recipients || []
  open({
    title: '运维日报设置',
    wide: true,
    apply: '核对推送设置',
    body: (
      <>
        {' '}
        {check(
          '启用高级日报',
          'daily-enabled',
          c.enabled,
          '启用后取代原 UTC 简报。按接收人分别投递，最多补发最近 7 天。',
        )}
        <div className="fields">
          {input('时区', 'ops-zone', c.zone || local(), {
            required: true,
            maxLength: '64',
            placeholder: 'Asia/Shanghai',
          })}
          {input(
            '发送时间',
            'ops-time',
            String(c.hour).padStart(2, '0') + ':' + String(c.minute).padStart(2, '0'),
            {
              type: 'time',
              required: true,
            },
          )}
        </div>
        <div id="ops-recipients">{rows.map(r => recipient(r, d.channels || []))}</div>
        {d.channels?.length
          ? button('ops-add-recipient', '增加接收人', 'add', 'small')
          : notice('请先配置通知渠道。')}
        {notice(
          '只添加已获授权的管理员。预览含用量、离线记录及按币种实收，不在消息中写入客户邮箱和落地地址。',
          'warn',
        )}
      </>
    ),
    confirm: form => {
      const names = form.getAll('operator'),
        method = form.getAll('ops-method'),
        to = form.getAll('operator-target')
      const [hour, minute] = form.get('ops-time').split(':').map(Number)
      const schedule = {
        enabled: form.has('daily-enabled'),
        zone: form.get('ops-zone').trim(),
        hour,
        minute,
        recipients: names.map((v, i) => ({name: v.trim(), channel: method[i], recipient: to[i].trim()})),
      }
      if (schedule.enabled && !names.length) throw new Error('请选择日报接收人')
      ask(
        '核对推送设置',
        <>
          {' '}
          <p>{schedule.enabled ? schedule.zone + ' ' + form.get('ops-time') : '关闭高级日报'}</p>
          {schedule.enabled &&
            schedule.recipients.map((x, index) => (
              <p key={index} translate="no">
                {x.name}
                {' · '}
                {methods[x.channel]}
                {' · '}
                {x.recipient || '渠道默认接收人'}
              </p>
            ))}
        </>,
        '确认保存',
        async () => {
          await request(daily, {action: 'schedule', daily: schedule, version: c.version, confirm: true})
          close()
          notify('日报设置已保存')
          await viewReport(root)
        },
        false,
      )
    },
  })
}
function house(root) {
  const d = root.ops,
    {hosts: records, costs} = d.book
  mountRegion(
    root,
    <>
      {' '}
      <div className="between">
        <h2>服务器续费台账</h2>
        <small data-i18n="">仅登记成本，不向供应商付款。</small>
      </div>
      <div className="inline">
        {Object.entries(costs).map(([c, v]) =>
          Object.entries(v).map(([k, n]) => status(amount(n, c) + ' / ' + cycles[k], 'muted')),
        )}
      </div>
      <div className="fields">
        {input('搜索', 'bill-query', '', {type: 'search', placeholder: '节点、服务商或备注'})}
        {select('到期状态', 'bill-state', [['', '全部'], ...Object.entries(states)], '')}
      </div>
      <div id="bill-rows"></div>
    </>,
  )
  const query = $('[name=bill-query]', root),
    kind = $('[name=bill-state]', root)
  const draw = (offset = 0) => {
    const search = query.value.trim().toLowerCase()
    const filtered = catalog().nodes.filter(n => {
      const r = records[n.id]
      return (
        r &&
        (!kind.value || kind.value === r.state) &&
        [n.id, n.name, r.bill.provider, r.bill.note].some(x =>
          String(x || '')
            .toLowerCase()
            .includes(search),
        )
      )
    })
    mountRegion(
      $('#bill-rows', root),
      <>
        {' '}
        {filtered.length
          ? filtered.slice(offset, offset + 50).map((n, index) => {
              const r = records[n.id],
                b = r.bill,
                valid = r.state !== 'absent'
              return (
                <div key={index} className="record">
                  <div className="between">
                    <strong translate="no">
                      {n.name || n.id} {valid && ' · ' + b.provider}
                    </strong>
                    {status(
                      states[r.state],
                      r.state === 'expired' ? 'bad' : r.state === 'soon' ? 'warn' : 'muted',
                    )}
                  </div>
                  {valid && (
                    <>
                      {' '}
                      <p translate="no">
                        {amount(b.cost_minor, b.currency)}
                        {' / '}
                        {cycles[b.cycle]}
                        {'　'}
                        {b.due.replace('T', ' ')}
                        {' · '}
                        {b.zone}
                      </p>
                      <small translate="no">{b.note}</small>
                      {b.muted_until > Date.now() / 1000 && status('提醒已静默', 'warn')}
                    </>
                  )}
                  <div className="inline">
                    {button('bill-edit', valid ? '编辑' : '登记', 'edit', 'small', n.id)}
                    {valid && button('bill-renew', '登记续费', 'history', 'primary small', n.id)}
                    {valid && button('bill-extend', '仅延期', 'next', 'small', n.id)}
                    {button('bill-history', '记录', 'rows', 'small', n.id)}
                    {valid && button('bill-remove', '清除登记', 'trash', 'plain small', n.id)}
                  </div>
                </div>
              )
            })
          : empty('node', '没有匹配的主机', '请接入节点或调整筛选。')}
        <div className="inline">
          {offset > 0 && button('bill-page', '上一页', 'back', 'small', String(offset - 50))}
          {offset + 50 < filtered.length &&
            button('bill-page', '下一页', 'next', 'small', String(offset + 50))}
        </div>
      </>,
    )
  }
  query.oninput = kind.onchange = () => draw()
  root.showPage = draw
  draw()
}
export async function mountOps(root, panel) {
  root.mode = panel
  if (panel === 'daily') return viewReport(root)
  const d = await request(hosts)
  if (root.isConnected && root.mode === panel) {
    root.ops = d
    house(root)
  }
}
const center = () => $('#notification-center')
function entry(id, action) {
  const root = center(),
    d = root.ops,
    r = d.book.hosts[id],
    b = r.bill
  const label = name('nodes', id),
    key = makeID('host')
  const submit = async values => {
    await request(hosts, {action, id, version: r.version, catalog: d.catalog, key, confirm: true, ...values})
    close()
    notify('主机台账已保存')
    await mountOps(root, 'hosts')
  }
  if (action === 'remove')
    return ask('清除主机登记', notice('将取消该主机的到期提醒，保留历史续费记录。', 'warn'), '确认清除', () =>
      submit({}),
    )
  if (action !== 'save')
    return open({
      title: action === 'renew' ? '登记续费' : '仅延期',
      body: (
        <>
          {' '}
          <strong translate="no">
            {label}
            {' · '}
            {b.provider}
          </strong>
          {notice('当前到期时间 ' + b.due + ' · ' + b.zone)}
          {input('新到期时间', 'due', r.next, {type: 'datetime-local', required: true})}
          {input('本次备注', 'note', '', {maxLength: '256'})}
          {notice(
            action === 'renew'
              ? '登记本次成本 ' + amount(b.cost_minor, b.currency) + '。不进行实际付款。'
              : '延期不会产生新的成本。',
          )}
        </>
      ),
      apply: '保存记录',
      confirm: f => submit({due: f.get('due'), note: f.get('note').trim()}),
    })
  const isNew = !b.provider
  open({
    title: '主机维护 · ' + label,
    wide: true,
    body: (
      <>
        {' '}
        <div className="fields">
          {input('服务商', 'provider', b.provider, {required: true, maxLength: '80'})}
          {select('账单周期', 'cycle', Object.entries(cycles), b.cycle || 'monthly')}
          {input(
            '成本金额',
            'cost',
            ((b.cost_minor || 0) / 100).toFixed(2),
            {inputMode: 'decimal', required: true},
            '每个账期的实际成本，保留两位小数。',
          )}
          {input('币种', 'currency', b.currency || 'CNY', {required: true, maxLength: '3'})}
          {input('到期时间', 'due', b.due, {type: 'datetime-local', required: true})}
          {input('账单时区', 'zone', b.zone || local(), {required: true, placeholder: 'Asia/Shanghai'})}
          {input('提前天数', 'days', isNew ? 7 : b.days_before, {
            type: 'number',
            min: '0',
            max: '180',
            required: true,
          })}
          {input('静默至（浏览器时区）', 'mute', b.muted_until ? renderTime(b.muted_until * 1000) : '', {
            type: 'datetime-local',
          })}
        </div>
        {input('备注', 'note', b.note, {maxLength: '256'})}
        {check('上下线提醒', 'connectivity', isNew || b.connectivity)}
        {check('主机流量提醒', 'traffic', isNew || b.traffic, '与节点调度额度、动态限速和网卡告警联动。')}
        {check('续费提醒', 'renewal', b.renewal)}
        {notice('提醒使用已开启的通知渠道，备注不会随消息发出。')}
      </>
    ),
    apply: '保存台账',
    confirm: f => {
      const money = f.get('cost').trim()
      if (!/^\d{1,11}(?:\.\d{1,2})?$/.test(money)) throw new Error('金额须为非负数，至多两位小数')
      const [major, fraction = ''] = money.split('.')
      return submit({
        bill: {
          provider: f.get('provider').trim(),
          cycle: f.get('cycle'),
          cost_minor: Number(major) * 100 + Number(fraction.padEnd(2, '0')),
          currency: f.get('currency').trim().toUpperCase(),
          due: f.get('due'),
          zone: f.get('zone').trim(),
          days_before: +f.get('days'),
          muted_until: f.get('mute') ? Date.parse(f.get('mute')) / 1000 : 0,
          note: f.get('note').trim(),
          traffic: f.has('traffic'),
          renewal: f.has('renewal'),
          connectivity: f.has('connectivity'),
        },
      })
    },
  })
}
async function reconcile(id, action) {
  const root = center(),
    v = root.ops.schedule.version
  ask(
    '核对投递记录',
    notice('请先核实收件端的实际送达情况。允许重试可能重复发送。', 'warn'),
    '确认',
    async () => {
      await request(daily, {action, id, version: v, confirm: true})
      close()
      notify('发送记录已更新')
      await viewReport(root)
    },
  )
}
export const opsActions = {
  'bill-edit': id => entry(id, 'save'),
  'bill-renew': id => entry(id, 'renew'),
  'bill-extend': id => entry(id, 'extend'),
  'bill-remove': id => entry(id, 'remove'),
  'bill-page': v => center().showPage(+v),
  'bill-history': async id => {
    const d = await request(hosts + '?id=' + encodeURIComponent(id))
    open({
      title: '续费记录',
      body: d.history.length
        ? d.history.map((x, index) => (
            <div key={index} className="record">
              <strong>
                {x.kind === 'renew' ? '续费' : '延期'}
                {' · '}
                {amount(x.cost_minor, x.currency)}
              </strong>
              <p>
                {x.from}
                {' → '}
                {x.due}
                {' · '}
                {x.zone}
              </p>
              <small translate="no">{x.note}</small>
            </div>
          ))
        : notice('暂无记录'),
    })
  },
  'ops-preview': () => viewReport(center(), $('[name=ops-day]').value),
  'ops-settings': () => openReport(center()),
  'ops-drop-recipient': (_, el) => el.closest('[data-recipient]').remove(),
  'ops-add-recipient': () => appendRegion($('#ops-recipients'), recipient({}, center().ops.channels)),
  'ops-retry': id => reconcile(id, 'retry'),
  'ops-sent': id => reconcile(id, 'sent'),
}
