import {mountRegion, appendRegion} from './react-root.js'
import {t as tr} from './i18n.js'
import {checkinAdminActions, checkinFields, bindRewards, readRewards} from './commerce-checkin.js'
import {$, button, check, input, notice, size, status, title, details, select} from './ui.js'
import {request} from './commerce-request.js'
import {open, close, notify, ask} from './sheet.js'
import {money, cents, row, empty, key, person, when} from './commerce-view.js'

let plans = []
function view() {
  return (
    <>
      {' '}
      {title('续费与加量', '按套餐设置自动续费、付费加量和每日签到赠流量。')}
      <section id="renewal-rules" className="surface block biz-section">
        <p role="status" data-i18n="">
          正在读取套餐…
        </p>
      </section>
    </>
  )
}
async function mount() {
  const box = $('#renewal-rules')
  if (!box) return
  const rows = await request('/commerce/renewals')
  if (!box.isConnected) return
  plans = rows
  mountRegion(
    box,
    <>
      {' '}
      {rows.map(({id, name, enabled, price, days, rule: r}) =>
        row(
          <>
            {' '}
            {name}
            {'　'}
            {!enabled
              ? status('已停售', 'warn')
              : status(r.auto ? '允许自动续费' : '自动续费关闭', r.auto ? 'ok' : 'muted')}
          </>,
          money(price) +
            ' / ' +
            days +
            ' 天 · ' +
            (r.pack_bytes
              ? '每包 ' +
                size(r.pack_bytes) +
                '，' +
                money(r.pack_price) +
                (r.packs?.length > 1 ? ' 等 ' + r.packs.length + ' 档' : '') +
                ' · 每单最多 ' +
                (r.pack_max_quantity || 1) +
                ' 份'
              : '未提供流量包') +
            (r.checkin_tiers?.length
              ? ' · 加权签到 ' + r.checkin_tiers.length + ' 档'
              : r.checkin_bytes
                ? ' · 签到赠 ' +
                  size(r.checkin_bytes) +
                  (r.checkin_max_bytes ? ' 至 ' + size(r.checkin_max_bytes) : '') +
                  (r.checkin_end ? ' · 截至 ' + r.checkin_end : '')
                : ''),
          button('renewal-settings', '设置', 'settings', 'small', id),
        ),
      )}
      {!rows.length && empty(tr('请先在「用户与套餐」创建套餐。'))}
    </>,
  )
}
export async function grantTraffic(data, ref, refresh) {
  const [account, plan] = ref.split('/')
  const targets = (await request('/commerce/renewals/grant?' + new URLSearchParams({account}))).filter(
    s => !plan || s.plan === plan,
  )
  if (!targets.length) throw new Error(tr('没有可补量的有效定额订阅。请核对订阅状态、套餐资源和计量方式。'))
  const id = key()
  open({
    title: '一次性补流量',
    apply: '核对补量',
    body: (
      <>
        {' '}
        {details([['账户', person(data, account)]])}
        {select(
          '原订阅',
          'plan',
          targets.map(s => [s.plan, s.name + ' · ' + s.service]),
          targets.length === 1 ? targets[0].plan : undefined,
        )}
        <div id="grant-target" role="status"></div>
        <div className="fields">
          {input('追加数量', 'amount', 1, {type: 'number', min: '1', step: '1', required: true})}
          {select(
            '单位',
            'unit',
            [
              [1, '字节'],
              [1048576, 'MiB'],
              [1073741824, 'GiB'],
            ],
            1048576,
          )}
        </div>
        {input(
          '管理员备注',
          'note',
          '',
          {required: true, maxLength: '160'},
          '只在管理端订单显示，请勿填写敏感信息。',
        )}
        {notice('不扣款、不延长订阅。到期失效，停用不保留。下发失败会自动回退。')}
      </>
    ),
    confirm: d => {
      const target = targets.find(v => v.plan === d.get('plan')),
        bytes = Number(d.get('amount')) * Number(d.get('unit')),
        note = d.get('note').trim()
      if (!target || !Number.isSafeInteger(bytes) || bytes < 1 || bytes > target.maximum || !note)
        throw new Error(tr('请核对补量字节数、订阅和备注。'))
      const payload = {
        account,
        plan: target.plan,
        key: id,
        bytes,
        note,
        confirm: true,
        cycle_expires: target.cycle_expires,
        subscription_version: target.subscription_version,
      }
      ask(
        '确认补流量',
        details([
          ['账户', person(data, account)],
          ['套餐', target.name],
          ['原订阅', target.service],
          [target.shared ? '共享补量' : '每入口补量', bytes + ' 字节'],
          ['本期截止', when(target.cycle_expires)],
          ['备注', note],
        ]),
        '确认补量',
        async () => {
          const result = await request('/commerce/renewals/grant', payload)
          close()
          notify(
            result.state === 'completed'
              ? '补量已到账'
              : result.state === 'failed'
                ? '补量已回退，请核对订单'
                : '补量已提交，等待下发',
          )
          await refresh()
        },
      )
    },
  })
  const selectPlan = $('#sheet [name=plan]')
  const showTarget = () => {
    const t = targets[selectPlan.selectedIndex]
    mountRegion(
      $('#grant-target'),
      details([
        ['原订阅到期', when(t.expires)],
        ['本期补量截止', when(t.cycle_expires)],
        ['计量范围', t.shared ? '共享额度' : '每入口'],
      ]),
    )
  }
  selectPlan.addEventListener('change', showTarget)
  showTarget()
}

