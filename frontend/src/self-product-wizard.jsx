import {mountRegion} from './react-root.js'
import {$, $$, input, check, select, options, notice} from './ui.js'
import {t} from './i18n.js'

// Keep publication on the ordinary plan form, including its catalog
// revision, pricing, sales controls, review step and server validation.
export function wizardFields(catalog = {}) {
  const templates = (catalog.templates || [])
    .map((v, i) => [String(i), v])
    .filter(
      ([, v]) =>
        !['iptables', 'nftables', 'external'].includes(v.driver) &&
        !v.external_profile &&
        (!v.wireguard || v.driver === 'gost') &&
        !v.paths?.some(p => p.mapping) &&
        !v.policy?.probe_seconds &&
        !v.policy?.exits?.some(id => id.startsWith('@')),
    )
    .map(([i, v]) => [i, v.name + ' · ' + v.protocol.toUpperCase()])
  const n = (label, name, value, min = 1, max = 65535) =>
    input(label, 'quick_' + name, value, {type: 'number', min: min, max: max, required: true, step: '1'})
  return (
    <>
      {' '}
      <details data-self-wizard="" className="fold">
        <summary>自助转发套餐快捷向导</summary>
        {!templates.length ? (
          notice(t('请先创建支持自定义落地和到期停用的线路模板。'), 'warn')
        ) : (
          <fieldset disabled className="self-wizard-fields">
            <h3 data-i18n="">1 · 选择线路和公开别名</h3>
            <div className="fields">
              {select('线路模板', 'quick_template', templates)}
              {input(
                '公开别名',
                'quick_label',
                '',
                {required: true, maxLength: '60'},
                '请勿填写内部地址、主机编号或密钥。',
              )}
              {select('协议', 'quick_protocol', [])}
            </div>
            <small data-self-paths=""></small>
            <h3 data-i18n="">2 · 设置入口和目标范围</h3>
            <div className="fields">
              {n('起始端口', 'first', 20000)}
              {n('结束端口', 'last', 20999)}
              {n('规则上限（含已停用）', 'limit', 5, 0, 5000)}
              {n('连续保留端口数', 'reserve', 0, 0)}
              {select('入口分配', 'quick_mode', [
                ['random', t('仅随机')],
                ['auto', t('仅自动首个')],
                ['either', t('自动或随机')],
              ])}
              {select('允许的目标地址', 'quick_policy', [
                ['allow', t('仅明确允许的 IP 或 CIDR')],
                ['public', t('安全策略允许的公网 IP')],
              ])}
              {input(
                '允许的 IP 或 CIDR',
                'quick_addresses',
                '',
                {required: true},
                '多个地址用英文逗号分隔。',
              )}
              {input('目标端口范围', 'quick_ports', '443,8443', {required: true, maxLength: '2048'})}
            </div>
            <small data-i18n="">
              规则上限为 0 表示不限条数。连续保留为 0 表示实时分配。默认禁止域名和手动选号。
            </small>
            <h3 data-i18n="">3 · 选择购买范围</h3>
            {check(
              '所有已登录用户均可购买',
              'quick_public',
              true,
              '购买即发放权益，无须逐户授权。创建规则时才开放监听。',
            )}
            <small data-i18n="">
              应用会替换当前自助授权设置，并开启商店展示和新购。请继续核对价格、期限、库存、流量和速率。
            </small>
            <small className="self-reasons" role="alert"></small>
            <button type="button" className="btn" data-self-fill="">
              {t('填入套餐并继续核对')}
            </button>
          </fieldset>
        )}
      </details>
      <small role="status" data-self-filled=""></small>
    </>
  )
}

export function bindWizard(form, catalog) {
  const box = $('[data-self-wizard]', form),
    scope = box?.querySelector('fieldset')
  if (!scope) return
  const field = k => form.elements.namedItem(k)
  const quick = k => field('quick_' + k)
  const alias = i => field('sp_templatesRef' + i)
  const error = $('[role=alert]', scope)
  const change = input => input.dispatchEvent(new Event('change', {bubbles: true}))
  function updateTemplate() {
    const i = quick('template').value
    const template = catalog.templates[i]
    const allowed = template.protocol === 'both' ? ['tcp', 'udp', 'both'] : [template.protocol]
    mountRegion(
      quick('protocol'),
      options(allowed.map(p => [p, p === 'both' ? 'TCP + UDP' : p.toUpperCase()])),
    )
    $('[data-self-paths]', scope).textContent =
      t('入口数量') +
      ' ' +
      (template.paths?.length || 0) +
      ' · ' +
      t(template.meter ? '已开启入口计量' : '未开启入口计量，不能配置定额流量')
  }
  function updateTarget() {
    const allow = quick('policy').value === 'allow'
    quick('addresses').disabled = !allow
    quick('addresses').closest('label').hidden = !allow
  }
  function sync() {
    scope.disabled = !box.open
    if (box.open) updateTarget()
  }
  box.addEventListener('toggle', sync)
  quick('template').onchange = updateTemplate
  quick('policy').onchange = updateTarget
  updateTemplate()
  $('[data-self-fill]', scope).onclick = () => {
    error.textContent = ''
    if ($$('input,select', scope).some(input => !input.reportValidity())) return
    const i = quick('template').value
    if (!alias(i) || !quick('label').value.trim()) {
      error.textContent = t('请核对模板与公开别名。')
      return
    }
    if (
      +quick('first').value > +quick('last').value ||
      +quick('reserve').value > +quick('last').value - quick('first').value + 1
    ) {
      error.textContent = t('连续保留端口数超出入口范围。')
      return
    }
    const grant = $('[data-self-prefix="sp_"]', form)
    for (const input of $$('input[type=checkbox]', grant)) input.checked = false
    for (const input of $$('[name^=sp_narrow]', grant)) input.value = ''
    $('[name=sp_templates][value="' + i + '"]', grant).checked = true
    field('sp_templates' + i).value = quick('label').value.trim()
    field('sp_allow_' + quick('protocol').value).checked = true
    field('sp_destination_mode').value = 'custom'
    field('sp_address_mode').value = quick('policy').value
    field('sp_addresses').value = quick('addresses').disabled ? '' : quick('addresses').value
    field('sp_target_ports').value = quick('ports').value
    field('sp_domains').value = ''
    field('sp_max_targets').value = 1
    for (const k of ['limit', 'first', 'last']) field('sp_' + k).value = quick(k).value
    field('self_product_reserve').value = quick('reserve').value
    field('sp_auto').checked = quick('mode').value !== 'random'
    field('sp_random').checked = quick('mode').value !== 'auto'
    field('public').checked = quick('public').checked
    field('sale_new').checked = field('sale_store').checked = true
    field('self_product_type').value = 'selfservice'
    change(field('self_product_type'))
    box.open = false
    sync()
    $('[data-self-filled]', form).textContent = t('已填入自助权益，请核对下方配置后发布。')
    field('price').focus()
  }
}
