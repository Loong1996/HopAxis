import {attributeProps, textPart} from './react-root.js'
import {t as tr} from './i18n.js'
import './commerce-next-en.js'
import {status, stamp, button} from './ui.js'

export const channels = {
  stripe: 'Stripe Checkout',
  alipay: '支付宝',
  wechat: '微信支付',
  epay: '易支付',
  paypal: 'PayPal',
}
const networks = {
  tron: 'TRON (TRC20)',
  ethereum: 'Ethereum (ERC20)',
  binance: 'BNB Smart Chain (BEP20)',
  polygon: 'Polygon PoS',
  solana: 'Solana',
  aptos: 'Aptos',
  plasma: 'Plasma',
}
const inlineWarning = '请按上方网络和精确数量支付 USDT。粘贴后逐位核对地址，勿重复支付。到账以渠道确认为准。'
export const networkWarning = '请核对 USDT 网络和精确数量。请勿在收银台换链或换币，否则无法自动入账。'
const states = {
  creating: ['正在创建', 'muted'],
  pending: ['待确认', 'warn'],
  sandbox: ['测试完成，未入账', 'muted'],
  paid: ['已入账', 'ok'],
  error: ['创建失败', 'bad'],
  expired: ['已过期', 'muted'],
  cancelled: ['已取消', 'muted'],
  historical: ['导入待复核', 'muted'],
}
export const yuan = cents => (cents / 100).toFixed(2)
// The label observer needs the source text to switch languages in place.
// Rebuilding this select would discard the customer's unsubmitted form.
export const titleFor = item =>
  (item.network
    ? 'USDT · ' + networks[item.network]
    : item.kind === 'epay' && item.button
      ? channels[item.button] + ' · 易支付'
      : channels[item.kind || item.provider] || '支付渠道') + (item.live ? '' : ' · 测试')
export function parseCents(value) {
  const match = /^([0-9]{1,7})(?:\.([0-9]{1,2}))?$/.exec(String(value).trim())
  if (!match) throw new Error(tr('金额须为正数，最多保留两位小数。'))
  return Number(match[1]) * 100 + Number((match[2] || '').padEnd(2, '0'))
}
function expired(row, now) {
  return (
    now !== undefined &&
    row.status === 'pending' &&
    (row.expires > 0 || !!row.usdt) &&
    !(row.expires * 1000 > now)
  )
}
export function orderRows(orders, admin = false, customer = {}) {
  return orders.length ? (
    <div className="pay-orders">
      {orders.map(row => (
        <article
          key={row.id}
          className={customer.chosen === row.id ? 'pay-row chosen' : 'pay-row'}
          id={'order-' + textPart(row.id)}
        >
          <div className="between">
            <strong>
              {row.plan_name ? (
                <span translate="no">{row.plan_name}</span>
              ) : (
                <span data-i18n="">余额充值</span>
              )}
              {' · '}
              <span data-i18n="">{titleFor(row)}</span>
            </strong>
            {row.status === 'paid' && row.subscription
              ? status('已收款', 'ok')
              : status(...(states[row.status] || ['请核对', 'warn']))}
          </div>
          <small>
            {stamp(row.created * 1000)}
            {' · '}
            <span data-i18n="">订单号</span> {row.id}
          </small>
          {row.price ? priceSummary(row.price) : <strong>¥{yuan(row.cents)}</strong>}
          {row.subscription && (
            <small>
              <span data-i18n="">业务订单</span> {row.subscription}
            </small>
          )}
          {row.delivery && <small data-i18n="">{deliveries[row.delivery] || row.delivery}</small>}
          {row.failure && (
            <small data-i18n="" className="warn">
              {row.failure}
            </small>
          )}
          {row.close_at != null && row.status === 'pending' && (
            <small>
              {row.close_at
                ? '本地付款截止 ' + stamp(row.close_at * 1000)
                : '本地不自动关单，未支付时请主动取消。'}
            </small>
          )}
          {!admin && row.can_query && (
            <button type="button" className="btn small" data-inquire={row.id ?? ''}>
              向商户查单
            </button>
          )}
          {!admin && row.status === 'pending' && row.revision != null && (
            <button type="button" className="btn small plain" data-cancel={row.id ?? ''}>
              取消本地订单
            </button>
          )}
          {admin && adminOrderActions(row)}
          {admin && (
            <small>
              <span data-i18n="">用户</span> {row.account}
              {row.transaction && (
                <>
                  {' '}
                  <span data-i18n="">· 渠道流水</span> {row.transaction}
                </>
              )}
            </small>
          )}
          {row.settled > 0 && (
            <small>
              <span data-i18n="">渠道确认时间</span> {stamp(row.settled * 1000)}
            </small>
          )}
          {!admin && expired(row, customer.now) && (
            <small data-i18n="">收银台入口已关闭，如已支付请联系管理员核对。</small>
          )}
          {!admin &&
            !expired(row, customer.now) &&
            row.status === 'pending' &&
            row.usdt &&
            (row.url || row.address) && (
              <div data-quote-until={row.expires ?? ''}>
                <strong>
                  {row.usdt}
                  {' USDT'}
                </strong>
                {' · '}
                <small data-i18n="">入口有效至</small> {stamp(row.expires * 1000)}
                {row.address && (
                  <>
                    {' '}
                    {row.qr && (
                      <details>
                        <summary>收款地址二维码</summary>
                        <img
                          src={'/api/v2/pay/orders/' + textPart(row.id) + '/qr'}
                          width="256"
                          height="256"
                          alt="本订单 USDT 收款地址"
                        />
                        <small>二维码仅含地址。请按本单网络填写精确数量。</small>
                      </details>
                    )}
                    <p data-i18n="">
                      收款地址
                      <br />
                      <code dir="ltr" translate="no">
                        {row.address}
                      </code>
                    </p>
                    <div className="inline">
                      <button type="button" className="btn small" data-copy-quote="address" data-i18n="">
                        复制地址
                      </button>
                      <button type="button" className="btn small" data-copy-quote="usdt" data-i18n="">
                        复制数量
                      </button>
                      <small role="status" aria-live="polite">
                        {customer.copied?.id === row.id ? customer.copied.text : null}
                      </small>
                    </div>
                  </>
                )}
                <p data-i18n="">{row.address ? inlineWarning : networkWarning}</p>
              </div>
            )}
          {!admin && !expired(row, customer.now) && row.status === 'pending' && !row.address && (
            <div
              className="inline"
              {...attributeProps(!row.usdt && row.expires > 0 && {'data-quote-until': row.expires ?? ''})}
            >
              {!row.usdt && row.expires > 0 && (
                <small>
                  {'入口有效至 '}
                  {stamp(row.expires * 1000)}
                </small>
              )}
              {row.url && row.url.startsWith('https://') && (
                <a className="btn small" rel="noopener noreferrer" target="_blank" href={row.url}>
                  前往收银台
                </a>
              )}
              {row.qr && (
                <details>
                  <summary data-i18n="">扫码支付</summary>
                  <img
                    src={'/api/v2/pay/orders/' + textPart(row.id) + '/qr'}
                    alt="本订单付款码"
                    width="256"
                    height="256"
                  />
                </details>
              )}
              {row.provider === 'paypal' && row.url && (
                <button type="button" data-confirm={row.id ?? ''} className="btn small">
                  <span data-i18n="">已授权，确认扣款</span>{' '}
                  {row.price ? paidAmount(row.price) : '¥' + yuan(row.cents)}
                </button>
              )}
              {!row.url && !row.qr && (
                <small data-i18n="">收银台入口已关闭，如已支付请联系管理员核对。</small>
              )}
            </div>
          )}
        </article>
      ))}
    </div>
  ) : (
    <p data-i18n="">暂无付款记录</p>
  )
}

