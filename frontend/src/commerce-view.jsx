import {mountRegion} from './react-root.js'
import {productSummary} from './account-product.js'
import {t as tr} from './i18n.js'
import './inventory-en.js'
import {ticketDesk, ticketActions, openTicket} from './tickets.js'
import {button, notice, input, select, tabs, status, details, stamp, makeID, size} from './ui.js'
import {open, close, notify, ask} from './sheet.js'
import {request} from './commerce-request.js'

export const money = cents => '¥' + (cents / 100).toFixed(2)
export const when = seconds =>
  seconds === 253402300799 ? '永久有效' : seconds ? stamp(seconds * 1000) : '已撤销'
export const person = (d, id) => d.accounts.find(a => a.id === id)?.email || '已移除'
export const product = (d, id) => d.plans.find(a => a.id === id)?.body.name || '历史套餐'
export const empty = text => <div className="biz-empty">{text}</div>
export const row = (label, detail, actions) => (
  <div className="biz-row">
    <div>
      <strong>{label}</strong>
      <p>{detail}</p>
    </div>
    <div className="actions">{actions}</div>
  </div>
)
export const amount = (label, key = 'amount', min = '0.01') =>
  input(label, key, '', {type: 'number', step: '0.01', required: true, min: min, max: '1000000000'})
