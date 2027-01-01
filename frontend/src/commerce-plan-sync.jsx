import {productFields, readProduct, productSummary} from './account-product.js'
import {$, button, check, details, input, select, status, notice, size} from './ui.js'
import {open, close, notify} from './sheet.js'
import {ui} from './state.js'
import {request, commerceError} from './commerce-request.js'
import {person, when, key, money, planDetails} from './commerce-view.js'
import {descriptionTree, previewDescription} from './commerce-description.js'
import {selfProductSummary} from './self-product.js'
import {t} from './i18n.js'

const phase = {
  retained: '保留原权益',
  expired: '已过期',
  unchanged: '权益未变化',
  queued: '待同步',
  pending: '等待节点确认',
  completed: '已生效',
  failed: '已回退',
  blocked: '需处理',
  restored: '已补偿',
}
const direction = {total: '合计', upload: '上传', download: '下载', max: '取较大值'}
const cycles = {never: '不重置', daily: '每日', weekly: '每周一', monthly: '每月'}
const path = id => '/commerce/plans/' + encodeURIComponent(id)
const updateLabels = new Set([
  '已提交，等待节点确认',
  '节点未确认，已回退到下发前的配置',
  '已补偿恢复至原权益',
  '订阅权益已生效',
  '检查或下发失败，请核对资源与节点状态后重试',
  '正在补偿回退，等待节点确认',
  '已过期，保留原权益快照，未延长期限',
])
const updateLabel = text => (updateLabels.has(text) ? <span data-i18n="">{text}</span> : commerceError(text))
const rates = p => (
  <>
    {' '}
    {productSummary(p.limits, !!p.selfservice)}
    <span data-i18n="">上传</span> {p.up ? p.up + ' Mbit/s' : <span data-i18n="">不限</span>}
    {'· '}
    <span data-i18n="">下载</span> {p.down ? p.down + ' Mbit/s' : <span data-i18n="">不限</span>}
  </>
)
const control = (name, text) => (
  <label className="check">
    <input type="checkbox" name={name} required />
    <span>{text}</span>
  </label>
)

