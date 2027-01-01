import {mountRegion, emptyRegion, appendRegion, textPart} from './react-root.js'
import {$, $$, input, select, button, tool, notice, makeID, list, icon} from './ui.js'
import {request} from './state.js'
import {open, back} from './sheet.js'
import {t} from './console-preferences.js'
import {provinceName, attribution} from './region-labels.js'
import './access-en.js'

const operators = {
  telecom: '中国电信',
  unicom: '中国联通',
  mobile: '中国移动',
  broadnet: '中国广电',
  cernet: '中国教育网',
}
export const carrier = id => t(operators[id] || id)
const countryLabels = new Map()
export function area(code) {
  if (code.startsWith('CN-')) return provinceName(code.slice(3))
  if (code === 'CN') return t('中国大陆')
  const lang = document.documentElement.lang || 'zh-CN'
  try {
    if (!countryLabels.has(lang)) countryLabels.set(lang, new Intl.DisplayNames([lang], {type: 'region'}))
    return countryLabels.get(lang).of(code) || code
  } catch {
    return code
  }
}
const actionText = action => t(action === 'allow' ? '允许' : '拒绝')
const defaultText = action => t(action === 'allow' ? '未匹配时允许' : '未匹配时拒绝')
const isDNS = s => !s.includes(':') && !s.includes('/') && /[a-z]/i.test(s)
export const domains = g => [
  ...new Set(
    g.rules.flatMap(r => (r.sources || []).filter(isDNS).map(s => s.toLowerCase().replace(/\.$/, ''))),
  ),
]
function describe(rule) {
  return [rule.sources, rule.regions?.map(area), rule.operators?.map(carrier), rule.asns?.map(n => 'AS' + n)]
    .filter(items => items?.length)
    .map(items => items.join('、'))
}
export function policyList(g) {
  return (
    <ol className="ac-sequence">
      {g.rules.map((r, i) => (
        <li key={i}>
          <span className="ac-num">{i + 1}</span>
          <span className={'ac-tag ' + textPart(r.action)}>{actionText(r.action)}</span>
          <div className="ac-conditions" data-i18n-skip="">
            {describe(r).map((condition, j) => (
              <React.Fragment key={j}>
                {' '}
                {j > 0 && <small>{t('并且')}</small>}
                <span>{condition}</span>
              </React.Fragment>
            ))}
            {r.note && <small className="ac-note">{r.note}</small>}
          </div>
        </li>
      ))}
      <li className="ac-end">
        {icon('down')}
        <b>{defaultText(g.default)}</b>
      </li>
    </ol>
  )
}
export function checkForm() {
  return (
    <div className="ac-try">
      <label className="field">
        <span>{t('测试来源 IP')}</span>
        <div className="ac-input-row">
          <input
            name="ac_sample"
            placeholder="IPv4 / IPv6"
            spellCheck="false"
            autoCapitalize="off"
            maxLength="64"
          />
          {button('ac-check', t('测试匹配'), 'search', 'small')}
        </div>
      </label>
      <div className="ac-result" aria-live="polite"></div>
    </div>
  )
}

async function trial(_, trigger) {
  const box = trigger.closest('.ac-try'),
    field = $('input', box)
  if (!field.value.trim()) {
    field.focus()
    throw new Error(t('请输入单个 IPv4 或 IPv6 地址'))
  }
  const form = trigger.closest('.sheet-form')
  const group = form ? readDraft(form) : box.accessGroup
  if (!group) return
  const result = $('.ac-result', box)
  result.textContent = t('正在匹配…')
  try {
    const d = await request('/access/check', {group, ip: field.value.trim()})
    if (!box.isConnected) return
    const geo = d.location,
      decision = d.result
    const labels = [
      geo.country && area(geo.country),
      geo.province && provinceName(geo.province),
      d.detail?.city,
      d.operator && carrier(d.operator),
      geo.asn && 'AS' + geo.asn,
      d.detail?.as_name,
    ].filter(Boolean)
    const hit = decision.rule ? t('命中规则') + ' ' + decision.rule : t('默认动作')
    mountRegion(
      result,
      <>
        {' '}
        <div className="ac-verdict">
          <span className={'ac-tag ' + textPart(decision.allow ? 'allow' : 'deny')}>
            {actionText(decision.allow ? 'allow' : 'deny')}
          </span>
          <b>{hit}</b>
          <span data-i18n-skip="">
            {d.ip}
            {' · '}
            {labels.join(' / ') || t('没有公网归属信息')}
          </span>
        </div>
        {decision.unresolved && notice(t('拒绝规则中的域名还没有可用记录，已保守拒绝。'), 'warn')}
        {domains(group).length > 0 && (
          <small>{t('使用已保存域名的当前地址。新域名在确认应用后才会解析。')}</small>
        )}
      </>,
    )
  } catch (error) {
    result.textContent = ''
    throw error
  }
}

