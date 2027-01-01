import {$, button, details, input, select, check, notice} from './ui.js'
import {open, close, notify} from './sheet.js'
import {key, money, person, when, cents} from './commerce-view.js'
import {request} from './commerce-request.js'

function list(group, title, items) {
  return (
    <>
      {' '}
      <h3>{title}</h3>
      <ol data-store-list={group ?? ''}>
        {items.map((v, index) => (
          <li key={v.id ?? index} draggable="true" data-ref={v.id ?? ''}>
            <div className="between">
              <span translate="no">{v.name}</span>
              <div className="actions">
                <button type="button" className="btn small" data-move="up">
                  上移
                </button>
                <button type="button" className="btn small" data-move="down">
                  下移
                </button>
              </div>
            </div>
          </li>
        ))}
      </ol>
      {!items.length && <small>暂无商品</small>}
    </>
  )
}
function bindList(ol) {
  let dragged
  ol.addEventListener('dragstart', e => {
    dragged = e.target.closest('li')
    e.dataTransfer.setData('text/plain', dragged.dataset.ref)
    e.dataTransfer.effectAllowed = 'move'
  })
  ol.addEventListener('dragend', () => {
    dragged = null
  })
  ol.addEventListener('dragover', e => {
    if (dragged) e.preventDefault()
  })
  ol.addEventListener('drop', e => {
    e.preventDefault()
    const target = e.target.closest('li')
    if (!dragged || !target || target === dragged) return
    if (dragged.compareDocumentPosition(target) & Node.DOCUMENT_POSITION_FOLLOWING) target.after(dragged)
    else target.before(dragged)
  })
  ol.addEventListener('click', e => {
    const dir = e.target.dataset.move,
      row = e.target.closest('li')
    if (dir === 'up') row.previousElementSibling?.before(row)
    if (dir === 'down') row.nextElementSibling?.after(row)
    if (dir) e.target.focus()
  })
}
export async function storeEditor(refresh) {
  const data = await request('/commerce/store'),
    op = key()
  open({
    title: '商店开关与排序',
    apply: '保存商店设置',
    wide: true,
    body: (
      <>
        {' '}
        {check(
          '开放商店',
          'store_open',
          !data.store.closed,
          '关闭后停止用户新购、续费、套餐兑换、加量和按量新申请，不影响已发放的权益与原订单结算。',
        )}
        {check(
          '启用按量计费',
          'metered_open',
          !data.store.metered_closed,
          '关闭后停止授权，后台逐批暂停独立线路及自助按量规则。节点停服前的流量仍结算。重新启用后按余额和权限恢复。',
        )}
        {notice('拖动商品可调整顺序。手机或键盘操作可用上移、下移。未上架和未获授权的商品仍受原有销售限制。')}
        {list('plans', '订阅套餐', data.plans)}
        {list('metered', '自助按量商品', data.metered)}
      </>
    ),
    confirm: async (d, form) => {
      const ids = k =>
        Array.from(form.querySelectorAll('[data-store-list="' + k + '"] li'), v => v.dataset.ref)
      const store = {
        version: data.store.version,
        closed: !d.has('store_open'),
        metered_closed: !d.has('metered_open'),
        plans: ids('plans'),
        metered: ids('metered'),
      }
      if (
        ((!data.store.metered_closed && store.metered_closed) || (!data.store.closed && store.closed)) &&
        !window.confirm('确认关闭所选服务？请核对对现有用户的影响。')
      )
        return
      await request('/commerce/store', {key: op, store})
      close()
      notify('商店设置已保存')
      await refresh()
    },
  })
  for (const ol of document.querySelectorAll('#sheet [data-store-list]')) bindList(ol)
}

