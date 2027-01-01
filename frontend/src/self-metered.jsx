import {creditStatus, reserveField, reservePolicy} from './meter-credit.js'
import {productFields, readProduct, productSummary} from './account-product.js'
import {$, $$, button, input, check, details, notice, makeID, size, stamp} from './ui.js'
import {open} from './sheet.js'
import {t} from './i18n.js'
import {descriptionFields, bindDescription, readDescription, descriptionTree} from './commerce-description.js'
import {tariff, carryText, rateFields, readRate, productCover, bindCover} from './metered-rate.js'
import {grantFields, bindGrant, readGrant, enumSelect} from './self-grant.js'

const directions = [
  ['total', '双向合计'],
  ['total2', '双向合计 ×2（另乘扣量倍率）'],
  ['upload', '上传'],
  ['download', '下载'],
  ['max', '较大方向'],
]
const states = {
  reserved: '等待首条规则',
  active: '正在计费',
  paused: '计费暂停',
  wait_stop: '等待停服回执',
  wait_start: '等待恢复回执',
  settling: '等待结清',
  closed: '已结清并回收',
}
const direction = value => t(directions.find(([key]) => key === value)?.[1] || '双向合计')
const amount = value => '¥' + (Number(value) / 100).toFixed(2)
const price = product => tariff(product.rate) + ' · ' + direction(product.direction)
const integer = (label, key, value, max, min = 0) =>
  input(label, key, value, {
    type: 'number',
    inputMode: 'numeric',
    min: min,
    max: max,
    step: '1',
    required: true,
  })

export function offers(data, admin = false) {
  const rows = data.metered || []
  if (!rows.length && !admin) return ''
  return (
    <section className="self-offers">
      <div className="between self-heading">
        <h3 data-i18n="">按量自助产品</h3>
        {admin && button('self-offer', '新增按量产品', 'add', 'small')}
      </div>
      {!rows.length && (
        <p>
          <small data-i18n="">没有已发布的自助按量产品。原有独立按量线路仍在按量管理中维护。</small>
        </p>
      )}
      {rows.map(({product: p, used, held, available, valid, claimed, description}, index) => {
        const g = p.grant
        return (
          <div key={index} className="self-offer">
            <div>
              {productCover(p.cover)}
              <div>
                <b data-i18n-skip="">{p.name}</b>
                {' · '}
                {price(p)}
                {productSummary(g.limits)}
              </div>
              {descriptionTree(description)}
              {p.offline_reserve_cents > 0 && (
                <small>
                  {t('离线预留上限')}
                  {' · '}
                  {amount(p.offline_reserve_cents)}
                </small>
              )}
              <p>
                {t('入口端口')} {g.first}–{g.last}
                {' · '}
                {t('规则名额')} {g.limit}
                {' ·'}
                {t('目标端口')} {g.target_ports || t('固定落地')}
                {' · '}
                {t('剩余库存')} {p.stock ? available : t('不限')}
              </p>
              <small>
                {p.enabled ? t(p.public ? '所有启用账户' : '仅指定账户') : t('已下架')}
                {admin && (
                  <>
                    {' '}
                    {' · '}
                    {t('已用账户')} {used}
                    {' · '}
                    {t('预占账户')} {held}
                  </>
                )}
                {'· '}
                {p.stock_mode === 'rules' ? '首条规则占用，删除末条释放' : '申请时预占'}
                {!valid && (
                  <>
                    {' '}
                    {' · '}
                    {t('需重新核对')}
                  </>
                )}
              </small>
            </div>
            {admin ? (
              button('self-offer', '修改', 'edit', 'small', p.id)
            ) : claimed ? (
              <small data-i18n="">已开通</small>
            ) : (
              valid &&
              (p.stock_mode === 'rules' || !p.stock || available > 0) &&
              button('self-claim', '申请使用', 'add', 'small', p.id)
            )}
          </div>
        )
      })}
    </section>
  )
}

