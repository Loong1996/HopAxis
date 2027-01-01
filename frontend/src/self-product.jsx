import {attributeProps} from './react-root.js'
import {$, input, notice, size} from './ui.js'
import {wizardFields, bindWizard} from './self-product-wizard.js'
import {ui} from './state.js'
import {t} from './i18n.js'
import {grantFields, bindGrant, readGrant, modes, enumSelect} from './self-grant.js'

export function selfProductFields(plan = {}) {
  const data = plan.body || plan
  const self = data.selfservice
  const ix = self?.grant?.ix
  return (
    <div className="self-product">
      {enumSelect(
        '套餐类型',
        'self_product_type',
        [
          ['fixed', '固定线路订阅'],
          ['selfservice', '自助转发权益'],
          ['ix', '纯 IX 转发'],
        ],
        ix ? 'ix' : self ? 'selfservice' : 'fixed',
      )}
      {!data.id && wizardFields(ui.state?.catalog)}
      <fieldset className="self-product-scope" {...attributeProps(!self ? 'hidden disabled' : '')}>
        <fieldset className="ix-product-fields" hidden disabled>
          {notice(t('用户自备前置和落地。仅开放自管 IX 端口，绑定前置 IP 后才可建规则。'))}
          <div className="fields">
            {input('前置 IP 上限', 'ix_max_ips', ix?.max_ips ?? 2, {
              type: 'number',
              min: 1,
              max: 32,
              step: 1,
              required: true,
            })}
            {input(
              '换绑间隔（秒）',
              'ix_change_seconds',
              ix?.change_seconds ?? 3600,
              {type: 'number', min: 0, max: 2592000, step: 1, required: true},
              '0 表示不限制换绑频率。',
            )}
          </div>
          <small data-ix-eligibility="" hidden>
            {t('请先创建开启入口计量、使用静态来源列表的内置直连模板。')}
          </small>
        </fieldset>
        <div data-general-product="">
          {notice(
            t(
              '购买后获得自助名额。用户创建规则时才开放入口，默认速率与流量由各入口共享，可单独选择速率分配。',
            ),
          )}
        </div>
        {grantFields(self?.grant, ui.state?.catalog, 'sp_', true, self?.reserve || 0)}
      </fieldset>
    </div>
  )
}

export function bindSelfProduct(form = $('#sheet form')) {
  const mode = form?.querySelector('[name=self_product_type]')
  if (!mode) return
  const scope = $('.self-product-scope', form)
  const resync = bindGrant($('.self-grant', scope))
  const e = form.elements
  const section = $('.self-grant', scope)
  const control = $('.ix-product-fields', scope)
  const wizard = $('[data-self-wizard]', form)
  const templates = ui.state.catalog.templates
  const isIX = t =>
    t?.driver === 'native' &&
    t.meter &&
    t.allow?.length &&
    !t.access_group &&
    !t.transport &&
    !t.policy &&
    !t.exit_group &&
    !t.wireguard &&
    t.paths?.length &&
    t.paths.every(p => !p.hops?.length && !p.hop_candidates?.length && !p.mapping)
  let prevMode = e.sp_destination_mode.value
  const update = () => {
    const ix = mode.value === 'ix'
    const enabled = mode.value !== 'fixed'
    const wasIX = section.dataset.ix === 'true'
    if (wizard) {
      wizard.hidden = ix
      if (ix) {
        wizard.open = false
        const inputs = $('fieldset', wizard)
        if (inputs) inputs.disabled = true
      }
    }
    scope.disabled = scope.hidden = !enabled
    control.disabled = control.hidden = !ix
    $('[data-general-product]', scope).hidden = ix
    section.dataset.ix = String(ix)
    if (ix && !wasIX) {
      prevMode = e.sp_destination_mode.value
      e.sp_destination_mode.value = 'custom'
      if (!e.sp_auto.checked && !e.sp_random.checked && !e.sp_first.value) e.sp_auto.checked = true
    } else if (!ix && wasIX) e.sp_destination_mode.value = prevMode
    e.sp_destination_mode.closest('label').hidden = ix
    e.sp_allow_proxy.disabled = e.sp_allow_proxy.closest('label').hidden = ix
    let eligible = 0
    for (const field of scope.querySelectorAll('[name=sp_templates]')) {
      const ok = isIX(templates[field.value])
      if (ok) eligible++
      field.disabled = field.closest('.self-option').hidden = ix && !ok
    }
    $('[data-ix-eligibility]', scope).hidden = !!eligible
    for (const input of form.querySelectorAll('[name=template],[name=destination]')) {
      input.disabled = enabled
      const field = input.closest('label')
      if (field) field.hidden = enabled
    }
    if (enabled) resync()
  }
  bindWizard(form, ui.state?.catalog)
  mode.addEventListener('change', update)
  update()
}

