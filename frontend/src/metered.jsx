import {mountRegion} from './react-root.js'
import {approval, approved} from './maintenance-actions.js'
import {t} from './console-preferences.js'
import {available, reserveField, reservePolicy} from './meter-credit.js'
import {productFields, readProduct, productSummary} from './account-product.js'
import {$, check, input, select, button, title, notice, makeID, details, size} from './ui.js'
import {request, find, ui} from './state.js'
import {open, close, notify, ask} from './sheet.js'
import {tariff, rateFields, readRate} from './metered-rate.js'
import {meteredRows} from './metered-portal.js'
import {money} from './commerce-view.js'

let snapshot
const limit = value => (value < 0 ? '不限' : value)
function stockRows(resources) {
  if (!resources?.length) return ''
  return (
    <>
      {' '}
      <h2 data-i18n="">按量资源库存</h2>
      {notice('每个计量模板按账户占用名额。暂停或终止授权仍占用库存，删除该账户最后一条线路后释放。')}
      {resources.map((r, index) => (
        <article key={index} className="record">
          <div className="between">
            <strong translate="no">{r.name || r.template}</strong>
            <div className="actions">
              {r.stock > 0 &&
                r.stock < 12000 &&
                button('metered-restock', '补货', 'add', 'small', r.template)}
              {button('metered-inventory', '库存与限速', 'settings', 'small', r.template)}
            </div>
          </div>
          <p>
            <code>{r.template}</code>
            {' · '}
            <span data-i18n="">库存上限</span> {r.stock || '不限'}
            {' · '}
            <span data-i18n="">已占用</span> {r.used}
            {' · '}
            <span data-i18n="">预占</span> {r.reserved}
            {' · '}
            <span data-i18n="">剩余名额</span> {limit(r.remaining)}
          </p>
          <p>
            <span data-i18n="">持有规则总数</span> {r.rules}
            {' · '}
            <span data-i18n="">单用户规则上限</span> {r.rule_limit || '不限'}
            {' · '}
            {r.double_total ? '双向合计 ×2' : '双向合计'}
            {productSummary(r.product_rate, false)}
          </p>
        </article>
      ))}
    </>
  )
}
function stockForm(template, add) {
  const r = snapshot.resources.find(item => item.template === template)
  const cmd = {
    action: add ? 'restock' : 'inventory',
    template,
    key: makeID('stock'),
    revision: snapshot.revision,
    stock_version: r.stock_version,
  }
  const attrs = {type: 'number', min: '0', max: '12000', step: '1', required: true}
  open({
    title: add ? '按量资源补货' : '库存设置',
    apply: '核对变更',
    body: (
      <>
        {' '}
        <h3 translate="no">{r.name || r.template}</h3>
        {details([
          ['线路模板', template],
          ['已占用', r.used],
          ['预占', r.reserved],
        ])}
        {add ? (
          input('新增账户名额', 'amount', 1, {
            type: 'number',
            min: '1',
            max: 12000 - r.stock,
            step: '1',
            required: true,
          })
        ) : (
          <>
            {' '}
            {input('库存上限', 'stock', r.stock, attrs)}
            {input('单用户规则上限', 'rule_limit', r.rule_limit, attrs)}
            {check('双向合计 ×2（另乘流量倍率）', 'double_total', r.double_total)}
            {productFields(r.product_rate)}
            {notice('分配方式只作用于本条授权的动态限速，默认每入口。已有授权保留原计价及限速。')}
            {notice('0 表示不限。上限不能低于当前占用和预占，修改不会终止已有授权。')}
          </>
        )}
      </>
    ),
    confirm: d => {
      const changes = add
        ? {amount: +d.get('amount')}
        : {stock: +d.get('stock'), rule_limit: +d.get('rule_limit')}
      if (!add) {
        changes.double_total = d.has('double_total')
        changes.product_rate = d.has('product_dynamic') ? readProduct(d) : {}
      }
      const next = add ? r.stock + changes.amount : changes.stock
      ask(
        '确认库存变更',
        <>
          {' '}
          {details([
            ['线路模板', template],
            ['库存上限', (r.stock || '不限') + ' → ' + (next || '不限')],
            ['单用户规则上限', (add ? r.rule_limit : changes.rule_limit) || '不限'],
          ])}
          {!add && (
            <p>
              {changes.double_total ? '双向合计 ×2' : '双向合计'}
              {productSummary(changes.product_rate, false)}
            </p>
          )}
        </>,
        '确认变更',
        () => send({...cmd, ...changes}),
        false,
      )
    },
  })
}