function chip(key, value, label, on) {
  return (
    <label className="ac-chip">
      <input type="checkbox" name={key} defaultValue={value ?? ''} defaultChecked={!!on} />
      <span data-i18n-skip="">{label}</span>
    </label>
  )
}
function setRegions(el, values) {
  el.dataset.values = JSON.stringify(values)
  el.textContent = values.length ? values.map(area).join('、') : t('全部地区')
}
function editRegions(_, el) {
  const form = el.form
  const {countries, provinces} = form.acMeta
  const before = JSON.parse(el.dataset.values)
  const isChip = c => chip('ac_region', c, area(c), before.includes(c))
  const common = ['CN', 'HK', 'MO', 'TW', 'JP', 'SG', 'KR', 'US']
  const rest = countries
    .filter(c => !common.includes(c))
    .sort((a, b) => area(a).localeCompare(area(b), document.documentElement.lang))
  open({
    title: t('选择地域'),
    wide: true,
    push: true,
    apply: t('使用所选地域'),
    body: (
      <div className="ac-region">
        <div className="between">
          <small>{t('同一栏勾选多项时，匹配其中任意一项即可。')}</small>
          {button('ac-clear-regions', t('清空选择'), null, 'plain small')}
        </div>
        <div className="ac-chips">{common.filter(c => countries.includes(c)).map(isChip)}</div>
        <h3>{t('中国大陆省份')}</h3>
        <div className="ac-chips">{provinces.map(p => isChip('CN-' + p))}</div>
        <h3>{t('其他国家和地区')}</h3>
        {input(t('搜索国家或地区'), 'ac_search', '', {
          type: 'search',
          maxLength: '48',
          placeholder: t('名称或两位代码') ?? '',
        })}
        <div className="ac-chips ac-world">{rest.map(isChip)}</div>
        {attribution()}
      </div>
    ),
    confirm: data => {
      back()
      setRegions(el, data.getAll('ac_region'))
      changed(form)
    },
  })
  const panel = $('.ac-region')
  $('[name=ac_search]', panel).oninput = e => {
    const q = e.target.value.trim().toLowerCase()
    for (const label of $$('.ac-world label', panel)) {
      label.hidden =
        !label.textContent.toLowerCase().includes(q) && !$('input', label).value.toLowerCase().includes(q)
    }
  }
  panel.onchange = e => {
    const a = e.target
    if (!a.checked) return
    if (a.value === 'CN') $$('input[value^="CN-"]', panel).forEach(b => (b.checked = false))
    if (a.value.startsWith('CN-')) $('input[value="CN"]', panel).checked = false
  }
}
const ruleMarkup = (rule, expanded) => (
  <details className="ac-rule" open={!!expanded}>
    <summary>
      <span className="ac-num"></span>
      <span className="ac-tag"></span>
      <span className="ac-caption" data-i18n-skip=""></span>
      {icon('down')}
    </summary>
    <div className="ac-inner">
      <div className="ac-options">
        {select(
          t('动作'),
          'ac_action',
          [
            ['allow', t('允许')],
            ['deny', t('拒绝')],
          ],
          rule.action,
        )}
        {input(t('规则备注'), 'ac_note', rule.note || '', {maxLength: '80', placeholder: t('选填') ?? ''})}
        <div className="actions">
          {tool('ac-up', t('上移规则'), 'up')}
          {tool('ac-down', t('下移规则'), 'down')}
          {tool('ac-drop', t('删除规则'), 'trash', '', 'red')}
        </div>
      </div>
      <label className="field">
        <span>{t('IP、CIDR 或动态域名')}</span>
        <textarea
          name="ac_sources"
          rows="2"
          spellCheck="false"
          autoCapitalize="off"
          maxLength="65536"
          placeholder="home.example.org, 203.0.113.8, 2001:db8::/48"
        >
          {rule.sources?.join(', ')}
        </textarea>
        <small>{t('每行一个或用逗号分隔。域名按全部 A 和 AAAA 地址匹配。')}</small>
      </label>
      <div className="ac-pair">
        <div className="field">
          <span>{t('地域')}</span>
          <button type="button" data-do="ac-regions" className="ac-zone"></button>
        </div>
        {input('ASN', 'ac_asns', rule.asns?.map(x => 'AS' + x).join(', ') || '', {
          spellCheck: 'false',
          placeholder: 'AS4134, 4809',
          maxLength: '3500',
        })}
      </div>
      <div className="field">
        <span>{t('运营商')}</span>
        <div className="ac-chips">
          {Object.keys(operators).map(k => chip('ac_operators', k, carrier(k), rule.operators?.includes(k)))}
        </div>
      </div>
    </div>
  </details>
)
function values(box) {
  const asns = list($('[name=ac_asns]', box).value).map(raw => raw.replace(/^AS/i, ''))
  return {
    action: $('[name=ac_action]', box).value,
    note: $('[name=ac_note]', box).value.trim(),
    sources: list($('[name=ac_sources]', box).value),
    asns,
    operators: $$('[name=ac_operators]:checked', box).map(el => el.value),
    regions: JSON.parse($('[data-do=ac-regions]', box).dataset.values),
  }
}
function changed(form) {
  const result = $('.ac-result', form)
  if (result) emptyRegion(result)
  const rows = $$('.ac-rule', form)
  rows.forEach((box, i) => {
    const rule = values(box)
    $('.ac-num', box).textContent = i + 1
    const tag = $('.ac-tag', box)
    tag.className = 'ac-tag ' + rule.action
    tag.textContent = actionText(rule.action)
    $('.ac-caption', box).textContent = rule.note || describe(rule).join(' / ') || t('添加匹配条件')
    $('[data-do=ac-up]', box).disabled = i === 0
    $('[data-do=ac-down]', box).disabled = i === rows.length - 1
    $('[data-do=ac-drop]', box).disabled = rows.length === 1
  })
  $('[data-do=ac-add-rule]', form).disabled = rows.length >= 64
  $('.ac-fallback', form).hidden = form.elements.ac_default.value !== 'allow'
}
function insert(form, rule, expand) {
  const parent = $('.ac-rule-set', form)
  appendRegion(parent, ruleMarkup(rule, expand))
  const el = parent.lastElementChild
  setRegions($('[data-do=ac-regions]', el), rule.regions || [])
  return el
}
function add(_, el) {
  const form = el.form,
    box = insert(form, {action: 'allow'}, true)
  changed(form)
  $('[name=ac_sources]', box).focus()
}
function reorder(_, el) {
  const row = el.closest('.ac-rule'),
    form = el.form
  const action = el.dataset.do
  if (action === 'ac-drop') {
    if ($$('.ac-rule', form).length <= 1) return
    row.remove()
  } else if (action === 'ac-up' && row.previousElementSibling) row.previousElementSibling.before(row)
  else if (action === 'ac-down' && row.nextElementSibling) row.nextElementSibling.after(row)
  changed(form)
  if (row.isConnected) $('summary', row).focus()
}
function readDraft(form) {
  const name = form.elements.ac_name.value.trim()
  if (!name) throw new Error(t('请填写规则组名称。'))
  const rules = $$('.ac-rule', form).map(box => {
    const r = values(box)
    if (!describe(r).length) {
      box.open = true
      $('[name=ac_sources]', box).focus()
      throw new Error(t('请为每条规则添加匹配条件。'))
    }
    if (r.asns.some(n => !/^\d{1,10}$/.test(n) || Number(n) < 1 || Number(n) > 4294967294)) {
      box.open = true
      $('[name=ac_asns]', box).focus()
      throw new Error(t('ASN 需要填写数字或 AS 加数字。'))
    }
    return {...r, asns: r.asns.map(Number)}
  })
  return {id: form.dataset.acID, name, default: form.elements.ac_default.value, rules}
}

