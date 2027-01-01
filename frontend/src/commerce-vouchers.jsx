import {mountRegion} from './react-root.js'
import {t as tr} from './i18n.js'
import {$, button, input, select, options, details, notice, status} from './ui.js'
import {open, close, ask, copyField, notify} from './sheet.js'
import {key, cents, money, when, row, empty} from './commerce-view.js'
import {request} from './commerce-request.js'

const kinds = {subscription: '套餐兑换码', credit: '余额兑换码', discount: '抵扣码'}
const states = {active: '可使用', scheduled: '未生效', used: '已用完', revoked: '已撤销', expired: '已过期'}
const timestamp = value => (value ? Math.floor(new Date(value).getTime() / 1000) : 0)
const relativeDate = days => {
  const d = new Date(Date.now() + days * 86400000)
  return new Date(d.getTime() - d.getTimezoneOffset() * 60000).toISOString().slice(0, 16)
}
const integer = max => ({required: true, type: 'number', min: '1', step: '1', max: max})

function issue(data, mount) {
  const plans = data.plans.filter(p => p.enabled && p.valid)
  const op = key()
  open({
    wide: true,
    title: '批量发放券码',
    apply: '核对批次',
    body: (
      <>
        {' '}
        <div className="fields">
          {input('批次名称', 'name', '', {required: true, maxLength: '56'})}
          {select(
            '券码类型',
            'kind',
            Object.entries(kinds).filter(
              ([kind]) => kind !== 'discount' || !data.settings.discounts_disabled,
            ),
            plans.length ? 'subscription' : 'credit',
          )}
          {input('生成数量', 'count', 1, integer(500))}
          {input(
            '每码可用次数',
            'uses',
            1,
            integer(10000),
            '抵扣码填 0 表示不限总次数。余额和套餐码每户限用一次。',
          )}
          {input('开始时间（本地）', 'starts', '', {type: 'datetime-local'}, '留空立即生效。')}
          {input('截至时间（本地）', 'expires', relativeDate(30), {required: true, type: 'datetime-local'})}
        </div>
        <div className="fields" data-voucher-plan="">
          {select(
            '兑换套餐',
            'plan',
            plans.map(p => [p.id, p.body.name + ' · v' + (p.body.version || 1)]),
            undefined,
            {required: true},
          )}
          {select('兑换期限', 'term', [
            ['days', '指定天数'],
            ['period', '按套餐周期'],
          ])}
          {input('兑换天数', 'days', 30, integer(3650))}
          {select('套餐周期', 'period_days', [])}
          {input('购买期数', 'quantity', 1, integer(3650))}
        </div>
        {input('余额面值（元）', 'credit', '', {
          type: 'number',
          required: true,
          step: '0.01',
          min: '0.01',
          max: '1000000000',
        })}
        {select('抵扣方式', 'discount_type', [
          ['percent', '百分比'],
          ['fixed', '固定金额'],
        ])}
        {select('适用商品', 'discount_plan', [
          ['', '所有可购套餐'],
          ...plans.map(p => [p.id, p.body.name + ' · v' + (p.body.version || 1)]),
        ])}
        {input(
          '每户每码可用次数',
          'per_account',
          1,
          {required: true, type: 'number', min: '0', step: '1', max: '10000'},
          '填 0 表示每户不限次数，仍受每码总次数限制。',
        )}
        {input(
          '每单抵扣金额（元）',
          'fixed',
          '',
          {type: 'number', required: true, step: '0.01', min: '0.01', max: '1000000000'},
          '最多抵至零元，不结转差额。',
        )}
        {input('抵扣比例 (%)', 'discount', '', {
          type: 'number',
          required: true,
          step: '0.01',
          min: '0.01',
          max: '100',
        })}
        <label className="field">
          <span data-i18n="">自定义券码（可选）</span>
          <textarea
            spellCheck="false"
            autoComplete="off"
            autoCapitalize="off"
            rows="3"
            maxLength="49000"
            name="codes"
            className="secret"
          ></textarea>
          <small data-i18n="">
            留空随机生成。每行 1 个，数量须与批次一致。英文、数字、下划线或短横线共 12–96
            位，不能以短横线开头。
          </small>
        </label>
        {notice(
          <span data-i18n="">
            兑换时校验套餐版本、账户权限及库存，不预留名额。券码明文只在本次生成成功后提供。
          </span>,
        )}
      </>
    ),
    confirm: d => {
      const kind = d.get('kind'),
        codes = d
          .get('codes')
          .trim()
          .split(/\r?\n/)
          .map(s => s.trim())
          .filter(Boolean)
      const payload = {
        key: op,
        name: d.get('name').trim(),
        kind,
        count: +d.get('count'),
        uses: +d.get('uses'),
        starts: timestamp(d.get('starts')),
        expires: timestamp(d.get('expires')),
      }
      if (codes.length) payload.codes = codes
      let value
      if (kind === 'subscription') {
        const plan = plans.find(v => v.id === d.get('plan'))
        if (!plan) throw new Error(tr('请先上架有效套餐。'))
        payload.plan = plan.id
        payload.plan_version = plan.body.version || 0
        if (d.get('term') === 'period') {
          payload.period_days = +d.get('period_days')
          payload.quantity = +d.get('quantity')
        } else payload.days = +d.get('days')
        value = plan.body.name + ' · ' + (payload.days || payload.period_days * payload.quantity) + ' 天'
      } else {
        if (kind === 'discount') {
          payload.fixed = d.get('discount_type') === 'fixed'
          payload.per_account = +d.get('per_account')
          const p = plans.find(v => v.id === d.get('discount_plan'))
          if (p) Object.assign(payload, {plan: p.id, plan_version: p.body.version || 0})
          payload.amount = cents(d.get(payload.fixed ? 'fixed' : 'discount'))
          value =
            (payload.fixed ? money(payload.amount) : payload.amount / 100 + '%') +
            ' · ' +
            (p?.body.name || '所有可购套餐') +
            ' · 每户 ' +
            (payload.per_account || '不限') +
            ' 次'
        } else {
          payload.amount = cents(d.get(kind))
          value = money(payload.amount)
        }
      }
      if (codes.length && codes.length !== payload.count) throw new Error(tr('自定义券码数量与批次不一致。'))
      ask(
        '确认生成券码',
        <>
          {' '}
          {details([
            ['批次名称', payload.name],
            ['券码类型', kinds[kind]],
            ['权益', value],
            ['生成数量', payload.count],
            ['每码可用次数', payload.uses || '不限'],
            ['生效时间', payload.starts ? when(payload.starts) : '立即'],
            ['截至时间', when(payload.expires)],
          ])}
          {notice(
            <span data-i18n="">本批次明文仅展示一次。请立即安全交付，避免将文件放入公共目录。</span>,
            'warn',
          )}
        </>,
        '生成券码',
        async () => {
          const out = await request('/commerce/codes/issue', payload)
          const batch = out.policy.batch
          open({
            title: out.replayed ? '此批次已生成' : '券码已生成',
            body: (
              <>
                {' '}
                {details([
                  ['批次名称', out.policy.name],
                  ['生成数量', out.count],
                ])}
                {copyField('voucher-batch', '批次编号', batch)}
                {out.replayed ? (
                  notice(
                    <span data-i18n="">为保护持有人，无法再次查看明文。可按批次撤销后重新生成。</span>,
                    'warn',
                  )
                ) : (
                  <>
                    {' '}
                    {notice(
                      <span data-i18n="">关闭后无法恢复券码。请核对文件，并按敏感信息保管。</span>,
                      'warn',
                    )}
                    {copyField('voucher-secrets', '券码明文', out.codes.join('\n'), true)}
                    {button('voucher-export', '下载券码 TXT', 'download', 'primary', batch)}
                  </>
                )}
              </>
            ),
          })
          await mount()
        },
        false,
      )
    },
  })
  const form = $('#sheet form'),
    e = form.elements
  const toggle = (name, show) => {
    e[name].disabled = !show
    e[name].closest('.field').hidden = !show
  }
  const update = () => {
    const subscription = e.kind.value === 'subscription',
      period = subscription && e.term.value === 'period'
    $('div[data-voucher-plan]', form).hidden = !subscription
    for (const name of ['term', 'plan']) toggle(name, subscription)
    for (const name of ['period_days', 'quantity']) toggle(name, period)
    toggle('days', subscription && !period)
    const discount = e.kind.value === 'discount'
    e.uses.min = discount ? 0 : 1
    toggle('credit', e.kind.value === 'credit')
    for (const name of ['discount_type', 'discount_plan', 'per_account']) toggle(name, discount)
    toggle('discount', discount && e.discount_type.value === 'percent')
    toggle('fixed', discount && e.discount_type.value === 'fixed')
    const plan = plans.find(v => v.id === e.plan.value)?.body
    if (plan && e.period_days.dataset.plan !== e.plan.value) {
      mountRegion(e.period_days, options([plan, ...(plan.periods || [])].map(p => [p.days, p.days + ' 天'])))
      e.period_days.dataset.plan = e.plan.value
      e.quantity.max = plan.max_quantity || 1
      e.quantity.value = '1'
    }
  }
  form.addEventListener('change', update)
  update()
}
function save(batch) {
  const value = $('#voucher-secrets')?.value
  if (!value || $('#voucher-batch')?.value !== batch) return
  const a = document.createElement('a')
  a.href = URL.createObjectURL(new Blob([value + '\n'], {type: 'text/plain;charset=utf-8'}))
  a.download = 'hopaxis-' + batch + '.txt'
  a.click()
  setTimeout(() => URL.revokeObjectURL(a.href), 60000)
}
export const discountLabel = c =>
  (c.policy?.fixed ? money(c.amount) : c.amount / 100 + '%') +
  ' · ' +
  (c.policy?.plan_name || '所有可购套餐') +
  ' · 每户 ' +
  ((c.policy?.per_account ?? 1) || '不限') +
  ' 次'
