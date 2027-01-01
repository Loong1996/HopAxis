import {mountRegion, textPart} from './react-root.js'
import {flushSync} from './react-dom.js'
import {listingCopy} from './commerce-description.js'
// The portal has a single customer snapshot. Only an explicit history request
// may read outside its recent window. No filters or endpoints go into storage.
import {$, button, icon, notice, status, size} from './ui.js'
import {
  contractSummary,
  money,
  when,
  row,
  empty,
  orderRows,
  ledger,
  captions,
  words,
  stateLabel,
  planDetails,
} from './commerce-view.js'
import {t} from './i18n.js'
import {selfProductSummary} from './self-product.js'
import {mountInsightsSummary} from './portal-insights.js'
import {useSiteTheme, defaultBinding} from './theme-runtime.js'

const day = 86400
const currentTime = () => Math.floor(Date.now() / 1000)
const label = value => <span data-i18n="">{value}</span>
const jump = (id, text, glyph = 'next') => button('portal-jump', text, glyph, 'small plain', id)
const browse = primary => button('browse', '查看可购套餐', 'package', primary ? 'primary' : 'plain')
export const pending = (data, plan) =>
  data.orders.some(
    o => (o.state === 'pending' || (plan && o.state === 'awaiting')) && (!plan || o.plan === plan),
  )
export const ticketsEnabled = data => data.settings.tickets && data.apps?.tickets !== false
const listed = (data, p) =>
  p?.enabled &&
  p.valid &&
  (p.purchase
    ? p.purchase.show && p.purchase.allowed
    : p.body.public || data.grants.some(g => g.account === data.accounts[0].id && g.plan === p.id))
export const canBuy = (data, p) =>
  !data.store_closed &&
  listed(data, p) &&
  (p.inventory?.remaining !== 0 ||
    data.subscriptions.some(
      s =>
        s.account === data.accounts[0].id &&
        s.plan === p.id &&
        (p.inventory.mode === 'subscription'
          ? s.expires > 0
          : p.inventory.mode === 'active' && s.expires > currentTime()),
    ))

// Reject mixed snapshots, including grants and history, before mounting a view.
export function sameCustomer(data, previous) {
  const account = data.accounts?.[0]
  if (!account || data.accounts.length !== 1 || (previous && previous.accounts[0].id !== account.id))
    return false
  return ['subscriptions', 'grants', 'orders', 'ledger', 'withdrawals', 'tickets'].every(key =>
    (data[key] || []).every(r => r.account === undefined || r.account === account.id),
  )
}

