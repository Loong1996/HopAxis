import {mountRegion} from './react-root.js'
import {t as tr} from './i18n.js'
import {$, select, notice, details} from './ui.js'
import {open} from './sheet.js'
import {request} from './commerce-request.js'
import {paymentScenes, priceSummary, titleFor, yuan} from './pay-common.js'
import {selfProductSummary} from './self-product.js'

export async function onlinePayment(plan, input, owner, original) {
  const pay = await request('/pay')
  if (!original.isConnected) return
  if (pay.account !== owner.id) throw Object.assign(new Error(tr('登录状态已变更')), {status: 401})
  if (!pay.direct || !pay.channels.length) throw new Error(tr('在线直付暂不可用，请重新核对支付方式。'))
  open({
    title: '套餐在线直付',
    push: true,
    apply: '核对实付金额',
    body: (
      <>
        {' '}
        {details([
          ['客户', owner.email],
          ['套餐', plan.body.name],
        ])}
        {selfProductSummary({selfservice: plan.selfservice})}
        {select(
          '支付方式',
          'provider',
          pay.channels.map(c => [c.kind, titleFor(c)]),
          pay.channels[0].kind,
        )}
        <div id="plan-scene"></div>
        {notice(
          <span data-i18n="">
            不扣账户余额。确认下单后将预占名额、所需端口和优惠次数。付款后请返回收银台核对到账与发放。
          </span>,
        )}
      </>
    ),
    confirm: async (d, form) => {
      const intent = {...input, provider: d.get('provider'), scene: d.get('scene') || ''}
      const preview = await request('/pay/preview', intent)
      if (!form.isConnected) return
      open({
        title: '确认在线付款',
        push: true,
        apply: '创建支付单',
        body: (
          <>
            {' '}
            {details([
              ['套餐', preview.name],
              ['业务', <span data-i18n="">{preview.renewal ? '续费' : '新购'}</span>],
              [
                '周期',
                <>
                  {' '}
                  {preview.term.period_days}{' '}
                  <span data-i18n="">{preview.term.period_days === 1 ? '天' : '天 ×'}</span>
                  {preview.term.period_days === 1 ? ' ×' : ''} {preview.term.quantity}
                </>,
              ],
              [
                '付款时限',
                preview.payment_minutes === 0 ? (
                  <span data-i18n="">本地不自动关单，入口按商户时限失效</span>
                ) : (
                  <>
                    {' '}
                    {preview.payment_minutes ?? 30} <span data-i18n="">分钟</span>
                  </>
                ),
              ],
              ['原价', '¥' + yuan(preview.term.subtotal)],
              ['抵扣', '¥' + yuan(preview.discount_cents ?? 0)],
            ])}
            {priceSummary(preview.price)}
            {notice(
              preview.live
                ? '请核对支付币种和实付金额。到账后将按本次订单发放，配置异常时由管理员核对。'
                : '测试模式。只演示收款，不发放订阅。',
              'warn',
            )}
          </>
        ),
        confirm: async (_, current) => {
          const order = await request('/pay', {...intent, quote: preview.quote})
          if (current.isConnected) location.assign('/pay?order=' + encodeURIComponent(order.id))
        },
      })
    },
  })
  const form = $('#sheet form'),
    kind = form.elements.provider
  const update = () => {
    const choices = paymentScenes(pay.channels.find(c => c.kind === kind.value))
    mountRegion($('#plan-scene'), select('支付场景', 'scene', choices, choices[0]?.[0]))
    for (const option of form.querySelectorAll('[name=scene] option')) option.setAttribute('data-i18n', '')
  }
  kind.addEventListener('change', update)
  update()
}
