import {t as tr} from './i18n.js'
import {$, button, check, select, input, details, notice, makeID} from './ui.js'
import {open, close, notify, ask} from './sheet.js'
import {request} from './commerce-request.js'
import {titleFor, parseCents, priceSummary, scenes, yuan} from './pay-common.js'

export function tariffEditor(c) {
  const r = c.tariff
  if (!r) return ''
  const key = name => c.kind + '_' + name
  return (
    <details className="fold pay-tariff">
      <summary>
        <span data-i18n="">{titleFor(c)}</span>
        {' · '}
        <span data-i18n="">收款规则</span>
      </summary>
      {check('启用手续费', key('fee'), r.fee)}
      <div className="fields">
        {input('比例（%）', key('percent'), (r.fee_bps || 0) / 100, {
          type: 'number',
          inputMode: 'decimal',
          required: true,
          min: '0',
          max: '100',
          step: '0.01',
        })}
        {input('每单固定费用（元）', key('fixed'), yuan(r.fixed_cents || 0), {
          inputMode: 'decimal',
          required: true,
        })}
        {select(
          '收款币种',
          key('currency'),
          c.currencies.map(v => [v, v]),
          r.currency,
        )}
        {input(
          '每单位收款币种折合人民币（元）',
          key('rate'),
          r.rate,
          {inputMode: 'decimal', required: true},
          '人民币填 1，汇率最多 8 位小数。',
        )}
      </div>
      {notice(
        <span data-i18n="">
          先按人民币分计算比例和固定费用，再换算实付金额，两步都用四舍五入。仅启用商户已获准的业务。
        </span>,
      )}
      <fieldset className="access-choices">
        <legend data-i18n="">开放支付场景</legend>
        {c.options.map(o => check(scenes[o] || o, key(o), r.scenes.includes(o)))}
      </fieldset>
      {c.can_query &&
        check(
          '主动恢复漏回调',
          key('recovery'),
          r.recovery,
          '在下单后 7 天内核对状态。关闭新订单不影响该项。',
        )}
    </details>
  )
}
export function readTariffs(channels, d) {
  const terms = {}
  for (const c of channels) {
    if (!c.tariff) continue
    const key = n => c.kind + '_' + n
    const enabled = c.options.filter(o => d.has(key(o)))
    if (!enabled.length) throw new Error(titleFor(c) + ' · 至少选择一种收款场景。')
    terms[c.kind] = {
      fee: d.has(key('fee')),
      fee_bps: parseCents(d.get(key('percent'))),
      fixed_cents: parseCents(d.get(key('fixed'))),
      currency: d.get(key('currency')),
      rate: d.get(key('rate')).trim(),
      scenes: enabled,
      recovery: d.has(key('recovery')),
    }
  }
  return terms
}
export function paymentOperations(mount) {
  const archive = async (ids, restore = false) => {
    if (!ids.length) throw new Error(tr('请先选择订单。'))
    const body = {ids, restore}
    const result = await request('/payments/archive/preview', body)
    const held = result.items.filter(x => x.releases_reservation)
    ask(
      restore ? '恢复显示订单' : '核对归档影响',
      <>
        {' '}
        {details([
          ['订单数', result.items.length],
          ['释放资源预占', held.length],
          ['释放优惠预占', held.filter(x => x.coupon).length],
        ])}
        {result.items.map((row, index) => (
          <div key={row.id ?? index} className="pay-row">
            <code>{row.id}</code>
            <span>
              {row.plan || '余额充值'}
              {' · ¥'}
              {yuan(row.cents)}
            </span>
          </div>
        ))}
        {notice(
          restore
            ? '恢复显示不会重新发起扣款、保留资源或重新开启付款入口。'
            : '只归档本地订单，记录仍可核验。该操作不会在支付平台关单、取消扣款或退款。迟到付款会重新显示。',
          'warn',
        )}
      </>,
      restore ? '确认恢复显示' : '确认归档',
      async () => {
        await request('/payments/archive/apply', {...body, token: result.token, confirm: true})
        close()
        await mount()
        notify(restore ? '订单已恢复显示' : '订单已归档')
      },
    )
  }
  return {
    'payment-check': async id => {
      try {
        await request('/payments/orders/' + encodeURIComponent(id) + '/check', {})
        notify(tr('已核对渠道状态，请查看订单。'))
      } finally {
        await mount()
      }
    },
    'payment-retry': async id => {
      const data = await request('/payments?id=' + encodeURIComponent(id))
      const order = data.orders.find(o => o.id === id)
      if (!order || order.delivery !== 'manual') throw new Error(tr('订单已变化，请刷新。'))
      const key = makeID('reissue')
      open({
        title: '核对并补发权益',
        apply: '确认重新核验',
        body: (
          <>
            {' '}
            {details([
              ['收款单', order.id],
              ['交易号', order.transaction],
              ['用户', order.account],
              ['套餐', order.plan_name],
            ])}
            {priceSummary(order.price)}
            {notice(
              <span data-i18n="">
                请先核实渠道实收且未退款。重试仅尝试发放原订单，不再次扣款。失效的优惠、资源或当前权限仍会阻止发放。
              </span>,
              'warn',
            )}
            {input('核对依据', 'reason', '', {required: true, maxLength: '160'})}
            {check('已确认该笔收款仍需发放', 'confirm', false)}
          </>
        ),
        confirm: async d => {
          if (!d.has('confirm')) throw new Error(tr('请先核对外部收款。'))
          await request('/payments/orders/' + encodeURIComponent(id) + '/retry', {
            revision: order.revision,
            reason: d.get('reason'),
            confirm: true,
            key,
          })
          close()
          await mount()
          notify(tr('补发请求已记录，请核对最新发放结果。'))
        },
      })
    },
    'payment-archive': id => archive([id]),
    'payment-restore': id => archive([id], true),
    'payment-archive-many': () =>
      archive(
        [...document.querySelectorAll('#payment-admin [data-archive]:checked')].map(
          box => box.dataset.archive,
        ),
      ),
    'payment-refresh': mount,
  }
}
