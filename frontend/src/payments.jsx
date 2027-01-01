import {mountRegion, attributeProps} from './react-root.js'
import {merchantActions, merchantCard, ruleFields, readRules} from './payments-merchants.js'
import {t as tr} from './i18n.js'
import {tariffEditor, readTariffs, paymentOperations} from './payments-operations.js'
import {$, title, input, button, check, notice, status} from './ui.js'
import {request} from './commerce-request.js'
import {open, close, notify} from './sheet.js'
import {orderRows, parseCents, titleFor, yuan} from './pay-common.js'

let orderId = '',
  pages = [''],
  reading = 0
const pagePath = () =>
  orderId
    ? '/payments?id=' + encodeURIComponent(orderId)
    : pages.at(-1)
      ? '/payments?before=' + encodeURIComponent(pages.at(-1))
      : '/payments'
function navigate(id = '', steps = ['']) {
  orderId = id
  pages = steps
  return mount()
}
function findOrder() {
  open({
    title: '按单号查找',
    apply: '查找支付单',
    body: (
      <>
        {' '}
        {input(
          '支付订单号',
          'lookup',
          orderId,
          {
            required: true,
            minLength: '12',
            maxLength: '96',
            pattern: '[A-Za-z0-9_\\-]{12,96}',
            spellCheck: 'false',
            autoComplete: 'off',
          },
          '填写完整的本地支付订单号。可从账单复制。',
        )}
      </>
    ),
    confirm: async values => {
      const id = values.get('lookup').trim()
      const data = await request('/payments?id=' + encodeURIComponent(id))
      if (!data.orders.some(o => o.id === id)) throw new Error(tr('未找到可查看的支付单。'))
      close()
      await navigate(id)
    },
  })
}
function view() {
  return (
    <>
      {' '}
      {title(
        '支付渠道',
        '管理余额充值和套餐在线直付。主管理员可在本机加密保存商户，或沿用主机文件。',
        button('payment-edit', '配置渠道', 'settings', 'primary'),
      )}
      <div className="pay-columns" id="payment-admin">
        <p data-i18n="">正在读取订单…</p>
      </div>
    </>
  )
}
async function mount() {
  const root = $('#payment-admin')
  if (!root) return
  const turn = ++reading
  const data = await request(pagePath())
  if (!root.isConnected || turn !== reading) return
  mountRegion(
    root,
    <>
      {' '}
      <section className="block surface">
        <div className="between">
          <h2 data-i18n="">收款配置</h2>
          {button('payment-merchant', '配置商户', 'key', 'small')}
        </div>
        <small>
          {'每户待付款 '}
          {data.rules?.pending_limit || '不限'}
          {' · 充值等待 '}
          {data.rules?.recharge_minutes || 30}
          {' 分钟'}
        </small>
        <p data-i18n="">
          单笔 ¥{yuan(data.min_cents)}
          {' – ¥'}
          {yuan(data.max_cents)}
        </p>
        <small data-i18n="">
          {'收款告警 · '}
          {data.alert_paid ? '开启' : '关闭'}
          {'　失败告警 · '}
          {data.alert_failed ? '开启' : '关闭'}
        </small>
        {data.invalid &&
          notice(<span data-i18n="">无法读取支付配置。请检查文件权限、商户字段、公钥和私钥。</span>, 'bad')}
        {data.unavailable?.map(k => (
          <div className="pay-row">
            <strong>
              {k}
              {' · 本机凭据无法解密'}
            </strong>
            {button('payment-forget', '移除面板凭据', 'close', 'small plain', k)}
          </div>
        ))}
        {data.channels.length
          ? data.channels.map((c, index) => (
              <div key={index} className="pay-row">
                <div className="between">
                  <strong>{titleFor(c)}</strong>
                  {c.enabled ? status('启用', 'ok') : status('关闭', 'muted')}
                </div>
                {c.network && (
                  <small>
                    {'GMPay · HMAC-SHA256 · callback_version=2 · '}
                    {c.inline ? '站内展示地址与数量' : '托管收银台'}
                  </small>
                )}
                <small>
                  {c.tariff?.currency || 'CNY'}
                  {' · '}
                  {c.tariff?.fee ? (
                    <>
                      {' '}
                      <span data-i18n="">手续费</span> {c.tariff.fee_bps / 100}% + ¥
                      {yuan(c.tariff.fixed_cents)}
                    </>
                  ) : (
                    <span data-i18n="">免手续费</span>
                  )}
                  {' · '}
                  <span data-i18n="">{c.tariff?.recovery ? '主动查单' : '签名回调'}</span>
                </small>
                <small data-i18n="">异步通知地址</small>
                <code>{c.hook}</code>
                {merchantCard(c)}
              </div>
            ))
          : notice(<span data-i18n="">尚未配置商户。请先配置商户并自检，再启用渠道。</span>)}
        <p data-i18n="">停止新订单后仍会核对已有订单的回调。测试渠道不会改变用户余额。</p>
        <a href="/pay" target="_blank" rel="noopener noreferrer">
          打开用户充值页
        </a>
      </section>
      <section className="block surface">
        <div className="between">
          <h2 data-i18n="">支付单记录</h2>
          {button('payment-refresh', '刷新', 'refresh', 'small')}
        </div>
        <div className="actions pay-history">
          {button('payment-find', '按单号查找', 'search', 'small')}
          {(orderId || pages.length > 1) && button('payment-latest', '最新订单', 'history', 'small')}
          {pages.length > 1 && button('payment-prev', '上一页', 'back', 'small')}
          {data.next && button('payment-next', '下一页', 'next', 'small', data.next)}
        </div>
        {!orderId && (
          <small>
            <span data-i18n="">页码</span> {pages.length}
            {' · '}
            <span data-i18n="">每页最多 100 笔。按单号可查归档记录。</span>
          </small>
        )}
        {orderId && <code translate="no">{orderId}</code>}
        {data.orders.some(
          o => !o.archived && o.status !== 'historical' && o.status !== 'creating' && (!o.live || !o.settled),
        ) && button('payment-archive-many', '预览所选订单归档', 'hide', 'small plain')}
        {(data.orders.some(o => !o.archived) || !data.orders.length) &&
          orderRows(
            data.orders.filter(o => !o.archived),
            true,
          )}
        {data.orders.some(o => o.archived) && (
          <details className="fold" {...attributeProps(orderId && {open: true})}>
            <summary data-i18n="">已归档的订单</summary>
            {orderRows(
              data.orders.filter(o => o.archived),
              true,
            )}
          </details>
        )}
      </section>
    </>,
  )
}
async function edit() {
  const data = await request('/payments')
  open({
    title: '配置支付渠道',
    apply: '保存设置',
    wide: true,
    body: (
      <>
        {' '}
        {notice(
          <span data-i18n="">
            启用正式渠道后用户可以发起真实付款。请先核对商户身份、币种和公网回调地址。
          </span>,
          'warn',
        )}
        {data.channels.some(c => c.network) &&
          notice(
            <span data-i18n="">
              启用 USDT 前，请确认网关支持签名回调中的 network 字段，并已开启严格到账核验。
            </span>,
            'warn',
          )}
        <div className="fields">
          {input('每笔最低金额（元）', 'minimum', yuan(data.min_cents), {
            required: true,
            inputMode: 'decimal',
          })}
          {input('每笔最高金额（元）', 'maximum', yuan(data.max_cents), {
            required: true,
            inputMode: 'decimal',
          })}
        </div>
        {ruleFields(data)}
        {data.channels.map((c, index) => (
          <React.Fragment key={index}>
            {' '}
            {check(
              titleFor(c),
              'enable_' + c.kind,
              c.enabled,
              c.live ? '真实收款，核实后入账' : '仅测试，不入账',
            )}
            {c.can_inline &&
              check(
                titleFor(c) + ' · 站内收银',
                'inline_' + c.kind,
                c.inline,
                '新订单仅展示商户核对过的地址和精确数量。停用后隐藏原站内报价。',
              )}
          </React.Fragment>
        ))}
        {check(
          '允许套餐在线直付',
          'direct',
          data.direct,
          '支付前预占库存、优惠及必要端口。测试支付不发放订阅。',
        )}
        {data.channels.map(tariffEditor)}
        <h3 data-i18n="">全局支付告警</h3>
        {check('收款告警', 'alert_paid', data.alert_paid, '正式订单入账后通知，每分钟最多 10 条。')}
        {check(
          '失败告警',
          'alert_failed',
          data.alert_failed,
          '建单、扣款确认或回调异常时通知，同渠道同类异常 5 分钟内合并。',
        )}
        <small data-i18n="">请先在通知设置中启用接收渠道。告警隐藏账户、金额和交易详情。</small>
        {!data.channels.length && <p data-i18n="">尚未加载商户文件，可先设置单笔金额范围。</p>}
      </>
    ),
    confirm: async form => {
      const enabled = data.channels.filter(c => form.has('enable_' + c.kind)).map(c => c.kind)
      const inline = enabled.filter(kind => form.has('inline_' + kind))
      await request('/payments/settings', {
        ...readRules(form),
        enabled,
        inline,
        revision: data.revision,
        direct: form.has('direct'),
        terms: readTariffs(data.channels, form),
        alert_paid: form.has('alert_paid'),
        alert_failed: form.has('alert_failed'),
        min_cents: parseCents(form.get('minimum')),
        max_cents: parseCents(form.get('maximum')),
      })
      close()
      notify(tr('支付设置已保存'))
      await mount()
    },
  })
}
export default {
  id: 'payments',
  label: '支付渠道',
  icon: 'card',
  group: '账户与计费',
  view,
  mount,
  actions: {
    'payment-edit': edit,
    'payment-find': findOrder,
    'payment-latest': () => navigate(),
    'payment-prev': () => navigate('', pages.slice(0, -1)),
    'payment-next': id => navigate('', [...pages, id]),
    ...paymentOperations(mount),
    ...merchantActions(mount),
  },
}