const normalize = value => String(value).normalize('NFKC').trim().toLowerCase()
const contains = (query, ...values) => !query || values.some(v => v != null && normalize(v).includes(query))
// Each mounted list owns its inputs and page. A heartbeat may update rows
// without replacing the focused input or interrupting IME composition.
// Only a single archive remembers filters when the user requests its next page.
function Collection({name, field, options, items, match, render, emptyText, limit = 20, saved, slot}) {
  const [search, setSearch] = React.useState(() => ({
    q: saved?.q || '',
    filter: saved?.filter || '',
    page: 0,
  }))
  const input = React.useRef(null)
  const select = React.useRef(null)
  const summary = React.useRef(null)
  const query = normalize(search.q)
  const matches = items.filter(item => match(item, query, search.filter))
  const count = Math.ceil(matches.length / limit)
  const page = Math.max(0, Math.min(search.page, count - 1))
  const hidden = !items.length && !query && !search.filter
  const change = React.useCallback(
    (q, filter) => {
      if (saved) Object.assign(saved, {q, filter})
      setSearch({q, filter, page: 0})
    },
    [saved],
  )

  React.useLayoutEffect(() => {
    if (page !== search.page) setSearch(last => ({...last, page}))
  }, [page, search.page])
  React.useLayoutEffect(() => {
    if (slot !== 'entries') return
    const node = select.current
    function soon() {
      // The shortcut originates outside this React list. Commit the filter
      // before a keyboard user can type in the adjacent search field.
      flushSync(() => change('', 'soon'))
      node.focus()
    }
    node.addEventListener('portal-soon', soon)
    return () => node.removeEventListener('portal-soon', soon)
  }, [slot, change])

  function clear() {
    change('', '')
    input.current.focus()
  }
  function move(to) {
    setSearch(last => ({...last, page: to}))
    summary.current.focus()
  }
  return (
    <div className="portal-list" data-page={page} data-theme-slot={slot}>
      <div className="portal-filters" role="search" aria-label={name} hidden={hidden}>
        <label className="field">
          <span>{name}</span>
          <input
            type="search"
            name="q"
            ref={input}
            maxLength={128}
            spellCheck={false}
            autoComplete="off"
            autoCapitalize="off"
            value={search.q}
            onChange={event => change(event.target.value, search.filter)}
          />
        </label>
        <label className="field">
          <span>{field}</span>
          <select
            name="filter"
            ref={select}
            value={search.filter}
            onChange={event => change(search.q, event.target.value)}
          >
            {Object.entries(options).map(([key, value]) => (
              <option key={key} value={key} data-i18n="">
                {value}
              </option>
            ))}
          </select>
        </label>
        <button className="btn small plain" data-do="portal-clear" type="button" onClick={clear}>
          {icon('close')}清除
        </button>
      </div>
      <div className="between portal-results" hidden={hidden}>
        <small role="status" aria-atomic="true" ref={summary} tabIndex={-1}>
          {label('匹配')} {matches.length} / {items.length}
        </small>
        <div className="actions">
          {count > 1 && (
            <>
              {page > 0 && (
                <button
                  type="button"
                  className="btn small"
                  data-do="portal-page"
                  data-id={page - 1}
                  onClick={() => move(page - 1)}
                >
                  {icon('back')}上一页
                </button>
              )}
              <small>
                {page + 1} / {count}
              </small>
              {page < count - 1 && (
                <button
                  type="button"
                  className="btn small"
                  data-do="portal-page"
                  data-id={page + 1}
                  onClick={() => move(page + 1)}
                >
                  {icon('next')}下一页
                </button>
              )}
            </>
          )}
        </div>
      </div>
      <div className="portal-rows">
        {matches.length
          ? render(matches.slice(page * limit, (page + 1) * limit))
          : empty(hidden ? emptyText : '没有匹配的记录。请修改关键词或清除筛选。')}
      </div>
    </div>
  )
}

const support = data => (!data.support && ticketsEnabled(data) ? jump('tickets', '工单', 'bell') : '')
function firstSteps(data) {
  const waiting = pending(data)
  const offers = data.plans.some(p => canBuy(data, p))
  const message = data.store_closed
    ? '商店暂时关闭，已购权益仍可在我的入口查看。'
    : data.plans.some(p => listed(data, p))
      ? '当前可选套餐已售罄。'
      : '没有可购买的套餐，请联系管理员。'
  const failed = data.orders[0]?.state === 'failed'
  return (
    <div className="portal-guide portal-empty">
      {icon('routes')}
      <h3 data-i18n="">暂无订阅。</h3>
      {waiting ? (
        <>
          {' '}
          <p data-i18n="">开通后，入口会显示在这里。</p>
          {jump('billing', '订单与余额', 'card')}
        </>
      ) : (
        <>
          {' '}
          {failed &&
            notice(
              <>
                {' '}
                {label('订单已回退，请核对余额。')} {jump('billing', '订单与余额', 'card')}
              </>,
              'warn',
            )}
          {offers ? (
            <>
              {' '}
              <ol>
                <li data-i18n="">选择套餐，核对期限、速率和每个入口的额度。</li>
                <li data-i18n="">核对账户和价格，用余额确认购买。余额不足时可先兑换充值码。</li>
                <li data-i18n="">订单完成后，复制入口到客户端，从获准的网络连接。</li>
              </ol>
              {browse(true)}
            </>
          ) : (
            <>
              {' '}
              <p data-i18n="">{message}</p>
              {support(data)}
            </>
          )}
        </>
      )}
      <div className="actions">
        {jump('selfservice', '自助转发', 'route')}
        {jump('metered', '按量账单', 'card')}
      </div>
    </div>
  )
}

