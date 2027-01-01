import {attributeProps} from './react-root.js'
import {$, input, notice, size} from './ui.js'
import {wizardFields, bindWizard} from './self-product-wizard.js'
import {ui} from './state.js'
import {t} from './i18n.js'
import {grantFields, bindGrant, readGrant, modes, enumSelect} from './self-grant.js'

export function selfProductFields(plan = {}) {
  const data = plan.body || plan
  const self = data.selfservice
  return (
    <div className="self-product">
      {!data.id && wizardFields(ui.state?.catalog)}
      {enumSelect(
        '套餐类型',
        'self_product_type',
        [
          ['fixed', '固定线路订阅'],
          ['selfservice', '自助转发权益'],
        ],
        self ? 'selfservice' : 'fixed',
      )}
      <fieldset className="self-product-scope" {...attributeProps(!self ? 'hidden disabled' : '')}>
        {notice(
          t('购买后获得自助名额。用户创建规则时才开放入口，默认速率与流量由各入口共享，可单独选择速率分配。'),
        )}
        {input(
          '连续保留端口数',
          'self_product_reserve',
          self?.reserve || 0,
          {type: 'number', min: '0', max: '65535', step: '1', required: true},
          '0 表示不承诺端口段。非零时在全部入口同时预留。',
        )}
        {grantFields(self?.grant, ui.state?.catalog, 'sp_', true)}
      </fieldset>
    </div>
  )
}

export function bindSelfProduct(form = $('#sheet form')) {
  const mode = form?.querySelector('[name=self_product_type]')
  if (!mode) return
  const scope = $('.self-product-scope', form)
  const resync = bindGrant($('.self-grant', scope))
  const update = () => {
    const enabled = mode.value === 'selfservice'
    scope.disabled = scope.hidden = !enabled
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
  if (d.get('self_product_type') !== 'selfservice') return undefined
  const grant = readGrant(d, 'sp_', true),
    reserve = Number(d.get('self_product_reserve'))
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
      <b>{t('自助转发权益')}</b>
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