export function periodRow(p = {}) {
  return (
    <div className="fields" data-period="">
      {input('附加周期（天）', 'period_days', p.days ?? '', {
        required: true,
        type: 'number',
        min: '1',
        max: '3650',
      })}
      {select(
        '周期定价',
        'period_kind',
        [
          ['fixed', '固定售价'],
          ['ratio', '按天数折算后打折'],
        ],
        p.discount_bps ? 'ratio' : 'fixed',
      )}
      {input('周期售价（元）', 'period_price', p.price == null ? '' : (p.price / 100).toFixed(2), {
        type: 'number',
        min: '0',
        max: '1000000000',
        step: '0.01',
      })}
      {input(
        '实付比例（%）',
        'period_rate',
        (p.discount_bps ?? 9000) / 100,
        {type: 'number', min: '0.01', max: '100', step: '0.01'},
        '如 85 表示八五折。',
      )}
      <output aria-live="polite"></output>
      {button('biz-remove-period', '移除此周期', 'close', 'small plain')}
    </div>
  )
}
export function updatePeriods(form) {
  const e = form.elements
  for (const row of form.querySelectorAll('[data-period]')) {
    const fixed = $('[name=period_price]', row),
      ratio = $('[name=period_rate]', row)
    const discount = $('[name=period_kind]', row).value === 'ratio'
    fixed.closest('label').hidden = discount
    fixed.required = !discount
    fixed.readOnly = discount
    ratio.closest('label').hidden = !discount
    ratio.required = discount
    ratio.readOnly = !discount
    const price = discount
      ? ratioPrice(e.price.value, e.days.value, $('[name=period_days]', row).value, ratio.value)
      : cents(fixed.value)
    $('output', row).textContent = discount && price > 0 ? '折后每期 ' + money(price) : ''
  }
}
function ratioPrice(price, days, period, ratio) {
  if (
    !price ||
    !Number.isInteger(+period) ||
    +period <= 0 ||
    !Number.isInteger(+days) ||
    +days <= 0 ||
    !Number.isSafeInteger(cents(price)) ||
    !Number.isSafeInteger(cents(ratio))
  )
    return 0
  const div = BigInt(+days) * 10000n
  return Number((BigInt(cents(price)) * BigInt(+period) * BigInt(cents(ratio)) + div / 2n) / div)
}
export function readPeriods(d) {
  const prices = d.getAll('period_price'),
    rates = d.getAll('period_rate'),
    modes = d.getAll('period_kind')
  return d.getAll('period_days').map((days, i) => {
    if (modes[i] === 'fixed') return {days: +days, price: cents(prices[i])}
    const price = ratioPrice(d.get('price'), d.get('days'), days, rates[i])
    if (price < 1 || price > 100000000000) throw new Error('折后周期价不足一分或超过上限，请改用固定价。')
    return {days: +days, price, discount_bps: cents(rates[i])}
  })
}

