import {mountRegion, attributeProps} from './react-root.js'
import {$, input, select, check, notice, title, button, empty, size} from './ui.js'
import {request} from './state.js'
import {open, close, ask, notify} from './sheet.js'
import {
  usageDetails,
  accountStatus,
  accountSummary,
  directions,
  cycles,
  label,
} from './account-limits-portal.js'

const resource = '/account-limits'
const GiB = 2 ** 30
const rate = {type: 'number', min: '0', max: '1000000', step: '1', required: true}
const seconds = {type: 'number', min: '1', max: '86400', step: '1', required: true}

function view() {
  return (
    <>
      {' '}
      {title(
        '账户共享额度',
        '汇总同一账户在所有节点的订阅、自助和按量入口。用量与限速均按账户计算。',
        button('account-limit-refresh', '刷新', 'refresh'),
      )}
      <div className="biz-summary" id="account-limit-overview" aria-live="polite">
        {label('正在读取共享额度…')}
      </div>
    </>
  )
}

function record(row) {
  return (
    <article className="record">
      <div className="between">
        <div className="inline">
          <strong translate="no">{row.email}</strong>
          {accountStatus(row)}
        </div>
        <div className="actions">
          {button('account-usage', '分栏用量', 'gauge', 'small', row.account)}
          {button('account-limit-edit', '配置策略', 'settings', 'small', row.account)}
        </div>
      </div>
      {row.enabled && (
        <>
          {' '}
          {accountSummary(row)}
          <small>
            {label('节点确认')} {row.confirmed || 0}
            {' / '}
            {row.nodes || 0}
            {row.cap_per_node > 0 && (
              <>
                {' '}
                {' · '}
                {label('每节点')} {Number((row.cap_per_node / 125000).toFixed(4))}
                {' Mbit/s'}
              </>
            )}
            {row.dynamic && row.window_at && (
              <>
                {' '}
                {' · '}
                {label('最近完整窗口')} {row.window_mbps.toFixed(2)}
                {' Mbit/s'}
              </>
            )}
          </small>
          {row.unsupported?.length > 0 &&
            notice(
              <>
                {' '}
                {label('无法执行策略，请核对以下节点的版本、入口计量及驱动。')} {row.unsupported.join(', ')}
              </>,
              'warn',
            )}
          {row.offline?.length > 0 &&
            notice(
              <>
                {' '}
                {label('离线节点保留最后收到的策略。')} {row.offline.join(', ')}
              </>,
              'warn',
            )}
          {row.meter_error?.length > 0 &&
            notice(
              <>
                {' '}
                {label('计量异常的节点')} {row.meter_error.join(', ')}
              </>,
              'warn',
            )}
        </>
      )}
    </article>
  )
}

async function mount() {
  const box = $('#account-limit-overview')
  if (!box) return
  const query = $('[name=account_search]', box)?.value || ''
  const pending = box.firstChild
  const rows = await request(resource)
  if (!box.isConnected || pending !== box.firstChild) return
  if (!rows.length) {
    mountRegion(box, empty('people', '暂无账户', '请先在账户管理中创建客户账户。'))
    return
  }
  rows.sort((a, b) => Number(b.enabled) - Number(a.enabled))
  const active = rows.filter(r => r.enabled)
  mountRegion(
    box,
    <>
      {' '}
      <section className="surface block biz-totals">
        {[
          ['已启用', active.length + ' / ' + rows.length],
          ['额度耗尽', active.filter(r => r.paused).length],
          ['动态限速中', active.filter(r => r.limited).length],
          ['待节点确认', active.filter(r => r.pending).length],
        ].map(([k, v], index) => (
          <div key={index}>
            <span data-i18n="">{k}</span>
            <strong>{v}</strong>
          </div>
        ))}
      </section>
      <section className="surface block">
        {input('查找账户', 'account_search', query, {
          type: 'search',
          placeholder: '邮箱或账户 ID',
          autoComplete: 'off',
        })}
        <div id="account-limit-rows"></div>
        {notice(
          label(
            '用量按 UTC 周期统计。节点通常每 30 秒上报，离线补报和采样间隔会产生误差。额度耗尽后，各节点收到指令时暂停转发。',
          ),
        )}
      </section>
    </>,
  )
  const field = $('[name=account_search]', box)
  const list = $('#account-limit-rows', box)
  const render = () => {
    const term = field.value.trim().toLowerCase()
    const found = rows.filter(r => [r.email, r.account].some(v => v.toLowerCase().includes(term)))
    mountRegion(
      list,
      <>
        {' '}
        {found.slice(0, 50).map(record)}
        {found.length > 50 &&
          notice(
            <>
              {' '}
              {label('仅显示前 50 个匹配账户。可输入邮箱或账户 ID 缩小范围。')}
              {' · '}
              {found.length}
            </>,
          )}
        {!found.length && notice(label('没有匹配的账户。'))}
      </>,
    )
  }
  field.oninput = render
  render()
}

