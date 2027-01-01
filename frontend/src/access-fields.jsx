import {attributeProps, textPart} from './react-root.js'
import {$, button, list, makeID} from './ui.js'
import {catalog} from './state.js'
import {t} from './console-preferences.js'
import './access-en.js'

export const accessGroups = (c = catalog()) => c?.access_groups || []
export const accessName = (item, c = catalog()) => {
  if (!item?.access_group) return item?.allow?.join('、') || '—'
  const group = accessGroups(c).find(g => g.id === item.access_group)
  return t('规则组') + ' · ' + (group?.name || item.access_group)
}
export function accessBroad(item, c = catalog()) {
  if (!item?.access_group) return !!item?.allow?.some(s => s.endsWith('/0'))
  const group = accessGroups(c).find(g => g.id === item.access_group)
  return (
    group?.default === 'allow' ||
    group?.rules?.some(r => r.action === 'allow' && r.sources?.some(s => s.endsWith('/0')))
  )
}
export function accessFields(item) {
  const selected = item.access_group
  const all =
    !selected &&
    item.allow?.includes('0.0.0.0/0') &&
    ((item.allow?.includes('::/0') && item.allow.length === 2) ||
      (['iptables', 'nftables', 'iptables-managed', 'nftables-managed'].includes(item.driver) &&
        item.allow.length === 1))
  return (
    <section className="ac-picker">
      <div className="between">
        <strong data-i18n="">入口访问策略</strong>
        {button('ac-inline', t('新建规则组'), 'add', 'plain small')}
      </div>
      <label className="field">
        <select
          name="access_choice"
          defaultValue={selected ? 'group:' + selected : all ? 'all' : 'manual'}
          aria-label={t('入口访问策略') ?? ''}
        >
          <option value="manual" data-i18n="">
            手动填写 IP、网段或域名
          </option>
          <option value="all" data-i18n="">
            允许所有来源
          </option>
          {accessGroups().map((g, index) => (
            <option key={index} value={'group:' + textPart(g.id)} data-i18n-skip="">
              {t('规则组')}
              {' · '}
              {g.name}
            </option>
          ))}
        </select>
      </label>
      <label className="field" data-ac-manual="" hidden={!!selected}>
        <span>允许访问入口的来源</span>
        <textarea
          name="allow"
          placeholder="203.0.113.8, 2001:db8::/48, home.example.org"
          rows="2"
          spellCheck="false"
          autoCapitalize="off"
          {...attributeProps(selected ? 'disabled' : 'required')}
        >
          {item.allow?.join(', ')}
        </textarea>
        <small>逗号或换行分隔。包含域名时自动建成可复用的白名单规则组。</small>
      </label>
      <small data-ac-pick-info=""></small>
    </section>
  )
}

export function updateAccess(form) {
  const pick = form.elements.access_choice
  if (!pick) return
  const manual = pick.value === 'manual'
  const field = form.elements.allow
  field.disabled = !manual
  field.required = manual
  $('[data-ac-manual]', form).hidden = !manual
  const group = accessGroups()
    .concat(form.accessDraft || [])
    .find(g => 'group:' + g.id === pick.value)
  const info = $('[data-ac-pick-info]', form)
  const kernel = ['iptables', 'nftables'].includes(form.elements.driver?.value)
  const label = group
    ? group.rules.length +
      ' ' +
      t('条规则') +
      ' · ' +
      t(group.default === 'allow' ? '未匹配时允许' : '未匹配时拒绝') +
      '。'
    : ''
  info.textContent =
    label + t(kernel ? '内核 NAT 只支持静态 IPv4 白名单。' : '仅限制客户端访问入口，IX 自动按上一跳授权。')
}

export function readAccess(form, data, draft) {
  const choice = data.get('access_choice') || 'manual'
  const bind = g => {
    if (!g) throw new Error(t('规则组已变化，请重新选择。'))
    if (!accessGroups(draft).some(v => v.id === g.id)) {
      draft.access_groups = [...accessGroups(draft), g]
    }
    return {access_group: g.id, allow: []}
  }
  if (choice.startsWith('group:')) {
    return bind(
      accessGroups(draft)
        .concat(form.accessDraft || [])
        .find(g => 'group:' + g.id === choice),
    )
  }
  if (choice === 'all')
    return {
      access_group: undefined,
      allow: ['iptables', 'nftables', 'iptables-managed', 'nftables-managed'].includes(data.get('driver'))
        ? ['0.0.0.0/0']
        : ['0.0.0.0/0', '::/0'],
    }
  const allow = list(String(data.get('allow') || ''))
  if (!allow.length) throw new Error(t('请填写允许的来源或选择规则组。'))
  if (allow.some(v => !v.includes(':') && !v.includes('/') && /[a-z]/i.test(v))) {
    const id = (form.dataset.acDraftID ||= makeID('a'))
    const base =
      Array.from((data.get('template_name') ?? data.get('name') ?? '').trim() || t('动态来源'))
        .slice(0, 40)
        .join('') +
      ' · ' +
      t('入口来源')
    const used = new Set(accessGroups(draft).map(g => g.name.toLowerCase()))
    let name = base
    for (let i = 2; used.has(name.toLowerCase()); i++) name = base + ' ' + i
    return bind({id, name, default: 'deny', rules: [{action: 'allow', sources: allow}]})
  }
  return {access_group: undefined, allow}
}
