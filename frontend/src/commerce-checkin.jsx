import {appendRegion} from './react-root.js'
import {$, button, input, select, notice, size, status} from './ui.js'
import {row, when, product} from './commerce-view.js'
import {t} from './i18n.js'

const unit = 1048576
const whole = {type: 'number', min: '0', max: '1000000', step: '1', required: true}
const numeric = {type: 'number', min: '0', step: 'any', required: true}
function tier(v = {}) {
  return (
    <div className="fields">
      {input('最少 (MiB)', 'tier_min', (v.min_bytes ?? unit) / unit, numeric)}
      {input('最多 (MiB)', 'tier_max', (v.max_bytes ?? unit) / unit, numeric)}
      {input('权重', 'tier_weight', v.weight ?? 1, whole)}
      {button('checkin-remove-tier', '移除此档', 'close', 'small plain')}
    </div>
  )
}
export const checkinAdminActions = {
  'checkin-add-tier': () => {
    const box = $('#checkin-tiers')
    if (box.childElementCount >= 16) throw new Error(t('签到最多设置 16 档。'))
    appendRegion(box, tier())
    $('input', box.lastElementChild).focus()
  },
  'checkin-remove-tier': (_, el) => el.closest('.fields').remove(),
}
export function checkinFields(r, shared) {
  return (
    <>
      {' '}
      <h3 data-i18n="">每日签到</h3>
      {notice(
        <span data-i18n="">
          {shared ? '此套餐按全部自助规则共享赠量。' : '此套餐按每个入口单独使用赠量。'}
        </span>,
      )}
      <div className="fields">
        {select(
          '奖励方式',
          'checkin_mode',
          [
            ['fixed', '固定或单区间'],
            ['weighted', '加权多档'],
          ],
          r.checkin_tiers?.length ? 'weighted' : 'fixed',
        )}
        {select(
          '赠量有效期',
          'checkin_validity',
          [
            ['', '沿用原规则'],
            ['cycle', '随本周期结束'],
            ['months', '领取后指定月数'],
          ],
          r.checkin_validity || '',
        )}
        {input('有效月数', 'checkin_months', r.checkin_months || 1, {
          type: 'number',
          step: '1',
          min: '1',
          max: '12',
          required: true,
        })}
      </div>
      <fieldset className="access-choices" data-flat-reward="">
        {input('每日签到赠量 (MiB)', 'checkin', (r.checkin_bytes || 0) / unit, numeric)}
        {input(
          '赠量上限 (MiB)',
          'checkin_max',
          (r.checkin_max_bytes || 0) / unit,
          numeric,
          '填 0 为固定赠量。上限不得低于每日赠量。',
        )}
      </fieldset>
      <fieldset data-weighted-reward="" className="checkin-weights">
        <legend data-i18n="">权重设置</legend>
        {notice(<span data-i18n="">抽中概率等于本档权重除以总权重。设为零时此档不参与抽取。</span>)}
        <div id="checkin-tiers">{(r.checkin_tiers?.length ? r.checkin_tiers : [{}]).map(tier)}</div>
        {button('checkin-add-tier', '添加奖励档位', 'add', 'small')}
      </fieldset>
      <div className="fields">
        {input('首个签到日（北京时间）', 'checkin_start', r.checkin_start || '', {type: 'date'})}
        {input(
          '最后可签到日（北京时间）',
          'checkin_end',
          r.checkin_end || '',
          {type: 'date'},
          '留空不限，不影响已领批次。',
        )}
      </div>
      {notice(
        <span data-i18n="">
          每账户按北京时间每天只可领一次。先用基础额度，再用最早到期的赠量。随周期结束时，赠量最迟在订阅到期或下次流量重置时失效。
        </span>,
      )}
      {notice(
        <span data-i18n="">
          独立期限需要入口升级。沿用原规则时，仅限到期前最后一个流量周期，续期或停用后失效。两项赠量填零即可关闭。
        </span>,
      )}
    </>
  )
}
export function bindRewards(form) {
  const e = form.elements
  if (!e.checkin_mode) return
  const sync = () => {
    const weighted = e.checkin_mode.value === 'weighted'
    const tiers = $('[data-weighted-reward]', form)
    const flat = $('[data-flat-reward]', form)
    tiers.disabled = tiers.hidden = !weighted
    flat.disabled = flat.hidden = weighted
    if (weighted && !e.checkin_validity.value) e.checkin_validity.value = 'cycle'
    e.checkin_validity.options[0].disabled = weighted
    const monthly = e.checkin_validity.value === 'months'
    e.checkin_months.disabled = e.checkin_months.closest('label').hidden = !monthly
  }
  form.addEventListener('change', sync)
  sync()
}
export function readRewards(d) {
  const amount = x => {
    const n = Number(x) * unit
    if (!Number.isSafeInteger(n) || n < 0) throw new Error(t('请填写可换算为整数个字节的签到赠量。'))
    return n
  }
  const checkin_bytes = amount(d.get('checkin')),
    checkin_max_bytes = amount(d.get('checkin_max'))
  const weighted = d.get('checkin_mode') === 'weighted'
  const v = weighted || checkin_bytes || checkin_max_bytes
  const checkin_validity = v ? d.get('checkin_validity') || '' : ''
  const result = {
    checkin_bytes,
    checkin_max_bytes,
    checkin_validity,
    checkin_start: v ? d.get('checkin_start') || '' : '',
    checkin_end: v ? d.get('checkin_end') || '' : '',
    checkin_months: checkin_validity === 'months' ? +d.get('checkin_months') : 0,
  }
  if (weighted) {
    const max = d.getAll('tier_max'),
      weights = d.getAll('tier_weight')
    result.checkin_tiers = d
      .getAll('tier_min')
      .map((item, i) => ({min_bytes: amount(item), max_bytes: amount(max[i]), weight: +weights[i]}))
    if (!result.checkin_tiers.some(t => t.weight)) throw new Error(t('至少一个签到档位的权重须大于 0。'))
  }
  return result
}
export function rewardDescription(p) {
  const r = p.rule,
    tiers = r.checkin_tiers
  if (!tiers?.length) return size(p.checkin_reward_bytes ?? r.checkin_bytes)
  const total = tiers.reduce((sum, x) => sum + x.weight, 0)
  return (
    <>
      {' '}
      <span data-i18n="">加权多档</span>
      {tiers
        .filter(x => x.weight)
        .map((v, index) => (
          <React.Fragment key={index}>
            {' '}
            <br />
            {size(v.min_bytes)}
            {v.max_bytes !== v.min_bytes ? ' – ' + size(v.max_bytes) : ''}
            {' · '}
            {v.weight}/{total}
          </React.Fragment>
        ))}
    </>
  )
}
export function rewardPolicy(p) {
  const rule = p.rule
  if (!rule.checkin_validity) return <span data-i18n="">赠量仅在本期有效，续期或停用后失效。</span>
  return (
    <>
      {' '}
      {rule.checkin_validity === 'months' ? (
        <>
          {' '}
          <span data-i18n="">独立有效月数</span> {rule.checkin_months}
        </>
      ) : (
        <span data-i18n="">随本周期结束</span>
      )}
      {'· '}
      <span data-i18n="">预计失效</span> {when(p.checkin_expires)}
      <br />
      <span data-i18n="">先用基础额度，再用最早到期的赠量。赠量不延长服务期限。</span>
    </>
  )
}
export function rewardHistory(data, items = []) {
  if (!items.length) return ''
  const labels = {
    completed: '已领取',
    pending: '处理中',
    failed: '已回退',
    inactive: '订阅已到期',
    expired: '赠量已到期',
    stopped: '订阅已停用',
  }
  return (
    <section id="checkin-history">
      <h3 data-i18n="">签到领取记录</h3>
      {notice(
        <span data-i18n="">
          签到按北京时间计日，列表时间为浏览器本地时间。固定套餐显示各入口中最低的剩余赠量。共享额度跨周期未确认的部分暂不重新分配。
        </span>,
      )}
      {items.map(v =>
        row(
          <>
            {' '}
            {product(data, v.plan)}
            {'　'}
            {status(labels[v.state] || v.state, v.state === 'completed' ? 'ok' : 'muted')}
          </>,
          <>
            {' '}
            {when(v.at)}
            {' · '}
            {size(v.bytes)}
            {' · '}
            <span data-i18n="">{v.shared ? '共享' : '每入口'}</span>
            {' · '}
            {v.order.slice(0, 10)}
            {v.validity ? (
              <>
                {' '}
                <br />
                <span data-i18n="">批次到期</span> {when(v.expires)}
              </>
            ) : (
              <>
                {' '}
                <br />
                <span data-i18n="">随本期结束或续期失效</span>
              </>
            )}
            {v.remaining != null && (
              <>
                {' '}
                {' · '}
                <span data-i18n="">剩余赠量</span> {size(v.remaining)}
              </>
            )}
            {v.unconfirmed > 0 && (
              <>
                {' '}
                {' · '}
                <span data-i18n="">暂未确认</span> {size(v.unconfirmed)}
              </>
            )}
            {v.pending && (
              <>
                {' '}
                {' · '}
                <span data-i18n="">等待入口更新</span>
              </>
            )}
          </>,
        ),
      )}
    </section>
  )
}