export const cents = raw => Math.round(Number(raw) * 100)
export const key = () => makeID('o')
export const words = {
  commission_transfer: '推广佣金转余额',
  metered: '按流量计费',
  order: '订单预扣',
  refund: '回退返还',
  payment: '在线充值',
  commission: '邀请奖励',
  withdraw: '提现申请',
  release: '提现退回',
  adjust: '人工调账',
  redeem: '余额兑换',
}
export const captions = {
  contract: '修改合同',
  online: '在线直付',
  redeem: '套餐兑换',
  sync: '同步套餐',
  bonus_expire: '赠量到期',
  checkin: '签到赠流量',
  renew: '自动续费',
  admin_pack: '管理员补流量',
  pack: '一次性加量',
  gift: '赠送',
  stop: '停用',
  purchase: '购买',
}
const balanceNote = '金额按人民币结算。仅下发成功的订单发放权益，失败后回退并返还余额。'
export const stateLabel = {
  historical: '导入待复核',
  awaiting: '待付款',
  cancelled: '已取消',
  pending: '处理中',
  completed: '已完成',
  failed: '已回退',
  open: '待回复',
  processing: '处理中',
  answered: '已回复',
  resolved: '已解决',
  closed: '已关闭',
  paid: '已结算',
  rejected: '已退回',
}
function badge(k) {
  return status(
    stateLabel[k] || k,
    ['failed', 'rejected'].includes(k) ? 'bad' : ['pending', 'open'].includes(k) ? 'warn' : 'ok',
  )
}
function stockDetails(inv) {
  if (!inv) return ''
  const sold = inv.mode === 'sold'
  return (
    <>
      {' '}
      <br />
      <span data-i18n="">{sold ? '剩余可购期数' : '剩余新购名额'}</span>{' '}
      {inv.remaining < 0 ? <span data-i18n="">不限</span> : inv.remaining}
      {inv.used != null && (
        <>
          {' '}
          {' · '}
          <span data-i18n="">
            {sold ? '累计售出' : inv.mode === 'subscription' ? '累计新订阅' : '在用订阅'}
          </span>{' '}
          {inv.used}
          {' · '}
          <span data-i18n="">预占</span> {inv.reserved}
        </>
      )}
    </>
  )
}
export function planDetails(p, inventory) {
  return (
    <>
      {' '}
      {money(p.price)}
      {' / '}
      {p.days}
      {' 天 · 上传 '}
      {p.up ? p.up + ' Mbit/s' : '不限'}
      {' · 下载 '}
      {p.down ? p.down + ' Mbit/s' : '不限'}
      {productSummary(p.limits, !!p.selfservice)}
      {p.limits?.quota_bytes > 0 && (
        <>
          {' '}
          {' · '}
          <span data-i18n="">{p.selfservice ? '共享' : '每入口'}</span> {size(p.limits.quota_bytes)}
        </>
      )}
      {p.limits?.max_ips > 0 && ' · ' + p.limits.max_ips + ' 个 IP'}
      {p.limits?.max_connections > 0 && ' · ' + p.limits.max_connections + ' 个连接'}
      {p.limits?.quota_bytes > 0 && (
        <>
          {' '}
          <br />
          <span data-i18n="">计量公式</span>
          {' · '}
          <span data-i18n="">
            {{max: '取较大值', upload: '上传', download: '下载'}[p.limits.direction] || '合计'}
          </span>
          {' × '}
          {(p.limits.multiplier_milli || 1000) / 1000}
          {'· '}
          <span data-i18n="">
            {{daily: '每日重置', weekly: '每周一重置', monthly: '每月重置'}[p.limits.reset] || '不重置'}
          </span>{' '}
          {p.limits.reset === 'monthly' ? p.limits.reset_day || 1 : ''}
          {' UTC'}
        </>
      )}
      {!!p.periods?.length && (
        <>
          {' '}
          <br />
          {'可选周期 · '}
          {p.periods
            .map(
              v =>
                money(v.price) +
                ' / ' +
                v.days +
                ' 天' +
                (v.discount_bps ? '（按天折算 × ' + v.discount_bps / 100 + '%）' : ''),
            )
            .join(' · ')}
        </>
      )}
      {p.max_quantity > 1 && (
        <>
          {' '}
          <br />
          {'每单最多 '}
          {p.max_quantity}
          {' 期，仅延长有效期'}
        </>
      )}
      {p.stock_mode === 'sold' && (
        <>
          {' '}
          <br />
          <span data-i18n="">新购和续费均按期数扣减库存。</span>
        </>
      )}
      {p.stock_mode === 'subscription' && (
        <>
          {' '}
          <br />
          新订阅占一席，续费不再占，停用或到期不返还。
        </>
      )}
      {stockDetails(inventory)}
    </>
  )
}
export function contractSummary(s) {
  const c = s.contract
  if (!c) return ''
  const t = c.terms
  return (
    <p>
      {s.selfservice && (
        <>
          {' '}
          {'规则 '}
          {c.limit || '不限'}
          {' · 预留端口 '}
          {c.reserve || '实时分配'}
          {' · '}
        </>
      )}
      {'基础流量 '}
      {c.quota_bytes ? size(c.quota_bytes) : '不限'}
      {s.expires !== 253402300799 && (
        <>
          {' '}
          {' · '}
          {t.no_renew
            ? '禁止自行续费'
            : '默认续费 ' + money(t.price ?? c.plan_price) + ' / ' + c.days + ' 天'}
          {t.no_auto && ' · 禁止自动续费'}
        </>
      )}
      {t.pinned && ' · 独立权益'}{' '}
    </p>
  )
}
export function subscriptions(data, admin) {
  return (
    <>
      {' '}
      <h3>{admin ? '订阅管理' : '我的入口'}</h3>
      {data.subscriptions.map((s, index) => {
        const active = s.expires > Date.now() / 1000
        return (
          <div key={index} className="biz-row">
            <div>
              <strong>{product(data, s.plan)}</strong>{' '}
              {!s.expires
                ? status('已停用', 'muted')
                : active
                  ? status('有效', 'ok')
                  : status('已到期', 'warn')}
              <p>
                {admin && person(data, s.account) + ' · '}
                {s.expires ? when(s.expires) + ' 到期' : '已停止提供此入口'}
              </p>
              {s.endpoints?.length > 0 && (
                <div className="biz-entries">
                  {s.endpoints.map((endpoint, index) => (
                    <code key={index}>
                      {endpoint}
                      {button('biz-copy', '复制', 'copy', 'small plain', endpoint)}
                    </code>
                  ))}
                </div>
              )}
              {contractSummary(s)}
              {s.selfservice && <p data-i18n="">自助转发权益</p>}
              {active && !s.selfservice && !s.endpoints?.length && (
                <p data-i18n="">入口当前不可用，请联系管理员。</p>
              )}
              {s.upload != null && (
                <small data-i18n="">
                  {'当月已报入口用量　上传 '}
                  {size(s.upload)}
                  {'　下载 '}
                  {size(s.download)}
                </small>
              )}
            </div>
            {admin &&
              s.contract &&
              button('biz-contract', '修改合同', 'edit', 'small', s.account + '/' + s.plan)}
            {admin &&
              !active &&
              button('biz-archive', '归档清理', 'trash', 'small red', s.account + '/' + s.plan)}
            {admin &&
              data.traffic_grants &&
              active &&
              button('biz-traffic', '补流量', 'add', 'small', s.account + '/' + s.plan)}
            {admin &&
              s.expires > 0 &&
              button('biz-stop', '停用', 'pause', 'small red', s.account + '/' + s.plan)}
          </div>
        )
      })}
      {!data.subscriptions.length && empty(tr('暂无订阅。'))}
    </>
  )
}
export function orderRows(data, admin, onlyRows = false) {
  return (
    <>
      {' '}
      {!onlyRows && (
        <>
          {' '}
          <div className="between">
            <h3 data-i18n="">最近订单</h3>
            {archiveLink(data, 'orders')}
          </div>
          <p data-i18n="">{balanceNote}</p>
        </>
      )}
      {data.orders.map(o =>
        row(
          <>
            {' '}
            <span data-i18n="">{captions[o.kind] || o.kind}</span>
            {' · '}
            <span translate="no">{product(data, o.plan)}</span>
            {' · '}
            {money(o.charged)}
          </>,
          [
            admin ? person(data, o.account) : null,
            when(o.created),
            o.grant
              ? size(o.grant.unit_bytes * o.grant.quantity) +
                ' · 加量截止 ' +
                when(o.grant.bonus?.expires || o.expires)
              : null,
            admin && o.grant?.note,
            o.term
              ? o.term.period_days + ' 天 × ' + o.term.quantity + ' · ' + money(o.term.unit_price) + ' / 期'
              : null,
            admin ? o.id.slice(0, 12) : o.id,
          ]
            .filter(Boolean)
            .join(' · '),
          badge(o.state),
        ),
      )}
      {!data.orders.length && empty(tr('暂无订单。'))}
    </>
  )
}
export function ledger(data, admin, onlyRows = false) {
  return (
    <>
      {' '}
      {!onlyRows && (
        <div className="between">
          <h3 data-i18n="">余额流水</h3>
          {archiveLink(data, 'ledger')}
        </div>
      )}
      {data.ledger.map(l =>
        row(
          <>
            {' '}
            <span data-i18n="">{words[l.kind] || l.kind}</span>
            {' · '}
            <span translate="no">{l.note}</span>
          </>,
          [admin ? person(data, l.account) : null, when(l.at), '余额 ' + money(l.balance)]
            .filter(Boolean)
            .join(' · '),
          <strong className={(l.delta > 0 ? 'ok' : '') ?? ''}>
            {l.delta > 0 ? '＋' : ''}
            {money(l.delta)}
          </strong>,
        ),
      )}
      {!data.ledger.length && empty(tr('暂无余额变动。'))}
    </>
  )
}
export function withdrawals(data, admin) {
  return (
    <>
      {' '}
      <h3 data-i18n="">提现记录</h3>
      {data.withdrawals.map(w =>
        row(
          <>
            {' '}
            {money(w.amount)}
            {'　'}
            {badge(w.state)}
          </>,
          [admin ? person(data, w.account) : null, when(w.created)].filter(Boolean).join(' · '),
          admin && w.state === 'pending' && (
            <>
              {' '}
              {button('biz-paid', '确认线下结算', 'done', 'small', w.id)}
              {button('biz-decline', '退回', 'back', 'small', w.id)}
            </>
          ),
        ),
      )}
      {!data.withdrawals.length && empty(tr('暂无提现。'))}
    </>
  )
}
export function tickets(data, admin) {
  if (!data.settings.tickets) return empty(tr('工单当前关闭。'))
  if (data.ticket_tools) return ticketDesk()
  return (
    <>
      {' '}
      <div className="between">
        <h3 data-i18n="">工单</h3>
        {!admin && button('biz-new-ticket', '提交工单', 'add', 'small primary')}
      </div>
      {data.tickets.map(t =>
        row(
          <>
            {' '}
            {t.subject}
            {'　'}
            {badge(t.state)}
          </>,
          [admin ? person(data, t.account) : null, when(t.updated)].filter(Boolean).join(' · '),
          button('biz-ticket', '查看', 'next', 'small', t.id),
        ),
      )}
      {!data.tickets.length && empty(tr('暂无工单。'))}
    </>
  )
}
export const ticketBody = (
  <label className="field">
    内容<textarea name="text" maxLength="4000" required rows="5"></textarea>
  </label>
)
export async function thread(t, admin, send) {
  const rows = await request((admin ? '/commerce' : '/portal') + '/ticket?id=' + encodeURIComponent(t.id))
  const active = t.state !== 'closed' && t.state !== 'resolved'
  open({
    title: t.subject,
    body: (
      <>
        {' '}
        <div className="biz-thread">
          {rows.map((r, index) => (
            <article key={index}>
              <small>
                {r.actor === 'admin' ? '管理员' : '用户'}
                {' · '}
                {when(r.at)}
              </small>
              <p>{r.body}</p>
            </article>
          ))}
        </div>
        {active && ticketBody}
      </>
    ),
    secondary: active && button('biz-close-ticket', '关闭工单', 'done', 'small', t.id),
    apply: '发送回复',
    confirm: active ? d => send({action: 'reply', id: t.id, text: d.get('text')}, '回复已发送') : null,
  })
}