function view() {
  return (
    <>
      {' '}
      {title(
        '按流量计费',
        '为独立线路指定付费账户。每天按 UTC 汇总入口流量，约每 30 秒结算差额。',
        button('metered-grant', '新增授权', 'add', 'primary'),
      )}
      <section className="surface block">
        <div className="between">
          <h2>计费授权</h2>
          <div className="actions">
            {button('metered-reload', '刷新', 'refresh', 'small')}
            {button('metered-reconcile', '立即结算', 'card', 'small')}
          </div>
        </div>
        <div id="metered-admin">正在读取授权…</div>
      </section>
      <section className="surface block" id="metered-inventory" hidden></section>
    </>
  )
}
function reviewFields(item) {
  const person = snapshot.accounts.find(a => a.id === item.account)?.email || item.account
  return details([
    [t('账户'), person],
    [t('授权号'), <code>{item.id}</code>],
    [t('预留余额'), money(item.held_cents)],
    [t('预留上限记录'), size(item.recorded)],
    [t('已核实计费字节'), size(item.metered)],
  ])
}
function reviewList(data) {
  if (!data.credit_reviews?.length) return ''
  return (
    <section>
      <h3>{t('按量预留复核')}</h3>
      {notice(t('已归还的离线额度记录与计费用量存在差异。请先确认所有节点补报完毕。'), 'warn')}
      {data.credit_reviews.map((item, index) => (
        <article key={index} className="record">
          <div className="between">
            <strong data-i18n-skip="">{item.name}</strong>
            {button('meter-credit-review', t('核对并解冻'), 'lock', 'small', item.id)}
          </div>
          {reviewFields(item)}
        </article>
      ))}
    </section>
  )
}
function reviewCredit(id) {
  const item = snapshot?.credit_reviews?.find(v => v.id === id)
  if (!item) return
  open({
    title: t('按量预留复核'),
    apply: t('放弃补扣并解冻'),
    body: (
      <>
        {' '}
        {reviewFields(item)}
        {notice(
          t('本操作不产生扣款。解冻后永久放弃此授权尚未入账的用量及后续迟报扣款，已结算账单不变。'),
          'warn',
        )}
        {approval(t('已核对差异，同意放弃未入账用量并解冻余额'))}
      </>
    ),
    confirm: async (d, form) => {
      await approved('/metered/release', {id, proof: item.proof}, d, form)
      close()
      notify(t('预留余额已解冻。'))
      await mount()
    },
  })
}
async function mount() {
  const box = $('#metered-admin')
  if (!box) return
  const data = await request('/metered')
  if (!box.isConnected) return
  snapshot = data
  mountRegion(
    box,
    <>
      {' '}
      {reviewList(data)}
      {meteredRows(data, true)}
    </>,
  )
  const stocks = $('#metered-inventory')
  stocks.hidden = !data.resources?.length
  mountRegion(stocks, stockRows(data.resources))
}
async function send(payload) {
  await request('/metered', payload)
  close()
  notify(
    ['inventory', 'restock'].includes(payload.action)
      ? '库存已更新'
      : payload.action === 'reconcile'
        ? '已核对账单和下发状态'
        : '已受理，请刷新查看节点确认结果',
  )
  await mount()
}
async function grant() {
  const data = await request('/metered')
  if (data.metered_closed) throw new Error('按量计费已关闭。')
  const accounts = data.accounts.filter(a => Number(a.enabled) && available(a) > 0)
  if (!accounts.length || !data.services.length)
    throw new Error('请先准备有余额的启用账户和无归属、无有效期、已开启入口计量的普通线路。')
  const key = makeID('mg')
  const opts = {required: true}
  open({
    title: '新增按量授权',
    apply: '核对授权',
    body: (
      <>
        {' '}
        {select(
          '付费账户',
          'account',
          [['', '请选择账户'], ...accounts.map(a => [a.id, a.email + ' · ' + money(available(a))])],
          '',
          opts,
        )}
        {select(
          '独立线路',
          'service',
          [
            ['', '请选择线路'],
            ...data.services.map(s => [
              s.id,
              (s.name || s.id) + ' · ' + s.id + (s.disabled ? '（将启用）' : ''),
            ]),
          ],
          '',
          opts,
        )}
        <div className="fields">
          {rateFields()}
          {input('流量倍率', 'factor', 1, {
            type: 'number',
            min: '0.001',
            max: '100',
            step: '0.001',
            required: true,
          })}
        </div>
        {reserveField()}
        {notice(
          '授权会重新分配监听身份并启用线路，自动端口可能变化。请先确认该线路仅供选定用户使用。单价和倍率在授权期间固定。',
          'warn',
        )}
      </>
    ),
    confirm: d => {
      const account = d.get('account'),
        service = d.get('service')
      const rate = readRate(d, Math.round(+d.get('factor') * 1000))
      const email = accounts.find(a => a.id === account).email
      const reserve = Number(d.get('offline_reserve_cents'))
      const template = data.services.find(s => s.id === service).template_id
      const resource = data.resources?.find(r => r.template === template)
      const rules =
        data.items.find(g => g.account === account && g.template === template)?.inventory?.rules || 0
      if (resource?.remaining === 0 && !rules) throw new Error('按量资源库存不足，无法分配给新账户')
      if (resource?.rule_limit && rules >= resource.rule_limit)
        throw new Error('该账户已达到此按量资源的规则上限')
      ask(
        '确认计费授权',
        <>
          {' '}
          {notice(email + ' 将为线路 ' + service + ' 支付 ' + tariff(rate) + ' 倍，余额不足自动停服。')}
          {reservePolicy(reserve)}
          {resource && (
            <p>
              {resource.double_total ? '双向合计 ×2' : '双向合计'}
              {productSummary(resource.product_rate, false)}
            </p>
          )}
          {resource &&
            details([
              ['线路模板', template],
              ['剩余名额', limit(resource.remaining)],
              ['新增账户名额占用', rules ? 0 : 1],
              ['授权后规则数', rules + 1],
              ['单用户规则上限', resource.rule_limit || '不限'],
            ])}
        </>,
        '授权并启用',
        () =>
          send({
            action: 'grant',
            key,
            revision: data.revision,
            account,
            service,
            rate,
            offline_reserve_cents: reserve || undefined,
            stock_version: resource?.stock_version,
          }),
        false,
      )
    },
  })
}
const actions = {
  'meter-credit-review': reviewCredit,
  'metered-grant': grant,
  'metered-inventory': id => stockForm(id, false),
  'metered-restock': id => stockForm(id, true),
  'metered-delete': async id => {
    const {remove} = await import('./changes.js')
    const item = snapshot.items.find(g => g.id === id)
    const svc = item && find('services', item.service)
    if (
      !item?.end ||
      !svc?.disabled ||
      svc.owner !== 'metered-' + id ||
      ui.state.revision !== snapshot.revision
    )
      throw new Error('线路已变化，请刷新页面后重新确认。')
    return remove('services', item.service)
  },
  'metered-reload': mount,
  'metered-reconcile': () =>
    ask(
      '立即结算',
      notice('核对全部授权，扣取已报流量差额并尝试停服或恢复。'),
      '确认结算',
      () => send({action: 'reconcile'}),
      false,
    ),
  'metered-stop': id =>
    ask(
      '终止按量授权',
      notice('线路将在节点确认后停用。已使用的流量仍需结算，充值后不再自动恢复。', 'warn'),
      '确认终止',
      () => send({action: 'stop', id}),
    ),
}
export default {id: 'metered', label: '按流量计费', group: '账户与计费', icon: 'gauge', view, mount, actions}