export function readSelfProduct(form) {
  const d = form instanceof FormData ? form : new FormData(form)
  if (d.has('quick_template')) throw new Error(t('请先应用或收起快捷向导。'))
  if (!['selfservice', 'ix'].includes(d.get('self_product_type'))) return undefined
  const grant = readGrant(d, 'sp_', true),
    reserve = Number(d.get('self_product_reserve'))
  if (d.get('self_product_type') === 'ix')
    grant.ix = {max_ips: +d.get('ix_max_ips'), change_seconds: +d.get('ix_change_seconds')}
  if (reserve > grant.last - grant.first + 1) throw new Error(t('连续保留端口数超出入口范围。'))
  return {grant, reserve}
}

export function selfProductSummary(plan) {
  const product = (plan?.body || plan)?.selfservice
  if (!product) return ''
  const grant = product.grant || product
  const mode = modes.find(([value]) => value === grant.destination_mode)?.[1] || '仅固定落地'
  const resources = (grant.templates || []).map(v => (typeof v === 'string' ? v : v.label))
  const terms = product.grant ? plan.body || plan : product
  const limits = terms.limits
  const protocols = items =>
    (items || []).map(p => (p === 'both' ? 'TCP + UDP' : p.toUpperCase())).join(' / ')
  const caps = {total: '双向合计', upload: '上传', download: '下载', max: '较大方向'}
  const allowed = [
    grant.allow_proxy && 'PROXY',
    grant.allow_test && t('允许自测本人规则'),
    grant.allow_looking_glass && t('允许使用另行授权的网络测试台'),
  ].filter(Boolean)
  return (
    <div className="self-product-summary">
      <b>{t(grant.ix ? '纯 IX 转发' : '自助转发权益')}</b>
      {grant.ix && (
        <p>
          {t('前置 IP 上限')} {grant.ix.max_ips} · {t('换绑间隔（秒）')} {grant.ix.change_seconds} ·{' '}
          {t('前置和落地由用户提供')}
        </p>
      )}
      {' · '}
      {t(mode)}
      {' · '}
      <span data-i18n-skip="">{resources.join(' / ')}</span>
      <p>
        {t('规则名额')} {grant.limit || t('不限')}
        {' · '}
        {t('入口端口')} {grant.first}–{grant.last}
        {' ·'}
        {[grant.manual && t('手动'), grant.auto && t('自动'), grant.random && t('随机')]
          .filter(Boolean)
          .join(' / ')}
        {'· '}
        {t('连续保留端口数')} {product.reserve || 0}
        {' · '}
        {protocols(grant.protocols)}
      </p>
      {grant.destination_mode !== 'fixed' && (
        <p>
          {t('目标端口范围')} {grant.target_ports}
          {'· '}
          {grant.address_mode === 'group'
            ? t('仅限授权规则组内的公网 IP')
            : grant.address_mode === 'public'
              ? t('安全策略允许的公网 IP')
              : (grant.addresses || []).join(', ')}
          {!!grant.domains?.length && (
            <>
              {' '}
              {' · '}
              {grant.domains.join(', ')}
            </>
          )}
          {'· '}
          {t('每条规则最多目标数')} {grant.max_targets || 1}
        </p>
      )}
      {grant.restrictions?.map(r => (
        <small>
          {t('本模板的附加限制')}
          {' · '}
          <span data-i18n-skip="">{grant.templates.find(v => v.id === r.template)?.label || r.template}</span>
          {'· '}
          {[r.ports, ...(r.addresses || []), protocols(r.protocols)].filter(Boolean).join(' · ')}
        </small>
      ))}
      {!!(terms.up || terms.down) && (
        <p>
          {t(limits?.rate_mode === 'entry' ? '每入口限速' : '套餐总速率')}
          {' ↑ '}
          {terms.up || '∞'}
          {' ↓ '}
          {terms.down || '∞'}
          {' Mbit/s · '}
          {t(limits?.rate_mode === 'entry' ? '各入口分别执行' : '所有启用入口均分')}
        </p>
      )}
      {!!limits?.quota_bytes && (
        <p>
          {t('授权共享额度')} {size(limits.quota_bytes)}
          {' · '}
          {t(caps[limits.direction || 'total'])}
          {' × '}
          {(limits.multiplier_milli || 1000) / 1000}
        </p>
      )}
      {!!allowed.length && <small>{allowed.join(' · ')}</small>}
    </div>
  )
}