const histories = new WeakMap()
async function archivePage(
  data,
  admin,
  type,
  pages = [''],
  account = admin ? '' : data.accounts[0].id,
  search,
) {
  const sheetTitle = type === 'orders' ? '历史订单' : '历史流水'
  const render = async () => {
    const box = document.getElementById('commerce-archive')
    if (!box) return
    const q = new URLSearchParams({type, account, before: pages.at(-1)})
    const result = await request((admin ? '/commerce' : '/portal') + '/history?' + q)
    if (!box.isConnected) return
    if (result.account !== account || (!admin && result.items.some(row => row.account !== account)))
      throw Object.assign(new Error(tr('登录状态已变更，请重新登录。')), {status: 401})
    const pageData = {...data, [type]: result.items, history_enabled: false}
    const controls = () => (
      <div className="between">
        {pages.length > 1 ? button('biz-history-page', '上一页', 'back', 'small', 'prev') : <span></span>}
        <span>{pages.length}</span>
        {result.next ? button('biz-history-page', '下一页', 'next', 'small', 'next') : <span></span>}
      </div>
    )
    if (search) search(box, pageData, controls())
    else
      mountRegion(
        box,
        <>
          {' '}
          {controls()}
          {type === 'orders' ? orderRows(pageData, admin) : ledger(pageData, admin)}
          {controls()}
        </>,
      )
    histories.set(box, dir =>
      archivePage(
        data,
        admin,
        type,
        dir === 'prev' ? pages.slice(0, -1) : [...pages, result.next],
        account,
        search,
      ),
    )
  }
  const options = admin ? [['', '全部账户'], ...data.accounts.map(a => [a.id, a.email])] : []
  open({
    title: sheetTitle,
    wide: true,
    apply: '筛选',
    body: (
      <>
        {' '}
        {admin && select('按账户查看', 'filter', options, account)}
        <section className="biz-section" id="commerce-archive">
          <p role="status" data-i18n="">
            正在读取记录…
          </p>
        </section>
      </>
    ),
    confirm: admin ? form => archivePage(data, true, type, [''], form.get('filter')) : null,
  })
  await render()
}
function archiveLink(data, type) {
  return (
    data.history_enabled &&
    button('biz-history', type === 'orders' ? '历史订单' : '历史流水', 'history', 'small', type)
  )
}

export function commonActions(get, send, admin, historySearch) {
  return {
    'biz-history': type =>
      archivePage(get(), admin, type, [''], admin ? '' : get().accounts[0].id, historySearch?.(type)),
    'biz-history-page': dir => histories.get(document.getElementById('commerce-archive'))?.(dir),
    'biz-copy': async (value, btn) => {
      try {
        await navigator.clipboard.writeText(value)
      } catch {
        if (btn && !btn.isConnected) return
        open({
          title: '请手动复制',
          body: (
            <textarea aria-labelledby="sheet-title" rows="3" readOnly spellCheck="false">
              {value}
            </textarea>
          ),
        })
        const field = document.querySelector('#sheet textarea')
        field.focus()
        field.select()
        return
      }
      if (!btn || btn.isConnected) notify(tr('已复制'))
    },
    ...ticketActions,
    'biz-ticket': id =>
      get().ticket_tools
        ? openTicket(id)
        : thread(
            get().tickets.find(t => t.id === id),
            admin,
            send,
          ),
    'biz-close-ticket': id =>
      ask('关闭工单', notice(<span data-i18n="">关闭后无法继续回复。</span>), '确认关闭', () =>
        send({action: 'close', id}, '工单已关闭'),
      ),
  }
}