async function usage(id) {
  const data = await request(resource + '/usage?account=' + encodeURIComponent(id))
  if (data.account !== id) throw new Error('账户已变更')
  open({
    title: '账户用量 · ' + id,
    apply: '重置两栏展示',
    body: (
      <>
        {' '}
        {usageDetails(data)}
        {notice('只重置这两栏展示，不返还额度、撤销扣款或改写历史账单。同日延迟上报会计入新展示值。')}
      </>
    ),
    confirm: () =>
      ask(
        '重置两栏展示',
        <>
          {' '}
          <p>{id}</p>
          {usageDetails(data)}
        </>,
        '确认重置',
        async () => {
          await request(resource + '/usage', {account: id, version: data.version})
          await usage(id)
        },
      ),
  })
}
const drivers = [
  'native',
  'gost',
  'realm',
  'nginx',
  'socat',
  'fxp-v1',
  'fxp-v2udp',
  'fxp-v3',
  'nftables-managed',
  'iptables-managed',
  'external',
  'nftables',
  'iptables',
]
const tunnels = {
  direct: '直连',
  relay: '中继及正向隧道',
  reverse: '反向隧道',
  wireguard: 'WireGuard',
  external: '外部传输',
}
async function edit(id) {
  const row = (await request(resource)).find(r => r.account === id)
  if (!row) throw new Error('账户已变更，请刷新。')
  const d = row.dynamic || {}
  open({
    title: (
      <>
        {' '}
        {label('共享额度')}
        {' · '}
        <span translate="no">{row.email}</span>
      </>
    ),
    apply: '核对策略',
    body: (
      <>
        {' '}
        {check('启用账户策略', 'enabled', row.enabled, '关闭后，各节点将在下次成功同步时解除此策略。')}
        <div className="fields">
          {input(
            '整户截止时间（含时区）',
            'expires',
            row.expires ? new Date(row.expires * 1000).toISOString() : '',
            {placeholder: '2028-01-01T00:00:00+08:00'},
            '留空长期有效，截止时节点本地停服。',
          )}
          {input(
            '总规则数',
            'max_rules',
            row.max_rules || 0,
            {type: 'number', min: '0', max: '12000', required: true},
            '停用的自助规则仍占名额，0 不限。',
          )}
          {input(
            '总入口端口数',
            'max_ports',
            row.max_ports || 0,
            rate,
            '每条规则每入口占 1 个，TCP + UDP 同端口计一次，含预留段和待付款预占。',
          )}
          {select(
            '套餐展示统计定时重置',
            'display_cycle',
            [['', '不自动重置'], ...Object.entries(cycles)],
            row.display_cycle || '',
          )}
        </div>
        {check('停止新增规则', 'no_create', row.no_create)}
        {check('允许用户重置本人无独立额度的自助规则展示值', 'allow_reset', row.allow_reset)}
        <details className="fold">
          <summary>允许的驱动与隧道类别</summary>
          <p>每组留空表示不限，仍须符合原有授权。反向 WireGuard 线路要求两类同时获准。</p>
          <div className="fields">
            {drivers.map((v, index) => (
              <label key={index} className="check">
                <input
                  type="checkbox"
                  name="drivers"
                  defaultValue={v ?? ''}
                  {...attributeProps(row.drivers?.includes(v) ? 'checked' : '')}
                />
                <span>{v}</span>
              </label>
            ))}
          </div>
          <div className="fields">
            {Object.entries(tunnels).map(([v, name]) => (
              <label key={v} className="check">
                <input
                  type="checkbox"
                  name="tunnels"
                  defaultValue={v ?? ''}
                  {...attributeProps(row.tunnels?.includes(v) ? 'checked' : '')}
                />
                <span>{name}</span>
              </label>
            ))}
          </div>
        </details>
        <div className="fields">
          {input(
            '共享额度（GiB）',
            'quota',
            row.quota_bytes / GiB,
            {type: 'number', min: '0', step: 'any', required: true},
            '填 0 不设流量上限。',
          )}
          {input(
            '每台入口共享来源 IP 数',
            'max_ips',
            row.max_ips || 0,
            {type: 'number', min: '0', max: '36864', step: '1', required: true},
            '0 不限制，同机同来源跨规则只占一个 IP。',
          )}
          {input(
            '每台入口共享会话数',
            'max_connections',
            row.max_connections || 0,
            {type: 'number', min: '0', max: '36864', step: '1', required: true},
            'TCP 和 UDP 分别计会话。握手期间也会预占名额。',
          )}
          {input(
            '活跃 IP 时长（秒）',
            'active_seconds',
            row.active_seconds || 0,
            {type: 'number', min: '0', max: '86400', required: true},
            '时长或字节任一达标就计入，两个都为 0 则立即计入。',
          )}
          {input(
            '活跃 IP 流量（字节）',
            'active_bytes',
            row.active_bytes || 0,
            {type: 'number', min: '0', max: '1099511627776', required: true},
            '观察期间占会话数，建议同时设置会话上限。',
          )}
          {input(
            '超额后共享限速（Mbit/s）',
            'over_mbps',
            row.over_mbps || 0,
            rate,
            '0 表示达到共享额度就停服。',
          )}
          {input('计量倍率', 'multiplier', row.multiplier_milli / 1000, {
            type: 'number',
            min: '0.001',
            max: '1000',
            step: '0.001',
            required: true,
          })}
          {select('计量方向', 'direction', Object.entries(directions), row.direction)}
          {select('重置周期（UTC）', 'cycle', Object.entries(cycles), row.cycle)}
          {input(
            '每月重置日',
            'reset_day',
            row.reset_day,
            {type: 'number', min: '1', max: '31', step: '1', required: true},
            '短月取该月最后一天。',
          )}
        </div>
        {check(
          '启用动态限速',
          'dynamic',
          !!row.dynamic,
          '所有节点合计双向实际速率。触发后按入口节点均分，单个节点上的全部线路共用其份额。',
        )}
        <div id="account-rate" className="fields">
          {input('触发值（Mbit/s）', 'trigger_mbps', d.trigger_mbps ?? 100, rate)}
          {input('触发窗口（秒）', 'trigger_seconds', d.trigger_seconds ?? 60, seconds)}
          {input('临时上限（Mbit/s）', 'limit_mbps', d.limit_mbps ?? 50, rate)}
          {input('解除值（Mbit/s）', 'release_mbps', d.release_mbps ?? 25, rate)}
          {input('解除窗口（秒）', 'release_seconds', d.release_seconds ?? 120, seconds)}
          {input('最短限速时间（秒）', 'cooldown', row.cooldown || 0, {
            type: 'number',
            min: '0',
            max: '86400',
            required: true,
          })}
        </div>
        {notice(
          '共享计量、会话门槛及动态限速需开启入口计量，支持受管 Netfilter。额度按整个当前周期重算，独立于套餐和按量账单。',
        )}
      </>
    ),
    confirm: data => {
      const quota = Math.round(Number(data.get('quota')) * GiB)
      if (!Number.isSafeInteger(quota) || quota < 0) throw new Error('额度须小于 8 PiB。')
      const payload = {
        account: id,
        version: row.version,
        enabled: data.has('enabled'),
        quota_bytes: quota,
        max_ips: Number(data.get('max_ips')),
        max_connections: Number(data.get('max_connections')),
        multiplier_milli: Math.round(Number(data.get('multiplier')) * 1000),
        direction: data.get('direction'),
        cycle: data.get('cycle'),
        reset_day: Number(data.get('reset_day') || 1),
      }
      const date = data.get('expires').trim()
      if (date && (!/(Z|[+-]\d\d:\d\d)$/.test(date) || !Number.isFinite(Date.parse(date))))
        throw new Error('请填写带时区的截止时间。')
      Object.assign(payload, {
        expires: date ? Math.floor(Date.parse(date) / 1000) : 0,
        no_create: data.has('no_create'),
        allow_reset: data.has('allow_reset'),
        drivers: data.getAll('drivers'),
        tunnels: data.getAll('tunnels'),
        display_cycle: data.get('display_cycle'),
      })
      for (const name of [
        'max_rules',
        'max_ports',
        'active_seconds',
        'active_bytes',
        'over_mbps',
        'cooldown',
      ])
        payload[name] = Number(data.get(name))
      if (data.has('dynamic')) {
        const dynamic = {}
        for (const k of ['trigger_mbps', 'trigger_seconds', 'limit_mbps', 'release_mbps', 'release_seconds'])
          dynamic[k] = Number(data.get(k))
        if (!(dynamic.trigger_mbps > dynamic.limit_mbps && dynamic.limit_mbps > dynamic.release_mbps))
          throw new Error('触发值须高于临时上限，临时上限须高于解除值。')
        payload.dynamic = dynamic
      }
      ask(
        '确认账户策略',
        <>
          {' '}
          <strong translate="no">{row.email}</strong>
          {payload.enabled ? (
            <>
              {' '}
              {(payload.max_ips > 0 || payload.max_connections > 0) && (
                <p>
                  {label('每台入口')}
                  {' · IP '}
                  {payload.max_ips || '∞'}
                  {' · '}
                  {label('会话')} {payload.max_connections || '∞'}
                </p>
              )}
              {quota > 0 && (
                <p>
                  {size(quota)}
                  {' · '}
                  {label(directions[payload.direction])}
                  {' × '}
                  {payload.multiplier_milli / 1000}
                  {' · '}
                  {label(cycles[payload.cycle])}
                  {payload.cycle === 'monthly' && (
                    <>
                      {' '}
                      {' · '}
                      {label('每月重置日')} {payload.reset_day}
                    </>
                  )}
                </p>
              )}
              {payload.dynamic && (
                <p>
                  {label('双向平均速率')}
                  {' · '}
                  {payload.dynamic.trigger_seconds}
                  {' s ≥ '}
                  {payload.dynamic.trigger_mbps}
                  {' Mbit/s → '}
                  {label('限至')} {payload.dynamic.limit_mbps}
                  {' Mbit/s · '}
                  {payload.dynamic.release_seconds}
                  {' s ≤ '}
                  {payload.dynamic.release_mbps}
                  {' Mbit/s → '}
                  {label('解除限速')}
                </p>
              )}
              <p>
                {'总规则 '}
                {payload.max_rules || '∞'}
                {' · 总入口端口 '}
                {payload.max_ports || '∞'}
                {' · '}
                {payload.no_create ? '停止新增' : '允许按授权新增'}
                {' · '}
                {date || '未设截止日'}
              </p>
              <p>
                {'驱动 '}
                {payload.drivers.join(' / ') || '不限'}
                {' · 隧道 '}
                {payload.tunnels.join(' / ') || '不限'}
              </p>
              {!!quota &&
                notice(
                  payload.over_mbps
                    ? '超额后共享限速 ' + payload.over_mbps + ' Mbit/s'
                    : '达到额度时暂停全部受管入口。',
                  'warn',
                )}
            </>
          ) : (
            notice('关闭账户策略后，原有套餐、线路和按量计费规则继续生效。')
          )}
        </>,
        '确认保存',
        async () => {
          await request(resource, payload)
          close()
          notify('账户策略已保存，等待节点同步')
          await mount()
        },
        false,
      )
    },
  })
  const display = $('#sheet [name=display_cycle]'),
    cycle = $('#sheet [name=cycle]'),
    day = $('#sheet [name=reset_day]')
  const dynamic = $('#sheet [name=dynamic]'),
    fields = $('#account-rate')
  display.onchange = cycle.onchange = () => {
    day.closest('label').hidden = day.disabled = cycle.value !== 'monthly' && display.value !== 'monthly'
  }
  dynamic.onchange = () => {
    fields.hidden = !dynamic.checked
    for (const field of fields.querySelectorAll('input')) field.disabled = fields.hidden
  }
  cycle.onchange()
  dynamic.onchange()
}
export default {
  id: 'account-limits',
  label: '账户共享额度',
  group: '账户与计费',
  icon: 'gauge',
  view,
  mount,
  actions: {'account-usage': usage, 'account-limit-refresh': mount, 'account-limit-edit': edit},
}