export function offerEditor(data, catalog, id, save) {
  const product = data.metered.find(row => row.product.id === id)?.product || {}
  const key = makeID('offer')
  let cover
  open({
    title: id ? '修改按量自助产品' : '新增按量产品',
    wide: true,
    apply: '保存产品',
    body: (
      <>
        {' '}
        {notice(t('同一账户在同一产品只占一份名额。修改单价或权限只影响新开通的授权。'))}
        {input('产品名称', 'product_name', product.name, {required: true, maxLength: '60'})}
        <div className="fields">
          {rateFields(product.rate, 'unit_price')}
          {enumSelect(
            '名额占用方式',
            'unit_policy',
            [
              ['claim', '申请时预占 10 分钟'],
              ['rules', '创建首条规则时占用'],
            ],
            product.stock_mode || 'claim',
          )}
          {integer('扣量倍率（千分数）', 'unit_scale', product.rate?.multiplier_milli ?? 1000, 100000, 1)}
          {enumSelect('按量结算方向', 'unit_direction', directions, product.direction || 'total')}
          {integer('库存（账户数，0 不限）', 'unit_stock', product.stock || 0, 5000)}
          {integer('连续保留端口数', 'unit_reserve', product.reserve || 0, 4096)}
          {reserveField(product.offline_reserve_cents)}
        </div>
        {notice(
          '首条规则模式仅支持实时分配端口。申请确认费率后 10 分钟内可创建首条规则，提交时核对剩余库存。',
        )}
        {descriptionFields(product)}
        <label className="field">
          <span>产品封面（PNG，32 KiB 内，最大 640 × 320）</span>
          <input type="file" name="unit_cover" accept="image/png" />
        </label>
        <div data-cover-preview="">{productCover(product.cover)}</div>
        {check('移除原封面', 'remove_cover', false)}
        {check('上架并允许新开通', 'unit_enabled', product.enabled)}
        {check('向所有启用账户开放', 'unit_public', product.public)}
        <details className="fold" data-self-buyers="">
          <summary>指定账户</summary>
          {catalog.accounts.map((a, index) => (
            <label key={a.id ?? index} className="check">
              <input
                name="unit_account"
                type="checkbox"
                defaultValue={a.id ?? ''}
                defaultChecked={!!(product.accounts || [data.account]).includes(a.id)}
              />
              <span data-i18n-skip="">{a.email}</span>
            </label>
          ))}
        </details>
        {notice(t('请选择已开启入口计量的模板。默认上下行限速按本份授权的启用入口均分。'))}
        {productFields(product.grant?.limits)}
        {grantFields(product.grant, catalog, 'pay_')}
      </>
    ),
    confirm: async d => {
      const next = {
        id: product.id,
        version: product.version,
        name: d.get('product_name').trim(),
        enabled: d.has('unit_enabled'),
        public: d.has('unit_public'),
        accounts: d.has('unit_public') ? [] : d.getAll('unit_account'),
        offline_reserve_cents: Number(d.get('offline_reserve_cents')) || undefined,
        stock: +d.get('unit_stock'),
        reserve: +d.get('unit_reserve'),
        direction: d.get('unit_direction'),
        rate: readRate(d, +d.get('unit_scale'), 'unit_price'),
        stock_mode: d.get('unit_policy'),
        description: readDescription(d),
        cover: await cover(),
        grant: readGrant(d, 'pay_'),
      }
      const limits = {...next.grant.limits, ...readProduct(d)}
      if (Object.keys(limits).length) next.grant.limits = limits
      return save(data, {action: 'meter_offer', key, metered: {product: next}})
    },
  })
  bindGrant($('#sheet .self-grant'))
  const form = $('#sheet form')
  bindDescription(form)
  cover = bindCover(form, product.cover)
  const policy = form.elements.unit_policy,
    reserve = form.elements.unit_reserve
  policy.onchange = () => {
    reserve.readOnly = policy.value === 'rules'
    if (reserve.readOnly) reserve.value = '0'
  }
  policy.onchange()
  const enabled = $('#sheet [name=unit_public]')
  enabled.onchange = () => {
    $('#sheet [data-self-buyers]').hidden = enabled.checked
  }
  enabled.onchange()
}

