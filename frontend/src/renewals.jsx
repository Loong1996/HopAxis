import {mountRegion} from './react-root.js'
import {t as tr} from './i18n.js'
import {rewardHistory, rewardDescription, rewardPolicy} from './commerce-checkin.js'
import {$, button, details, input, select, notice, size, status} from './ui.js'
import {request, commerceError} from './commerce-request.js'
import {open, close, notify} from './sheet.js'
import {money, key, when, row, empty, product} from './commerce-view.js'

function packHistory(data, items = []) {
  if (!items.length) return ''
  const labels = {
    completed: '已发放',
    pending: '处理中',
    failed: '已回退',
    inactive: '订阅已到期',
    expired: '已失效',
    stopped: '订阅已停用',
  }
  return (
    <section id="pack-history">
      <h3>流量包与补量记录</h3>
      {notice('按实际计量先用基础额度，再用最早到期的独立加量。每入口显示上报余量中的最小值。')}
      {items.map(v =>
        row(
          <>
            {' '}
            {product(data, v.plan)}
            {' · '}
            {v.admin ? '管理员补流量' : '购买流量包'}{' '}
            {status(labels[v.state] || v.state, v.state === 'completed' ? 'ok' : 'muted')}
          </>,
          <>
            {' '}
            {when(v.at)}
            {' · '}
            {size(v.bytes)}
            {' · '}
            {v.shared ? '共享' : '每入口'}
            {' · '}
            {v.order.slice(0, 10)}
            <br />
            {'截止 '}
            {when(v.expires)}
            {!v.validity ? '（提前续期失效）' : ''}
            {v.remaining != null && (
              <>
                {' '}
                {' · 剩余 '}
                {size(v.remaining)}
              </>
            )}
            {v.unconfirmed > 0 && (
              <>
                {' '}
                {' · 暂未确认 '}
                {size(v.unconfirmed)}
              </>
            )}
            {v.pending && <> {' · 等待入口更新'}</>}
          </>,
        ),
      )}
    </section>
  )
}
let current
export function view() {
  return (
    <div id="portal-renewals">
      <p role="status" data-i18n="">
        正在读取续费选项…
      </p>
    </div>
  )
}
export async function mount(data, refresh) {
  const box = $('#portal-renewals')
  if (!box) return
  const account = data.accounts[0]
  try {
    const result = await request('/portal/renewals')
    if (!box.isConnected) return
    if (result.account !== account.id)
      throw Object.assign(new Error(tr('账户已变更，请重新登录。')), {status: 401})
    const today = result.checkin
    current = {account, refresh, items: result.subscriptions, today}
    const checkinStatus = {
      pending: '签到赠量正在下发，请等待节点确认。',
      completed: '今日签到赠量已到账。',
      failed: '上次签到已回退，今天仍可重新领取。',
    }
    mountRegion(
      box,
      <>
        {' '}
        {today &&
          notice(
            <>
              {' '}
              {today.day} <span data-i18n="">（北京时间） ·</span>{' '}
              <span data-i18n="">
                {checkinStatus[today.state] || '每个账户每天可选一个套餐签到，免费领取一次流量。'}
              </span>
            </>,
          )}
        {current.items.map(p => {
          const r = p.rule,
            options = packOptions(p),
            reward = p.checkin_reward_bytes ?? r.checkin_bytes
          const confirmed = today?.plan === p.plan && today.granted_bytes
          const weighted = !!r.checkin_tiers?.length
          const multi = options.length > 1 || options[0]?.max_quantity > 1
          const pending = data.orders.some(o => o.plan === p.plan && o.state === 'pending')
          return row(
            <>
              {' '}
              {p.name}
              {'　'}
              {r.auto && status(p.active ? '已开启自动续费' : '自动续费关闭', p.active ? 'ok' : 'muted')}
            </>,
            <>
              {' '}
              {when(p.expires)} <span data-i18n="">到期</span>
              {p.quota > 0 && (
                <>
                  {' '}
                  <span data-i18n="">{p.shared ? '· 共享基础额度' : '· 每入口额度'}</span> {size(p.quota)}
                </>
              )}
              {p.added_bytes > 0 && (
                <>
                  {' '}
                  <br />
                  <span data-i18n="">本期已加</span> {size(p.added_bytes)}
                  {' · '}
                  <span data-i18n="">{p.shared ? '共享' : '每入口'}</span>
                  {' · '}
                  <span data-i18n="">随本期结束或续期失效</span>
                </>
              )}
              {r.auto && (
                <>
                  {' '}
                  <br />
                  {money(p.price)}
                  {' / '}
                  {p.days}
                  {' 天，提前 6 小时内尝试续费'}
                </>
              )}
              {r.checkin_bytes > 0 && !reward && (
                <>
                  {' '}
                  <br />
                  签到活动已结束
                </>
              )}
              {weighted && p.checkin_active && (
                <>
                  {' '}
                  <br />
                  {rewardDescription(p)}
                  {' · '}
                  {rewardPolicy(p)}
                </>
              )}
              {weighted && !p.checkin_active && (
                <>
                  {' '}
                  <br />
                  <span data-i18n="">当前不在签到活动期</span>
                </>
              )}
              {p.pack_blocked && (
                <>
                  {' '}
                  <br />
                  {commerceError(p.pack_blocked)}
                </>
              )}
              {p.checkin_blocked && (
                <>
                  {' '}
                  <br />
                  {commerceError(p.checkin_blocked)}
                </>
              )}
              {reward > 0 && (
                <>
                  {' '}
                  <br />
                  <span data-i18n="">签到赠</span> {size(confirmed || reward)}
                  {' / '}
                  <span data-i18n="">{p.shared ? '共享' : '入口'}</span>
                </>
              )}
              {(weighted || reward > 0) && r.checkin_end && (
                <>
                  {' '}
                  <span data-i18n="">· 截至</span> {r.checkin_end}
                </>
              )}
              {(weighted || reward > 0) && today?.plan === p.plan && today.state === 'completed' && (
                <>
                  {' '}
                  <span data-i18n="">· 今日已领取</span>
                </>
              )}
              {p.checkin_active && today?.key && p.available && !p.checkin_allowed && !p.checkin_blocked && (
                <>
                  {' '}
                  <span data-i18n="">
                    {r.checkin_validity
                      ? '· 赠量将超过额度上限'
                      : '· 仅限到期前最后一个计量周期，且不能超过额度上限'}
                  </span>
                </>
              )}
              <span data-i18n="">
                {!p.available
                  ? ' · 暂不可购买'
                  : pending
                    ? ' · 等待订单结算'
                    : r.pack_bytes > 0 && !options.length
                      ? ' · 本期暂不可加量'
                      : ''}
              </span>
            </>,
            <>
              {' '}
              {!data.support &&
                r.auto &&
                (p.active || (p.available && !pending)) &&
                button('renewal-toggle', p.active ? '关闭自动续费' : '开启自动续费', '', 'small', p.plan)}
              {!data.support &&
                !pending &&
                options.length > 0 &&
                button(
                  'renewal-pack',
                  multi ? '选购流量包' : '加 ' + size(options[0].bytes) + ' · ' + money(options[0].price),
                  'add',
                  'small primary',
                  p.plan,
                )}
              {!data.support &&
                !pending &&
                p.checkin_allowed &&
                button(
                  'renewal-checkin',
                  weighted ? '签到领取' : '签到领 ' + size(reward),
                  'add',
                  'small',
                  p.plan,
                )}
            </>,
          )
        })}
        {!current.items.length && empty(tr('当前没有提供续费或加量选项的有效订阅。'))}
        {packHistory(data, result.pack_history)}
        {rewardHistory(data, result.checkin_history)}
      </>,
    )
  } catch (e) {
    if (!box.isConnected) return
    if (e.status === 401) throw e
    mountRegion(box, notice(e.message, 'warn'))
  }
}
function packOptions(p) {
  return (
    p.pack_options ??
    (p.rule.pack_bytes > 0 && p.pack_allowed
      ? [{bytes: p.rule.pack_bytes, price: p.rule.pack_price, max_quantity: 1}]
      : [])
  )
}
function choosePack(plan) {
  const ctx = current,
    p = ctx.items.find(item => item.plan === plan)
  if (!p) return
  const options = packOptions(p)
  if (!options.length) return
  if (options.length === 1 && options[0].max_quantity === 1) return confirmOrder(ctx, p, options[0])
  open({
    title: '选购流量包',
    apply: '核对订单',
    body: (
      <>
        {' '}
        {select(
          p.shared ? '共享流量 · 每份售价' : '每入口流量 · 每份售价',
          'pack_bytes',
          options.map(o => [
            o.bytes,
            size(o.bytes) + ' · ' + money(o.price) + '（最多 ' + o.max_quantity + ' 份）',
          ]),
          options[0].bytes,
        )}
        {input('购买份数', 'quantity', 1, {
          type: 'number',
          min: '1',
          max: options[0].max_quantity,
          step: '1',
          required: true,
        })}
        <div id="pack-total" role="status"></div>
      </>
    ),
    confirm: d => {
      const pack = options.find(o => o.bytes === Number(d.get('pack_bytes'))),
        qty = Number(d.get('quantity'))
      if (!pack || !Number.isInteger(qty) || qty < 1 || qty > pack.max_quantity)
        throw new Error(tr('请核对档位与购买份数。'))
      confirmOrder(ctx, p, pack, qty, true)
    },
  })
  const tier = $('#sheet [name=pack_bytes]'),
    count = $('#sheet [name=quantity]')
  function update() {
    const pack = options[tier.selectedIndex],
      qty = Number(count.value)
    count.max = pack.max_quantity
    $('#pack-total').textContent = count.validity.valid
      ? '合计 ' +
        money(pack.price * qty) +
        (p.shared ? ' · 共享增加 ' : ' · 每入口增加 ') +
        size(pack.bytes * qty)
      : '此档最多 ' + pack.max_quantity + ' 份'
  }
  tier.addEventListener('change', update)
  count.addEventListener('input', update)
  update()
}
function confirmOrder({account, refresh}, p, pack, qty = 1, push = false) {
  if (!p) return
  const plan = p.plan
  const action = pack ? 'pack' : p.active ? 'disable' : 'enable'
  const payload = {account: account.id, plan, action, expires: p.expires, version: p.rule.version}
  if (action === 'enable') payload.subscription_version = p.subscription_version
  if (pack) {
    payload.key = key()
    if (p.pack_options)
      Object.assign(payload, {
        pack_bytes: pack.bytes,
        quantity: qty,
        subscription_version: p.subscription_version,
        cycle_expires: p.cycle_expires,
      })
  }
  const label = pack ? '购买一次性流量包' : p.active ? '关闭自动续费' : '开启自动续费'
  open({
    push,
    title: label,
    apply: pack ? '确认使用余额' : label,
    body: (
      <>
        {' '}
        {details([
          ['账户', account.email],
          ['套餐', p.name],
          ['当前到期时间', when(p.expires)],
          ['可用余额', money(account.available_cents ?? account.cents)],
        ])}
        {push && details([['所选档位', size(pack.bytes) + ' · ' + money(pack.price) + ' × ' + qty + ' 份']])}
        {pack
          ? notice(
              '本次扣除 ' +
                money(pack.price * qty) +
                (p.shared ? '，共享增加 ' : '，每入口增加 ') +
                size(pack.bytes * qty) +
                '。加量截止 ' +
                when(p.cycle_expires || p.expires) +
                (p.cycle_expires < p.expires
                  ? '，续费不延长本批次。'
                  : '，提前续费或赠送延长有效期后失效。') +
                '停用不保留。下发失败并回退后退款。',
            )
          : p.active
            ? notice(<span data-i18n="">关闭后不再自动扣款，已提交的订单仍会结算。</span>)
            : notice(
                '每次到期前 6 小时内，自动从余额扣除 ' +
                  money(p.price) +
                  ' 续 ' +
                  p.days +
                  ' 天。余额不足会在到期前重试。续费后恢复套餐原额度，已用流量不清零。可随时关闭。',
              )}
      </>
    ),
    confirm: async () => {
      const result = await request('/portal/renewals', payload)
      close()
      notify(
        pack
          ? result.state === 'failed'
            ? '该订单已回退，请核对余额'
            : '已提交流量包订单，请在订单中查看结果'
          : '已更新续费设置',
      )
      await refresh()
    },
  })
}
function checkin(plan) {
  const {account, refresh, items, today} = current
  const p = items.find(item => item.plan === plan)
  if (!today?.key || !p?.checkin_allowed) return
  const payload = {
    account: account.id,
    plan,
    action: 'checkin',
    expires: p.expires,
    version: p.rule.version,
    subscription_version: p.subscription_version,
    key: today.key,
  }
  open({
    title: '签到赠流量',
    apply: '确认领取',
    body: (
      <>
        {' '}
        {details([
          ['账户', account.email],
          ['签到日（北京时间）', today.day],
          ['套餐', p.name],
          [p.shared ? '共享赠量' : '每入口赠量', rewardDescription(p)],
          ['当前到期时间', when(p.expires)],
        ])}
        {notice(
          <>
            {' '}
            <span data-i18n="">免费领取，今天不能再为其他套餐签到。</span>
            <br />
            {rewardPolicy(p)}
          </>,
        )}
      </>
    ),
    confirm: async () => {
      const result = await request('/portal/renewals', payload)
      close()
      notify(
        result.state === 'failed'
          ? '签到已回退，请刷新后重试'
          : result.state === 'completed'
            ? '今日签到赠量已到账'
            : '签到已提交，等待节点确认',
      )
      await refresh()
    },
  })
}
export const actions = {
  'renewal-toggle': id =>
    confirmOrder(
      current,
      current.items.find(p => p.plan === id),
    ),
  'renewal-pack': choosePack,
  'renewal-checkin': checkin,
}
export default {id: 'renewals', label: '续费与加量', view, mount, actions}