function tier(pack = {bytes: 0, price: 0}) {
  return (
    <div className="fields">
      {input('附加档每入口加量（MiB）', 'extra_bytes', pack.bytes / 1048576, {
        type: 'number',
        step: 'any',
        min: '0',
        required: true,
      })}
      {input('附加档每包售价（元）', 'extra_price', (pack.price / 100).toFixed(2), {
        type: 'number',
        min: '0',
        step: '0.01',
        required: true,
      })}
    </div>
  )
}
function addTier() {
  const box = $('#pack-tiers')
  if (box.childElementCount >= 19) throw new Error(tr('最多可设置 20 档流量包。'))
  appendRegion(box, tier())
  $('input', box.lastElementChild).focus()
}
function edit(id) {
  const p = plans.find(p => p.id === id)
  if (!p) return
  const r = p.rule
  open({
    title: p.name,
    apply: '保存套餐选项',
    body: (
      <>
        {' '}
        {p.price > 0 &&
          check(
            '允许用户开启余额自动续费',
            'auto',
            r.auto,
            '到期前 6 小时内按原价 ' +
              money(p.price) +
              ' 续 ' +
              p.days +
              ' 天。关闭许可将清除该套餐已有授权。',
          )}
        {p.quota > 0 ? (
          <>
            {' '}
            <div className="fields">
              {input('每入口加量（MiB）', 'pack', r.pack_bytes / 1048576, {
                type: 'number',
                step: 'any',
                min: '0',
                required: true,
              })}
              {input('每包售价（元）', 'price', (r.pack_price / 100).toFixed(2), {
                type: 'number',
                min: '0',
                step: '0.01',
                required: true,
              })}
            </div>
            <div id="pack-tiers">{r.packs?.slice(1).map(tier)}</div>
            {button('renewal-tier', '新增档位', 'add', 'small')}
            {notice(
              <span data-i18n="">
                最多设置 20 档。加量在本期截止或订阅到期时失效。首档供旧客户端购买。每档容量须不同，两项都填 0
                可删除该档。
              </span>,
            )}
            {input('每单最多购买（份）', 'pack_max_quantity', r.pack_max_quantity || 1, {
              type: 'number',
              step: '1',
              min: '1',
              max: '100',
              required: true,
            })}
            {checkinFields(r, p.selfservice)}
          </>
        ) : (
          notice(<span data-i18n="">不限流量套餐不支持流量包或签到赠流量。</span>)
        )}
        {!p.price && !p.quota && notice(<span data-i18n="">此套餐没有可启用的选项。</span>)}
      </>
    ),
    confirm: async d => {
      const prices = [d.get('price'), ...d.getAll('extra_price')]
      const packs = [d.get('pack'), ...d.getAll('extra_bytes')]
        .map((v, i) => {
          const bytes = Number(v) * 1048576,
            price = cents(prices[i])
          if (
            !Number.isSafeInteger(bytes) ||
            bytes < 0 ||
            !Number.isSafeInteger(price) ||
            price < 0 ||
            !!bytes !== !!price
          )
            throw new Error(tr('请同时填写有效的加量和售价，或将两项都填 0。'))
          return {bytes, price}
        })
        .filter(p => p.bytes)
      await request('/commerce/renewals', {
        plan: id,
        version: r.version,
        auto: d.has('auto'),
        packs,
        pack_bytes: packs[0]?.bytes || 0,
        pack_price: packs[0]?.price || 0,
        pack_max_quantity: Number(d.get('pack_max_quantity')),
        ...readRewards(d),
      })
      close()
      notify(tr('已保存套餐选项'))
      await mount()
    },
  })
  bindRewards($('#sheet form'))
}
export default {
  id: 'renewals',
  label: '续费与加量',
  group: '账户与计费',
  icon: 'package',
  view,
  mount,
  actions: {...checkinAdminActions, 'renewal-settings': edit, 'renewal-tier': addTier},
}