export function meterFormula(limits) {
  const l = limits || {}
  if (!l.quota_bytes) return t('不限流量')
  return (
    <>
      {' '}
      {size(l.quota_bytes)}
      {' · '}
      {t(direction[l.direction || 'total'])}
      {' × '}
      {(l.multiplier_milli || 1000) / 1000}
      {' · '}
      {t(cycles[l.reset || 'never'])} {l.reset === 'monthly' ? l.reset_day || 1 : ''}
      {' UTC'}
    </>
  )
}
export const planPermissions = p => {
  const c = p.sales
  if (!c) return <span data-i18n="">沿用上架和账户授权</span>
  const labels = [
    [c.store, '商店展示'],
    [c.new, '允许新购'],
    [c.renew, '允许续费'],
    [c.renew && c.expired, '过期续费'],
    [c.renew && c.gift_renew, '赠送后自续'],
    [c.renew && c.code_renew, '兑换后自续'],
  ]
  return (
    labels
      .filter(([value]) => value)
      .map(([, label]) => t(label))
      .join(' · ') || t('暂停销售')
  )
}
export function salesFields(plan) {
  const c = plan.sales || {store: true, new: true, renew: true, expired: true}
  return (
    <>
      {' '}
      {check('所有已登录用户均可购买', 'public', plan.public, '未勾选时，在账户详情逐一授权购买。')}
      {check(
        '单独设置销售与续期权限',
        'sales_policy',
        !!plan.sales,
        '可只保留老客续期。关闭本项时沿用上架和账户授权。',
      )}
      <fieldset className="access-choices" data-plan-sales="">
        <legend data-i18n="">销售与续期</legend>
        {check('商店展示', 'sale_store', c.store, '关闭后不向新客展示。符合条件的老客仍可看到续期。')}
        {check('允许新购', 'sale_new', c.new, '停用或取消后的再次开通按新购处理。')}
        {check('允许续费', 'sale_renew', c.renew, '包括手动和自动续费。')}
        {check('过期续费', 'sale_expired', c.expired, '重新占用名额，售罄时不可续期。')}
        {check('赠送后自续', 'sale_gift_renew', c.gift_renew, '允许获赠用户为此订阅续费。')}
        {check('兑换后自续', 'sale_code_renew', c.code_renew, '允许兑换用户为此订阅续费。')}
      </fieldset>
    </>
  )
}
export function bindSales(form) {
  const box = $('[data-plan-sales]', form),
    control = form.elements.sales_policy
  const show = () => {
    box.disabled = box.hidden = !control.checked
  }
  control.addEventListener('change', show)
  show()
}
export function salesPolicy(d) {
  if (!d.has('sales_policy')) return undefined
  return Object.fromEntries(
    ['store', 'new', 'renew', 'expired', 'gift_renew', 'code_renew'].map(k => [k, d.has('sale_' + k)]),
  )
}
export function meterFields(l = {}) {
  return (
    <>
      {' '}
      {productFields(l)}
      <div className="fields" data-meter-options="">
        {select(
          '流量重置',
          'cycle',
          [
            ['monthly', '每月 UTC'],
            ['never', '不重置'],
            ['weekly', '每周一 UTC'],
            ['daily', '每日 UTC'],
          ],
          l.reset || (l.quota_bytes ? 'never' : 'monthly'),
        )}
        {input('每月重置日', 'reset_day', l.reset_day || 1, {type: 'number', min: '1', max: '31', step: '1'})}
        {select(
          '额度统计方向',
          'direction',
          [...Object.entries(direction), ['total2', '双向合计 ×2（倍率设为 2）']],
          l.direction || 'total',
        )}
        {input('计量倍率', 'multiplier', (l.multiplier_milli || 1000) / 1000, {
          type: 'number',
          min: '0.001',
          max: '1000',
          step: '0.001',
          required: true,
        })}
      </div>
    </>
  )
}
export function bindMeter(form) {
  const e = form.elements
  let customMultiplier = null
  e.direction.addEventListener('change', () => {
    if (e.direction.value === 'total2') {
      customMultiplier ??= e.multiplier.value
      e.multiplier.value = '2'
    } else if (customMultiplier !== null) {
      e.multiplier.value = customMultiplier
      customMultiplier = null
    }
  })
  const update = () => {
    const tracked = +e.quota.value > 0
    e.cycle.closest('[data-meter-options]').hidden = !tracked
    e.reset_day.closest('label').hidden = e.cycle.value !== 'monthly'
    e.cycle.disabled = e.direction.disabled = e.multiplier.disabled = !tracked
    e.multiplier.readOnly = e.direction.value === 'total2'
    e.reset_day.disabled = !tracked || e.cycle.value !== 'monthly'
  }
  form.addEventListener('input', update)
  form.addEventListener('change', update)
  update()
}
export function readLimits(d, old = {}) {
  const l = {
    ...readProduct(d),
    max_ips: +d.get('ip'),
    max_connections: +d.get('conn'),
    quota_bytes: Math.round(+d.get('quota') * 1024 ** 3),
  }
  if (!l.quota_bytes) return l
  const cycle = d.get('cycle') || 'never',
    multiplier = Math.round(+d.get('multiplier') * 1000)
  l.direction = d.get('direction') === 'total' && !old.direction ? '' : d.get('direction')
  if (l.direction === 'total2') l.direction = 'total'
  l.reset = cycle === 'never' && old.quota_bytes && !old.reset ? '' : cycle
  if (cycle === 'monthly' && (+d.get('reset_day') > 1 || old.reset_day)) l.reset_day = +d.get('reset_day')
  if (multiplier !== 1000 || old.multiplier_milli) l.multiplier_milli = multiplier
  return l
}
function resources(plan) {
  if (plan.selfservice) return selfProductSummary(plan)
  const cat = ui.state.catalog
  const template = cat.templates.find(t => t.id === plan.template)
  const dest = cat.destinations.find(t => t.id === plan.destination)
  return (
    <span translate="no">
      {template?.name || plan.template}
      {' → '}
      {dest?.name || plan.destination}
    </span>
  )
}
const ports = values => values?.map(v => v.entry + ':' + v.port + ' → ' + v.endpoint).join(' · ') || '—'
const state = code =>
  status(
    phase[code] || code,
    ['blocked', 'failed'].includes(code) ? 'bad' : ['queued', 'pending'].includes(code) ? 'warn' : 'ok',
  )
function impact(item, data) {
  return (
    <details className="plan-impact">
      <summary>
        <span translate="no">{person(data, item.account)}</span>
        {'　'}
        {state(item.state)}
      </summary>
      {details([
        ['订阅', item.service],
        ['原权益版本', 'v' + item.prior.version],
        ['到期时间', when(item.expires)],
        ['规则', item.rules?.join(' · ') || '—'],
        ['暂停规则', item.paused?.join(' · ') || '—'],
        ['原资源', resources(item.prior)],
        ['原速率', rates(item.prior)],
        ['原计量', meterFormula(item.prior.limits)],
        ['原端口', ports(item.before)],
        ['预计端口', ports(item.after)],
      ])}
      {item.detail && notice(updateLabel(item.detail))}
    </details>
  )
}
export async function previewEdit(data, plan, revision, mode, mount) {
  const payload = {key: key(), mode, plan, revision}
  const [v, tree] = await Promise.all([
    request(path(plan.id) + '/preview', payload),
    previewDescription(plan.description),
  ])
  const future = mode === 'future'
  open({
    wide: true,
    push: true,
    title: '核对套餐变更',
    apply: future ? '保存新版本' : '保存并同步',
    danger: v.impact,
    body: (
      <>
        {' '}
        <h3 translate="no">{v.next.name}</h3>
        {descriptionTree(tree)}
        <p>{planDetails(v.next)}</p>
        {details([
          ['权益版本', 'v' + (v.current.version || 1) + ' → v' + v.next.version],
          ['默认售价', money(v.current.price) + ' → ' + money(v.next.price)],
          ['销售范围', planPermissions(v.next)],
          ['变更后资源', resources(v.next)],
          ['计量公式', meterFormula(v.next.limits)],
          ['原订阅', v.items.length],
          ['版本变化后不可再用的兑换码', v.codes],
          ['需重新授权的自动续费', v.mandates],
        ])}
        {notice(
          future
            ? '发布后新购使用新权益。老订阅保留原资源和限额，下次续费按新价格和新周期确认。'
            : '新购立即使用新版本。老订阅逐个下发，以节点确认时间为准。冲突项保留原配置，已用流量和已付金额不变。',
        )}
        {v.items.map(x => impact(x, data))}
        {v.impact && control('impact', '已核对权限、流量、暂停规则、续费授权和受影响的兑换码')}
        {v.ports && control('ports', '已核对入口和端口变化，并已通知受影响用户')}
      </>
    ),
    confirm: async d => {
      const b = await request(path(plan.id) + '/apply', {
        ...payload,
        confirm: true,
        preview: v.preview,
        confirm_impact: d.has('impact'),
        confirm_ports: d.has('ports'),
      })
      close()
      await mount()
      await progress(data, b.plan, b.id, 0, mount)
    },
  })
}