function usage(s) {
  return (
    <>
      {' '}
      <span className="portal-traffic">
        {icon('up')}
        {label('上传')} {size(s.upload)}
      </span>
      <span className="portal-traffic">
        {icon('down')}
        {label('下载')} {size(s.download)}
      </span>
    </>
  )
}
function overview(items) {
  const active = items.filter(s => s.active)
  const entries = active.reduce((n, s) => n + s.entries.length, 0)
  const soon = active.filter(s => s.soon).length
  const reported = active.filter(s => s.upload != null && s.download != null)
  const totals = reported.reduce(
    (sum, s) => ({upload: sum.upload + s.upload, download: sum.download + s.download}),
    {
      upload: 0,
      download: 0,
    },
  )
  const next = active[0]
  return (
    <div className="portal-overview">
      <div>
        <small data-i18n="">有效订阅</small>
        <strong>
          {active.length}
          {' / '}
          {items.length}
        </strong>
        <small>
          {label('已分配入口')} {entries}
        </small>
      </div>
      <div>
        <small data-i18n="">最近到期</small>
        {next ? (
          <>
            {' '}
            <strong className={(soon ? 'warn' : '') ?? ''}>{remaining(next)}</strong>
            {soon ? (
              button(
                'portal-soon',
                <span>
                  {label('7 天内到期')} <bdi>({soon})</bdi>
                </span>,
                'next',
                'small plain',
              )
            ) : (
              <small>{planName(next)}</small>
            )}
          </>
        ) : (
          <>
            {' '}
            <strong>—</strong>
            {jump('plans', '选购套餐', 'package')}
          </>
        )}
      </div>
      <div>
        <small data-i18n="">本月已报用量 · 有效订阅</small>
        <strong>{reported.length ? size(totals.upload + totals.download) : '—'}</strong>
        {reported.length ? <small>{usage(totals)}</small> : <small data-i18n="">暂无用量数据</small>}
      </div>
    </div>
  )
}
function remaining(s) {
  if (s.expires === 253402300799) return label('永久有效')
  return s.seconds < day ? (
    label('不足 1 天')
  ) : (
    <>
      {' '}
      {Math.floor(s.seconds / day)} {label('天')}
    </>
  )
}
const planName = s => (s.name ? <span translate="no">{s.name}</span> : label('历史套餐'))
function entry(s, index) {
  const state = !s.expires
    ? status('已停用', 'muted')
    : !s.active
      ? status('已到期', 'warn')
      : status('有效', 'ok')
  return (
    <article
      className="biz-row portal-subscription"
      key={s.id || s.plan + ':' + index}
      data-expires={s.expires ?? ''}
    >
      <div className="between">
        <div className="inline">
          <strong id={'portal-name-' + textPart(index)}>{planName(s)}</strong> {state}
          {s.waiting && status('处理中', 'warn')}
        </div>
        {s.waiting ? (
          jump('billing', '订单与余额', 'card')
        ) : s.offer ? (
          button('buy', s.expires ? '续费' : '购买', 'add', 'small', s.plan)
        ) : (
          <small data-i18n="">暂不可购买</small>
        )}
      </div>
      {contractSummary(s)}
      <p>
        {s.expires === 253402300799 ? (
          label('永久有效')
        ) : s.expires ? (
          <>
            {' '}
            {when(s.expires)} {label('到期')}
            {s.active && (
              <>
                {' '}
                {' · '}
                <span className={(s.soon ? 'warn' : '') ?? ''}>
                  {label('剩余')} {remaining(s)}
                </span>
              </>
            )}
          </>
        ) : (
          label('已停止提供此入口')
        )}
      </p>
      {s.entries.length > 0 && (
        <div className="biz-entries" role="group" aria-labelledby={'portal-name-' + textPart(index)}>
          {s.entries.map((ep, n) => (
            <code key={ep + n}>
              <bdi translate="no" id={'endpoint-' + textPart(index) + '-' + textPart(n)}>
                {ep}
              </bdi>
              <button
                type="button"
                className="btn small plain"
                data-do="biz-copy"
                data-id={ep ?? ''}
                aria-describedby={'endpoint-' + textPart(index) + '-' + textPart(n)}
              >
                {icon('copy')}复制
              </button>
            </code>
          ))}
          {s.entries.length > 1 && button('biz-copy', '复制全部入口', 'copy', 'small', s.entries.join('\n'))}
        </div>
      )}
      {s.active && s.selfservice && jump('selfservice', '管理自助转发权益', 'route')}
      {s.active && !s.selfservice && !s.entries.length && (
        <p className="warn" data-i18n="">
          入口当前不可用，请联系管理员。
        </p>
      )}
      {s.active && s.upload != null && (
        <small>
          {label('当月已报入口用量')}
          {'　'}
          {usage(s)}
        </small>
      )}
    </article>
  )
}
function InsightSlot({data}) {
  const slot = React.useRef(null)
  const enabled = data.insights_enabled === true && !data.support
  React.useEffect(() => {
    if (enabled) mountInsightsSummary(data, slot.current)
  }, [data, enabled])
  // Revoke the old host synchronously. A late request must not unhide an
  // earlier account's chart after visibility or support permissions change.
  return (
    <div
      key={enabled ? 'live' : 'off'}
      ref={slot}
      className="portal-insight-slot"
      hidden
      data-theme-slot="summary"
    />
  )
}