function adminOrderActions(row) {
  if (row.status === 'historical' || row.delivery === 'imported_review')
    return <small data-i18n="">来源记录已隔离，请核对原商户与合并回执。</small>
  const probe = {
    capturing: '正在确认扣款',
    imported: '已导入',
    checking: '查询中',
    confirmed: '已核验到账',
    unpaid: '未确认收款',
    mismatch: '核验不匹配',
    unavailable: '通道异常',
  }
  return (
    <>
      {' '}
      {row.probe && (
        <small>
          <span data-i18n="">{probe[row.probe] || row.probe}</span>{' '}
          {row.last_probe ? stamp(row.last_probe * 1000) : ''}
        </small>
      )}
      <div className="actions">
        {!row.archived && (!row.live || !row.settled) && row.status !== 'creating' && (
          <label className="check">
            <input type="checkbox" data-archive={row.id ?? ''} />
            <span data-i18n="">选择归档</span>
          </label>
        )}
        {row.can_query && button('payment-check', '主动查单', 'refresh', 'small', row.id)}
        {row.delivery === 'manual' && button('payment-retry', '核对并补发', 'package', 'small', row.id)}
        {row.archived
          ? button('payment-restore', '恢复显示', 'eye', 'small', row.id)
          : (!row.live || !row.settled) &&
            row.status !== 'creating' &&
            button('payment-archive', '预览归档', 'hide', 'small plain', row.id)}
      </div>
    </>
  )
}

export const scenes = {
  page: '电脑网站',
  wap: '手机网站',
  qr: '当面付扫码',
  api: 'API 下单',
  redirect: '网页跳转',
  native: 'Native 扫码',
  h5: 'H5 支付',
  hosted: '托管收银台',
}
export const deliveries = {
  imported_review: '导入待复核',
  awaiting: '等待付款',
  paid: '已实收，等待发放',
  deploying: '已实收，正在下发',
  completed: '权益已发放',
  manual: '已实收，待人工处理',
  credited: '已充入余额',
  cancelled: '本地已取消',
  expired: '本地已过期',
  sandbox: '测试完成，未发放',
  error: '建单失败',
}
export function paidAmount(price) {
  const digits = price.precision || 0
  const text = String(price.minor).padStart(digits + 1, '0')
  return price.currency + ' ' + (digits ? text.slice(0, -digits) + '.' + text.slice(-digits) : text)
}
export function paymentScenes(channel) {
  return (channel?.tariff?.scenes || []).map(k => [k, scenes[k] || k])
}
export function priceSummary(price) {
  return (
    <div className="pay-pricing">
      <span>
        <span data-i18n="">权益金额 ¥</span>
        {yuan(price.cents)}
      </span>
      <span>
        <span data-i18n="">手续费 ¥</span>
        {yuan(price.fee_cents)}
        {price.fee_enabled && (
          <>
            {' '}
            {' · '}
            {price.fee_bps / 100}% + ¥{yuan(price.fixed_cents)}
          </>
        )}
      </span>
      {price.currency !== 'CNY' && (
        <span>
          {'1 '}
          {price.currency}
          {' = ¥'}
          {price.rate}
          {' · '}
          <span data-i18n="">四舍五入</span>
        </span>
      )}
      <strong>
        <span data-i18n="">实付</span> {paidAmount(price)}
      </strong>
    </div>
  )
}