export function contractEditor(data, ref, archive, refresh) {
  const [account, plan] = ref.split('/'),
    s = data.subscriptions.find(v => v.account === account && v.plan === plan)
  const p = data.plans.find(v => v.id === plan)?.body
  if (!s || !p || (!archive && !s.contract)) throw new Error('请刷新后再核对订阅。')
  const c = s.contract,
    t = c?.terms,
    op = key()
  const body = archive ? (
    notice(
      '归档会从双方的订阅列表移除这份记录。到期线路将先停用，未完成订单或绑定的自助规则会阻止归档。订单、流水和防回退记录保留。',
      'warn',
    )
  ) : (
    <>
      {' '}
      <div className="fields">
        {input(
          '基础流量（字节）',
          'contract_bytes',
          c.quota_bytes,
          {type: 'number', min: '0', max: '9007199254740991', step: '1', required: true},
          '0 不限，已有加量另计。',
        )}
        {s.selfservice &&
          input(
            '规则名额',
            'contract_limit',
            c.limit,
            {type: 'number', min: '0', max: '5000', required: true},
            '0 不限。',
          )}
        {s.selfservice &&
          input(
            '连续保留端口数',
            'contract_reserve',
            c.reserve,
            {type: 'number', min: '0', max: '65535', required: true},
            '0 实时分配。',
          )}
        {input(
          '默认周期续费价（元）',
          'contract_price',
          t.price == null ? '' : (t.price / 100).toFixed(2),
          {type: 'number', min: '0', max: '1000000000', step: '0.01'},
          '留空跟随套餐（当前 ' +
            money(c.plan_price) +
            ' / ' +
            c.days +
            ' 天）。折扣周期随之重算，固定周期价不变。',
        )}
        {select('订阅期限', 'contract_time', [
          ['keep', '保持原期'],
          ['extend', '延期'],
          ['date', '指定到期日'],
          ['permanent', '永久有效'],
        ])}
        {input(
          '延期天数',
          'contract_extend',
          30,
          {type: 'number', min: '1', max: '3650', step: '1'},
          '从现在和原期限中较晚的时间起算。',
        )}
        {input('到期时间（本地时区）', 'contract_expires', '', {type: 'datetime-local', step: '1'})}
      </div>
      {check('允许自行续费', 'contract_renew', !t.no_renew, '仍须符合套餐上架和续费条件。')}
      {check('允许余额自动续费', 'contract_auto', !t.no_auto, '改约后清除原扣款授权，需用户重新开启。')}
      {check(
        '允许后续套餐同步覆盖本份资源',
        'contract_sync',
        false,
        '独立修改资源后默认保留本份权益。启用此项仅影响以后发起的同步。',
      )}
      {notice('不扣款，不重置已用流量。规则、端口或额度冲突时拒绝变更，节点下发失败后保留原合同。')}
    </>
  )
  open({
    title: archive ? '归档订阅' : '修改单份合同',
    wide: !archive,
    apply: archive ? '确认归档' : '确认改约',
    body: (
      <>
        {' '}
        {details([
          ['账户', person(data, account)],
          ['套餐', p.name],
          ['原到期时间', when(s.expires)],
        ])}
        {body}
        {input('变更原因', 'contract_note', '', {required: true, maxLength: '160'})}
        {check('已核对账户、订阅和变更影响', 'contract_confirm', false)}
      </>
    ),
    confirm: async d => {
      if (!d.has('contract_confirm')) throw new Error('请先核对并确认。')
      const cmd = {
        key: op,
        account,
        plan,
        plan_version: p.version || 0,
        subscription_version: s.version,
        confirm: true,
        archive,
        note: d.get('contract_note').trim(),
      }
      if (!archive) {
        cmd.no_renew = !d.has('contract_renew')
        cmd.no_auto = !d.has('contract_auto')
        cmd.allow_sync = d.has('contract_sync')
        if (d.get('contract_price') === '') cmd.reset_price = true
        else cmd.price = cents(d.get('contract_price'))
        cmd.quota_bytes = Number(d.get('contract_bytes'))
        if (s.selfservice) {
          cmd.limit = +d.get('contract_limit')
          cmd.reserve = +d.get('contract_reserve')
        }
        const mode = d.get('contract_time')
        if (mode === 'permanent') cmd.permanent = true
        if (mode === 'date') cmd.expires = Math.floor(new Date(d.get('contract_expires')).getTime() / 1000)
        if (mode === 'extend') cmd.extend_days = +d.get('contract_extend')
      }
      const result = await request('/commerce/contract', cmd)
      close()
      notify(
        result.state === 'pending'
          ? '已提交，请等待节点确认'
          : result.state === 'failed'
            ? '下发失败，已回退'
            : '订阅已更新',
      )
      await refresh()
    },
  })
  if (archive) return
  const e = $('#sheet form').elements
  e.contract_time.onchange = () => {
    for (const [field, mode] of [
      [e.contract_extend, 'extend'],
      [e.contract_expires, 'date'],
    ]) {
      field.disabled = field.closest('label').hidden = e.contract_time.value !== mode
      field.required = !field.disabled
    }
  }
  e.contract_time.onchange()
}