function Subscriptions({data}) {
  const theme = useSiteTheme()
  if (!data.subscriptions.length)
    return (
      <div id="portal-home">
        <div className="portal-start">{firstSteps(data)}</div>
        <InsightSlot data={data} />
      </div>
    )
  const now = currentTime()
  const offers = new Map(data.plans.map(p => [p.id, p]))
  const items = data.subscriptions
    .map(s => {
      const p = offers.get(s.plan),
        seconds = s.expires - now,
        active = seconds > 0
      return {
        ...s,
        active,
        seconds,
        soon: active && seconds <= 7 * day,
        name: p?.body.name,
        entries: active ? s.endpoints || [] : [],
        waiting: pending(data, s.plan),
        offer: canBuy(data, p),
      }
    })
    .sort(
      (a, b) =>
        Number(b.active) - Number(a.active) || (a.active ? a.expires - b.expires : b.expires - a.expires),
    )
  const states = {
    '': '全部',
    active: '有效',
    soon: '7 天内到期',
    expired: '已到期',
    stopped: '已停用',
    missing: '无可用入口',
    waiting: '处理中',
  }
  const list = {
    name: '搜索套餐或入口',
    field: '订阅状态',
    options: states,
    items,
    match: (s, q, k) =>
      contains(q, s.name || t('历史套餐'), ...s.entries) &&
      (!k ||
        {
          active: s.active,
          soon: s.soon,
          expired: s.expires && !s.active,
          stopped: !s.expires,
          missing: s.active && !s.selfservice && !s.entries.length,
          waiting: s.waiting,
        }[k]),
    render: list => list.map(entry),
  }
  const sections = {
    summary: (
      <React.Fragment key="summary">
        <div className="portal-summary" data-theme-slot="summary">
          {overview(items)}
        </div>
        <InsightSlot data={data} />
      </React.Fragment>
    ),
    entries: (
      <React.Fragment key="entries">
        <div className="between" data-theme-slot="entries">
          <h3 data-i18n="">我的入口</h3>
          <div className="actions">
            {jump('renewals', '续费与加量', 'refresh')}
            {jump('account-limits', '共享额度', 'gauge')}
          </div>
        </div>
        <Collection {...list} slot="entries" />
      </React.Fragment>
    ),
    help: (
      <React.Fragment key="help">
        <small data-theme-slot="help" data-i18n="">
          用量按 UTC 自然月汇总已上报数据，可能有缺口。各入口额度独立计算。
        </small>
        <small data-theme-slot="help" data-i18n="">
          请从获准的网络连接。登录用户中心不会改变入口的访问权限。
        </small>
        <div
          className="actions"
          data-theme-slot="help"
          data-subscription-shop=""
          hidden={!data.plans.some(p => canBuy(data, p))}
        >
          {browse(false)}
        </div>
      </React.Fragment>
    ),
  }
  const order = theme?.design?.portal_sections || defaultBinding('portal_sections')
  return <div id="portal-home">{order.map(id => sections[id])}</div>
}

