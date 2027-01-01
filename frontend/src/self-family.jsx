import {$, select} from './ui.js'
import {t} from './i18n.js'

const keys = ['listen_family', 'target_family']
export const familyName = value => (value === 'ipv4' ? 'IPv4' : value === 'ipv6' ? 'IPv6' : t('自动'))

export function familyFields() {
  const values = [
    ['', t('沿用模板')],
    ['ipv4', t('仅 IPv4')],
    ['ipv6', t('仅 IPv6')],
  ]
  return (
    <>
      {' '}
      <div data-self-family="" hidden>
        <div className="fields">
          {select('入口监听', 'listen_family', values)}
          {select('目标连接', 'target_family', values)}
        </div>
        <small>{t('仅用于用户态直连。灰色选项由模板固定。域名须通过全部解析结果的安全检查。')}</small>
      </div>
      <small hidden className="self-reasons" data-self-family-clear="">
        {t('所选模板不支持独立地址族，保存时将清除原规则的地址族选择。')}
      </small>
    </>
  )
}

export function bindFamilies(box, prior) {
  const area = $('[data-self-family]', box)
  const hint = $('[data-self-family-clear]', box)
  const selected = Object.fromEntries(keys.map(k => [k, prior?.[k] || '']))
  for (const key of keys) {
    const field = $('[name=' + key + ']', area)
    field.addEventListener('change', () => {
      selected[key] = field.value
    })
  }
  return template => {
    const enabled = !!template?.family_supported
    area.hidden = !enabled
    hint.hidden = enabled || !keys.some(k => selected[k] || prior?.[k])
    for (const key of keys) {
      const field = $('[name=' + key + ']', area)
      field.disabled = !enabled || !!template?.[key]
      field.value = enabled ? template[key] || selected[key] : ''
    }
  }
}

// A locked or unsupported field is omitted. A deliberately cleared field
// must remain an empty string so older partial requests can preserve filters.
export function familyDraft(form) {
  return Object.fromEntries(keys.filter(k => form.has(k)).map(k => [k, form.get(k)]))
}