export function editPolicy(meta, group, title, apply, confirm, {push = false, message = null} = {}) {
  open({
    title,
    wide: true,
    push,
    apply,
    body: (
      <div className="ac-editor">
        {message}
        <div className="ac-pair">
          {input(t('规则组名称'), 'ac_name', group.name, {
            required: true,
            maxLength: '64',
            placeholder: t('例：自家宽带') ?? '',
          })}
          {select(
            t('未命中规则时'),
            'ac_default',
            [
              ['deny', t('拒绝其他来源')],
              ['allow', t('允许其他来源')],
            ],
            group.default,
          )}
        </div>
        <div className="ac-fallback">
          {notice(t('未命中的地址将被放行，包括未识别的地域或运营商。'), 'warn')}
        </div>
        <div className="between">
          <h3>{t('匹配顺序')}</h3>
          {button('ac-add-rule', t('添加规则'), 'add', 'small')}
        </div>
        <small>{t('从上到下，首条匹配即生效。不同栏同时满足，同一栏任选一项，空栏不限。')}</small>
        <div className="ac-rule-set"></div>
        {checkForm()}
        <small>
          {t('保存后每分钟解析。某个地址族失败时沿用该族最近一次成功结果，直至成功更新或手动清除。')}
        </small>
        {attribution()}
      </div>
    ),
    confirm: (_, form) => confirm(readDraft(form)),
  })
  const form = $('.sheet-form')
  form.dataset.acID = group.id || makeID('a')
  form.acMeta = meta
  group.rules.forEach((r, i) => insert(form, r, i === 0))
  changed(form)
  form.addEventListener('input', e => {
    if (e.target.name !== 'ac_sample') changed(form)
    else emptyRegion($('.ac-result', form))
  })
  form.addEventListener('change', () => changed(form))
}

export const ruleActions = {
  'ac-check': trial,
  'ac-regions': editRegions,
  'ac-add-rule': add,
  'ac-clear-regions': (_, el) => $$('[name=ac_region]', el.form).forEach(v => (v.checked = false)),
  'ac-up': reorder,
  'ac-down': reorder,
  'ac-drop': reorder,
}