export function submitOffer(data, id, save) {
  const product = data.metered.find(row => row.product.id === id)?.product
  if (!product) return
  const g = product.grant,
    key = makeID('meter')
  open({
    title: '申请按量自助授权',
    apply: '确认费率并开通',
    body: (
      <>
        {' '}
        <h3 data-i18n-skip="">{product.name}</h3>
        {productSummary(g.limits)}
        {productCover(product.cover)}
        {descriptionTree(data.metered.find(row => row.product.id === id).description)}
        {details([
          ['费率', price(product)],
          ['规则名额', g.limit],
          ['连续保留端口数', product.reserve || 0],
          ['线路模板', g.templates.map(x => x.label).join(' · ')],
          ['目标端口', g.target_ports || t('固定落地')],
          [
            '允许的目标地址',
            g.address_mode === 'public'
              ? t('安全策略允许的公网 IP')
              : g.addresses?.join(', ') || t('固定落地'),
          ],
        ])}
        {reservePolicy(product.offline_reserve_cents, product.direction)}
        {notice(
          product.rate.price_milli
            ? '按入口实际字节和倍率计费，足一分扣款，尾数随同一费率跨日结转，余额不足停服。'
            : t('只计算入口流量。按 UTC 日累计金额取整数分并扣除已付差额，余额不足时停服。'),
        )}
        {notice(
          product.stock_mode === 'rules'
            ? '确认后 10 分钟内可建首条规则，未建规则不占名额。停用仍占用，删除末条并完成下发后释放，迟报仍会结算。'
            : t('未创建规则时预占 10 分钟。停用不会释放库存，删除最后一条后等待结清。'),
        )}
        {check('已核对本产品的费率、限额和使用范围', 'approve_meter', false)}
      </>
    ),
    confirm: d => {
      if (!d.has('approve_meter')) throw new Error(t('请先确认计费范围。'))
      return save(data, {
        action: 'meter_claim',
        key,
        metered: {
          id: product.id,
          version: product.version,
          rate: product.rate,
          direction: product.direction,
          offline_reserve_cents: product.offline_reserve_cents,
        },
      })
    },
  })
}

export function meterStatus(source, admin) {
  const bill = source.billing
  if (!bill) return ''
  return (
    <div className="self-bill">
      <p>
        {t(states[bill.state] || '状态未知')}
        {' · '}
        {price(bill)}
      </p>
      <p>
        {'↑ '}
        {size(bill.rx)}
        {' · ↓ '}
        {size(bill.tx)}
        {' · '}
        {t('已付')} {amount(bill.paid)}
        {'· '}
        {t('待扣')} {amount(bill.due)}
      </p>
      {carryText(bill)}
      {creditStatus(bill)}
      {bill.metered_closed && notice('按量计费已关闭，请核对停服进度。', 'warn')}
      {bill.incomplete && notice(t('采样不完整，请联系管理员复核。'), 'warn')}
      {bill.state === 'reserved' && (
        <>
          {' '}
          <small>
            {bill.stock_mode === 'rules' ? '首条规则确认期限' : t('预留至')} {stamp(bill.held_until * 1000)}
          </small>
          {!admin &&
            source.used === 0 &&
            button('self-release-seat', '退还名额', 'close', 'small plain', source.id)}
        </>
      )}
      {!!bill.orders?.length && (
        <details className="fold">
          <summary>近 90 个结算日</summary>
          {bill.orders.map((o, index) => (
            <p key={index}>
              {o.day}
              {' · ↑ '}
              {size(o.rx)}
              {' · ↓ '}
              {size(o.tx)}
              {' · '}
              {amount(o.paid)}
              {' / '}
              {amount(o.cost)}
            </p>
          ))}
        </details>
      )}
    </div>
  )
}