async function progress(data, id, batch, offset, mount) {
  const q = new URLSearchParams({offset: String(offset)})
  if (batch) q.set('batch', batch)
  const out = await request(path(id) + '/batches?' + q)
  const b = out.batch
  const ref = offset => [id, b.id, offset].join('/')
  open({
    wide: true,
    title: '套餐版本与同步进度',
    body: (
      <>
        {' '}
        <div className="between">
          <h3>
            v{b.version}
            {' · '}
            {when(b.at)}
          </h3>
          {button('plan-progress', '刷新进度', 'refresh', 'small', ref(offset))}
        </div>
        {details([
          ['订阅', b.total],
          ['保留原权益', b.retained],
          ['待同步或未确认', b.queued],
          ['已生效', b.completed],
          ['需处理', b.failed],
          ['已补偿', b.restored],
        ])}
        {out.history?.length > 1 &&
          select(
            '历史批次',
            'history',
            out.history.map((key, i) => [
              key,
              'v' + (b.version + out.history.indexOf(b.id) - i) + ' · ' + key.slice(0, 10),
            ]),
            b.id,
          )}
        {out.items.map((row, index) => {
          const v = row.item
          const retry = ['blocked', 'failed'].includes(v.state)
          const label = retry ? '核对并重试' : '补偿恢复'
          return (
            <div key={index} className="plan-record">
              {impact(v, data)}
              <small>
                {when(row.updated)} {row.order ? ' · ' + row.order.slice(0, 10) : ''}{' '}
                {v.detail && updateLabel(v.detail)}
              </small>
              {(retry || v.state === 'completed') &&
                out.history[0] === b.id &&
                button(
                  'plan-action',
                  label,
                  'refresh',
                  'small',
                  [id, b.id, v.account, row.revision, retry ? 'retry' : 'restore', offset].join('/'),
                )}
            </div>
          )
        })}
        <div className="actions">
          {offset > 0 && button('plan-progress', '上一页', 'back', 'small', ref(Math.max(0, offset - 50)))}
          {out.more && button('plan-progress', '下一页', 'next', 'small', ref(offset + 50))}
        </div>
      </>
    ),
  })
  const history = $('#sheet [name=history]')
  history?.addEventListener('change', () =>
    progress(data, id, history.value, 0, mount).catch(e => notify(e.message, true)),
  )
}
async function action(data, ref, mount) {
  const [id, batch, account, revision, action, offset] = ref.split('/')
  const base = path(id) + '/batches/' + batch
  const payload = {action, account, revision: +revision, key: key()}
  const v = await request(base + '/preview', payload)
  open({
    wide: true,
    push: true,
    title: v.restore ? '确认补偿恢复' : '核对并重试',
    danger: true,
    apply: '确认下发',
    body: (
      <>
        {' '}
        {impact(v.item, data)}
        {details([
          ['目标资源', resources(v.next)],
          ['速率', rates(v.next)],
          ['计量公式', meterFormula(v.next.limits)],
          ['预计端口', ports(v.item.after)],
        ])}
        {notice(<span data-i18n="">本次只变更所选订阅的资源权益，不改付款或到期日。</span>, 'warn')}
        {control('impact', '已核对此账户的规则和权益变化')}
        {v.ports && control('ports', '已核对入口和端口变化，并已通知受影响用户')}
      </>
    ),
    confirm: async d => {
      await request(base + '/apply', {
        ...payload,
        confirm: true,
        preview: v.preview,
        confirm_ports: d.has('ports'),
      })
      await progress(data, id, batch, +offset, mount)
      await mount()
    },
  })
}
export const syncActions = (data, mount) => ({
  'plan-progress': ref => {
    const [id, batch, offset] = ref.split('/')
    return progress(data(), id, batch, +(offset || 0), mount)
  },
  'plan-action': ref => action(data(), ref, mount),
})