function Plans({data}) {
  const renewable = new Set(data.subscriptions.filter(s => s.expires > 0).map(s => s.plan))
  const items = data.plans
    .filter(p => listed(data, p))
    .map(p => ({...p, renew: renewable.has(p.id), waiting: pending(data, p.id), available: canBuy(data, p)}))
  const list = {
    name: '搜索套餐',
    field: '购买方式',
    options: {'': '全部', new: '新购', renew: '续费', private: '专属授权'},
    items,
    emptyText: data.store_closed
      ? '商店暂时关闭，已购权益仍可在我的入口查看。'
      : '没有可购买的套餐，请联系管理员。',
    match: (p, q, k) =>
      contains(q, p.body.name) && (!k || {new: !p.renew, renew: p.renew, private: !p.body.public}[k]),
    render: list =>
      list.map(({body: p, id, renew, waiting, available, inventory, selfservice, description}) => (
        <div className="plan-listing" key={id}>
          {row(
            <span translate="no">{p.name}</span>,
            <>
              {' '}
              {planDetails({...p, selfservice}, inventory)}
              {selfProductSummary({selfservice})}
              {!p.public && (
                <>
                  {' '}
                  <br />
                  {label('专属授权')}
                </>
              )}
            </>,
            waiting
              ? status('处理中', 'warn')
              : data.support
                ? status('只读诊断', 'muted')
                : available
                  ? button('buy', renew ? '续费' : '购买', 'add', 'small primary', id)
                  : status('已售罄', 'muted'),
          )}
          {listingCopy(description)}
        </div>
      )),
  }
  return (
    <div id="portal-plans">
      {notice(label('固定订阅独立分配入口，自助权益由客户创建规则。续费不重置已用流量。'))}
      <Collection {...list} />
      <div className="portal-help">
        {items.length ? jump('billing', '订单与余额', 'card') : support(data)}
      </div>
    </div>
  )
}

function RecordList({data, type, history, saved}) {
  const orders = type === 'orders',
    items = data[type] || []
  const options = orders
    ? {
        '': '全部',
        pending: '处理中',
        awaiting: '待付款',
        cancelled: '已取消',
        completed: '已完成',
        failed: '已回退',
      }
    : {'': '全部', in: '入账', out: '支出'}
  const names = new Map(data.plans.map(p => [p.id, p.body.name]))
  const matches = (q, key) => contains(q, key, t(key))
  const list = {
    name: orders ? '搜索订单号、套餐或金额' : '搜索流水备注、类型或金额',
    field: orders ? '订单状态' : '收支方向',
    options,
    items,
    limit: history ? 50 : 20,
    emptyText: orders ? '暂无订单。' : '暂无余额变动。',
    match: (r, q, k) =>
      orders
        ? (!k || k === r.state) &&
          (contains(q, r.id, names.get(r.plan) || t('历史套餐'), money(r.charged), when(r.created)) ||
            matches(q, captions[r.kind] || r.kind) ||
            matches(q, stateLabel[r.state] || r.state))
        : (!k || (k === 'in' ? r.delta > 0 : r.delta < 0)) &&
          (contains(q, r.note, money(r.delta), when(r.at)) || matches(q, words[r.kind] || r.kind)),
    render: list =>
      orders ? orderRows({...data, orders: list}, false, true) : ledger({...data, ledger: list}, false, true),
  }
  return <Collection {...list} saved={saved} />
}
export function historySearch(type) {
  const saved = {}
  return (box, data, controls) =>
    mountRegion(
      box,
      <>
        <small data-i18n="">筛选仅限本页，翻页保留条件。</small>
        {controls}
        <RecordList data={data} type={type} history saved={saved} />
        {controls}
      </>,
    )
}
const records = (data, type, title, link) => (
  <section data-records={type}>
    <div className="between">
      <h3 data-i18n="">{title}</h3>
      {data.history_enabled && button('biz-history', link, 'history', 'small', type)}
    </div>
    <RecordList data={data} type={type} />
  </section>
)

export const homeSections = [
  {id: 'subs', label: '我的订阅', view: data => <Subscriptions data={data} />},
  {id: 'plans', label: '选购套餐', view: data => <Plans data={data} />},
]
export const billingSection = {
  id: 'billing',
  label: '订单与余额',
  view: data => (
    <div id="portal-billing">
      {data.direct && (
        <a className="btn small" href="/pay">
          查看在线付款与发放
        </a>
      )}
      <div className="between">
        {jump('subs', '我的订阅', 'routes')}
        {button('portal-ledger', '余额流水', 'down', 'small plain')}
      </div>
      <p data-i18n="">金额按人民币结算。仅下发成功的订单发放权益，失败后回退并返还余额。</p>
      <small data-i18n="">订单与流水各显示最近 200 条，更早的记录可在历史中翻页查询。</small>
      {records(data, 'orders', '最近订单', '历史订单')}
      {records(data, 'ledger', '余额流水', '历史流水')}
    </div>
  ),
}

export const homeActions = {
  'portal-soon': () => $('#portal-home [name=filter]')?.dispatchEvent(new Event('portal-soon')),
  'portal-ledger': () => {
    const section = $('[data-records=ledger]')
    section.tabIndex = -1
    section.focus()
    section.scrollIntoView({block: 'start'})
  },
}