export const usesLabel = c => (c.policy?.unlimited ? '总次数不限' : '剩余 ' + c.remaining + ' 次')
const caption = c =>
  c.kind === 'subscription'
    ? c.policy.plan_name + ' · ' + c.policy.term.days + ' 天'
    : c.kind === 'credit'
      ? money(c.amount)
      : discountLabel(c)
function filters(mount) {
  open({
    title: '券码记录',
    wide: true,
    apply: '筛选',
    body: (
      <>
        {' '}
        <div className="fields">
          {input('批次编号', 'batch', '', {autoComplete: 'off', maxLength: '96'})}
          {select('券码类型', 'kind', [['', '全部'], ...Object.entries(kinds)])}
          {select('状态', 'state', [['', '全部'], ...Object.entries(states)])}
        </div>
        <div className="actions">
          <button type="button" id="voucher-more" className="btn small" data-i18n="">
            下一页
          </button>
          <button type="button" id="voucher-select" className="btn small" data-i18n="">
            选中本页
          </button>
          <button type="button" id="voucher-revoke" className="btn small red" data-i18n="">
            撤销所选
          </button>
        </div>
        <div id="voucher-page" role="status"></div>
      </>
    ),
    confirm: () => load(''),
  })
  const host = $('#voucher-page'),
    form = $('#sheet form'),
    more = $('#voucher-more'),
    remove = $('#voucher-revoke')
  const error = e => {
    if (host.isConnected) notify(e.message, true)
  }
  let marker = '',
    seq = 0,
    filter = {}
  const load = async before => {
    const n = ++seq
    more.disabled = remove.disabled = true
    if (!before)
      filter = {
        batch: form.elements.batch.value.trim(),
        kind: form.elements.kind.value,
        state: form.elements.state.value,
      }
    const out = await request('/commerce/codes?' + new URLSearchParams({...filter, before}))
    if (!host.isConnected || n !== seq) return
    marker = out.before
    mountRegion(
      host,
      <>
        {' '}
        {out.items.map(item =>
          row(
            <>
              {' '}
              <label>
                <input
                  type="checkbox"
                  name="id"
                  defaultValue={item.id ?? ''}
                  disabled={!!(item.state === 'revoked')}
                />{' '}
                {item.policy.name || kinds[item.kind]}
              </label>
              {'　'}
              {status(states[item.state], item.state === 'active' ? 'ok' : 'warn')}
            </>,
            <>
              {' '}
              {caption(item)}
              {' · '}
              {item.id.slice(0, 10)}
              {' · '}
              {usesLabel(item)}
              <br />
              {item.policy.starts ? when(item.policy.starts) : when(item.created)}
              {' 至 '}
              {when(item.expires)}
            </>,
          ),
        )}
        {!out.items.length && empty(tr('本页没有匹配记录。'))}
      </>,
    )
    more.disabled = !marker
    remove.disabled = !out.items.length
  }
  more.addEventListener('click', () => load(marker).catch(error))
  $('#voucher-select').addEventListener('click', () => {
    for (const item of host.querySelectorAll('input:enabled')) item.checked = true
  })
  remove.addEventListener('click', () => {
    const ids = new FormData(form).getAll('id')
    if (!ids.length) return notify(tr('请先选择要撤销的券码。'), true)
    const op = key()
    ask(
      '撤销所选券码',
      <>
        {' '}
        <p>
          {ids.length}
          {' 个券码'}
        </p>
        {notice(<span data-i18n="">已完成的兑换继续有效，撤销后不能再使用。</span>, 'warn')}
      </>,
      '确认撤销',
      async () => {
        await request('/commerce/codes/revoke', {ids, key: op, confirm: true})
        close()
        notify(tr('所选券码已撤销'))
        await mount()
      },
    )
  })
  return load('')
}

export const voucherActions = (data, mount) => ({
  'voucher-issue': () => issue(data(), mount),
  'voucher-export': save,
  'voucher-list': () => filters(mount),
})
