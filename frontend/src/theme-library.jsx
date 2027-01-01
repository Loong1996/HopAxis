import {emptyRegion} from './react-root.js'

const libraryKey = 'hopaxis-themes-v1'
const maxProfiles = 16
export const defaultAccents = {light: '#0750aa', dark: '#9ccaff'}
export const themeEnglish = {
  用户中心菜单: 'Account menu',
  账户外观: 'Account appearance',
  关闭界面动效: 'Disable animations',
  以卡片展示节点: 'Show nodes as cards',
  '与当前账户同步。系统减弱动效始终优先。':
    'Synced with this account. System reduced motion always takes precedence.',
  '账户外观已更新，请刷新后重试': 'Account settings changed. Refresh and try again.',
  '无法保存账户外观，请重试。': 'Could not save appearance. Try again.',
  站点默认: 'Site default',
  '站点已统一品牌与配色，本地方案将在取消统一设置后生效。':
    'The site sets the brand and colors. Your local choices will return when site branding is removed.',
  浅色模式强调色: 'Light mode accent',
  深色模式强调色: 'Dark mode accent',
  '对比度不足。浅色模式请选更深的颜色，深色模式请选更亮的颜色。':
    'Low contrast. Use a deeper color in light mode and a brighter one in dark mode.',
  主题方案: 'Theme library',
  本地方案: 'Local themes',
  方案名称: 'Theme name',
  选择已存方案: 'Choose a theme',
  存为新方案: 'Add theme',
  移除方案: 'Remove theme',
  '导入 JSON': 'Import JSON',
  '导出 JSON': 'Export JSON',
  '方案保存在此浏览器。载入或导入后，点保存应用到当前界面。':
    'Themes are stored in this browser. Choose or import one, then select Save to apply it.',
  '已载入，请核对后保存。': 'Loaded. Review the settings before saving.',
  '方案已存入此浏览器。': 'Theme added to this browser.',
  '已移除本地方案。': 'Theme removed from this browser.',
  '从此浏览器移除所选方案？': 'Remove the selected theme from this browser?',
  '本机方案库不可用，请检查浏览器存储设置。': 'Theme library unavailable. Check browser storage settings.',
  '已有同名方案，请更换名称。': 'That name is already in use. Choose another name.',
  '最多可存 16 套主题。': 'You can store up to 16 themes.',
  '请填写方案名称。': 'Enter a theme name.',
  '方案名和品牌名仅支持文字、数字、空格及常用连接符。':
    'Use letters, numbers, spaces and common separators in theme and brand names.',
  '请选择不超过 8 KiB 的 JSON 文件。': 'Choose a JSON file up to 8 KiB.',
  '主题文件版本或字段无效。': 'Invalid theme file version or fields.',
  对比度: 'Contrast',
  '目标至少为 4.5': 'Minimum 4.5',
}
export const accentFields = (
  <div id="custom-accents" hidden>
    <label className="field">
      <span>浅色模式强调色</span>
      <input type="color" name="light" />
    </label>
    <label className="field">
      <span>深色模式强调色</span>
      <input type="color" name="dark" />
    </label>
    <small id="theme-contrast" role="status"></small>
  </div>
)
export const libraryFields = (
  <>
    {' '}
    <fieldset id="theme-account" hidden>
      <legend>账户外观</legend>
      <label className="check">
        <input type="checkbox" name="reduceMotion" />
        <span>关闭界面动效</span>
      </label>
      <label className="check">
        <input type="checkbox" name="nodeCards" />
        <span>以卡片展示节点</span>
      </label>
      <small data-i18n="">与当前账户同步。系统减弱动效始终优先。</small>
    </fieldset>
    <details id="theme-library">
      <summary data-i18n="">主题方案</summary>
      <div className="theme-tools">
        <label className="field">
          <span>本地方案</span>
          <select id="theme-select" translate="no"></select>
        </label>
        <button type="button" className="btn small" id="theme-remove" disabled>
          移除方案
        </button>
        <label className="field">
          <span>方案名称</span>
          <input id="theme-name" maxLength="32" spellCheck="false" />
        </label>
        <button type="button" className="btn small" id="theme-add">
          存为新方案
        </button>
      </div>
      <div className="theme-files">
        <button type="button" className="btn small" id="theme-import">
          导入 JSON
        </button>
        <button type="button" className="btn small" id="theme-export">
          导出 JSON
        </button>
        <input type="file" hidden id="theme-file" accept=".json,application/json" />
      </div>
      <small data-i18n="">方案保存在此浏览器。载入或导入后，点保存应用到当前界面。</small>
    </details>
    <small id="theme-result" role="status" hidden></small>
  </>
)

// Check both modes even if the current system uses only one. The light color
// also backs the white primary button. Never insert file contents into CSS.
const hex = v => typeof v === 'string' && /^#[0-9a-f]{6}$/i.test(v)
function luminance(color) {
  const [r, g, b] = [1, 3, 5]
    .map(i => parseInt(color.slice(i, i + 2), 16) / 255)
    .map(c => (c <= 0.04045 ? c / 12.92 : ((c + 0.055) / 1.055) ** 2.4))
  return 0.2126 * r + 0.7152 * g + 0.0722 * b
}
function ratios(light, dark) {
  return [
    (luminance('#f1f5fb') + 0.05) / (luminance(light) + 0.05),
    (luminance(dark) + 0.05) / (luminance('#263950') + 0.05),
  ]
}
export function readable(light, dark) {
  return hex(light) && hex(dark) && ratios(light, dark).every(v => v >= 4.5)
}
const badContrast = '对比度不足。浅色模式请选更深的颜色，深色模式请选更亮的颜色。'
const invalid = '主题文件版本或字段无效。'
const storageError = '本机方案库不可用，请检查浏览器存储设置。'
export const safeName = (v, n) =>
  typeof v === 'string' && v.length <= n && v.trim() === v && /^[\p{L}\p{N}\p{M} _·&-]+$/u.test(v)

// Rebuild an allowlisted record for import, local storage and export. Optional
// fields are restricted to the two accent values of a custom palette.
function profile(data, valid) {
  if (!data || typeof data !== 'object' || Array.isArray(data) || data.version !== 1 || !valid(data))
    throw new Error(invalid)
  const {name, brand, language, theme, color, light, dark} = data
  if (!safeName(name, 32) || !safeName(brand, 24))
    throw new Error('方案名和品牌名仅支持文字、数字、空格及常用连接符。')
  const result = {version: 1, name, brand, language, theme, color}
  if (color === 'custom') {
    if (!readable(light, dark)) throw new Error(badContrast)
    Object.assign(result, {light, dark})
  }
  if (
    Object.keys(data).length !== Object.keys(result).length ||
    Object.keys(data).some(k => !Object.hasOwn(result, k))
  )
    throw new Error(invalid)
  return result
}

export function localThemes(valid) {
  try {
    const raw = localStorage.getItem(libraryKey) || '[]'
    if (raw.length > 65536) throw new Error()
    const items = JSON.parse(raw)
    if (!Array.isArray(items) || items.length > maxProfiles) throw new Error()
    return items.map(p => profile(p, valid))
  } catch {
    throw new Error(storageError)
  }
}

export function bindThemes(dialog, {t, valid, brandName, save}) {
  const el = id => dialog.querySelector('#' + id)
  const form = dialog.querySelector('form'),
    fields = form.elements
  const file = el('theme-file'),
    name = el('theme-name'),
    select = el('theme-select')
  const result = el('theme-result'),
    remove = el('theme-remove')
  let generation = 0
  function message(text = '', error = false) {
    result.hidden = !text
    result.textContent = t(text)
    result.classList.toggle('bad', error)
    if (text) result.scrollIntoView({block: 'nearest'})
  }
  function refreshContrast() {
    const custom = fields.color.value === 'custom'
    el('custom-accents').hidden = !custom
    if (!custom) return
    const light = fields.light.value,
      dark = fields.dark.value
    const status = el('theme-contrast')
    status.textContent =
      t('对比度') +
      ' ' +
      ratios(light, dark)
        .map(v => v.toFixed(2))
        .join(' / ') +
      ' · ' +
      t('目标至少为 4.5')
    status.classList.toggle('bad', !readable(light, dark))
  }
  function fill(p) {
    for (const k of ['language', 'theme', 'color']) fields.namedItem(k).value = p[k]
    fields.brand.value = p.brand === 'HopAxis' ? '' : p.brand
    fields.light.value = p.light || defaultAccents.light
    fields.dark.value = p.dark || defaultAccents.dark
    name.value = p.name || ''
    refreshContrast()
  }
  function draft() {
    const v = {
      language: fields.language.value,
      theme: fields.theme.value,
      color: fields.color.value,
      brand: brandName(fields.brand.value),
    }
    if (!valid(v)) throw new Error(invalid)
    if (v.color === 'custom') {
      v.light = fields.light.value
      v.dark = fields.dark.value
      if (!readable(v.light, v.dark)) throw new Error(badContrast)
    }
    return v
  }
  // A saved v1 profile must still open on older clients.
  function portable() {
    const v = draft()
    return v.color === 'site'
      ? {
          ...v,
          color: 'custom',
          ...(document.documentElement.dataset.themeLayout === 'qinglan'
            ? {light: '#12695e', dark: '#97e7cf'}
            : defaultAccents),
        }
      : v
  }
  const read = () => localThemes(valid)
  function list(items, selected = '') {
    emptyRegion(select)
    select.closest('label').hidden = remove.hidden = !items.length
    if (items.length) select.add(new Option(t('选择已存方案'), ''))
    for (const p of items) select.add(new Option(p.name, p.name))
    select.value = selected
    remove.disabled = !select.value
  }
  function persist(items, selected = '') {
    try {
      localStorage.setItem(libraryKey, JSON.stringify(items))
    } catch {
      throw new Error(storageError)
    }
    list(items, selected)
  }
  function guard(action) {
    return event => {
      event.preventDefault()
      try {
        action()
      } catch (error) {
        message(error.message, true)
      }
    }
  }
  form.oninput = () => {
    refreshContrast()
    message()
  }
  let saveAppearance
  form.onsubmit = async event => {
    event.preventDefault()
    const submit = form.querySelector('[type=submit]'),
      turn = generation
    if (submit.disabled) return
    submit.disabled = true
    try {
      const values = draft()
      if (saveAppearance) await saveAppearance()
      if (dialog.open && generation === turn) {
        save(values)
        dialog.close()
      }
    } catch (error) {
      if (generation === turn) message(error.message, true)
    } finally {
      submit.disabled = false
    }
  }
  select.onchange = guard(() => {
    const item = read().find(p => p.name === select.value)
    remove.disabled = !item
    if (item) {
      fill(item)
      message('已载入，请核对后保存。')
    }
  })
  el('theme-add').onclick = guard(() => {
    const label = name.value.trim()
    if (!label) throw new Error('请填写方案名称。')
    const p = profile({version: 1, name: label, ...portable()}, valid)
    const items = read()
    if (items.some(v => v.name === label)) throw new Error('已有同名方案，请更换名称。')
    if (items.length >= maxProfiles) throw new Error('最多可存 16 套主题。')
    persist([...items, p], label)
    message('方案已存入此浏览器。')
  })
  remove.onclick = guard(() => {
    if (!select.value || !window.confirm(t('从此浏览器移除所选方案？'))) return
    persist(read().filter(v => v.name !== select.value))
    message('已移除本地方案。')
  })
  el('theme-export').onclick = guard(() => {
    const v = portable()
    const p = profile({version: 1, name: name.value.trim() || v.brand, ...v}, valid)
    const url = URL.createObjectURL(new Blob([JSON.stringify(p, null, 2) + '\n'], {type: 'application/json'}))
    const link = document.createElement('a')
    link.href = url
    link.download = 'hopaxis-theme.json'
    link.click()
    setTimeout(() => URL.revokeObjectURL(url), 1000)
  })
  el('theme-import').onclick = () => file.click()
  file.onchange = async () => {
    const selected = file.files[0],
      turn = ++generation
    file.value = ''
    if (!selected) return
    if (!/\.json$/i.test(selected.name) || !selected.size || selected.size > 8192)
      return message('请选择不超过 8 KiB 的 JSON 文件。', true)
    try {
      const data = JSON.parse(new TextDecoder('utf-8', {fatal: true}).decode(await selected.arrayBuffer()))
      if (!dialog.open || generation !== turn) return
      const p = profile(data, valid)
      fill(p)
      select.value = ''
      remove.disabled = true
      message('已载入，请核对后保存。')
    } catch (e) {
      if (dialog.open && generation === turn)
        message(e instanceof SyntaxError || e instanceof TypeError ? invalid : e.message, true)
    }
  }
  dialog.addEventListener('close', () => {
    generation++
    emptyRegion(select)
  })
  window.addEventListener('storage', event => {
    if (dialog.open && (event.key === libraryKey || event.key === null)) {
      try {
        list(read())
      } catch {
        list([])
      }
    }
  })
  return prefs => {
    const turn = ++generation
    saveAppearance = null
    el('theme-account').hidden = true
    if (document.querySelector('.console,.portal-shell,#pay-lookup')) {
      import('./theme-account.js')
        .then(async m => {
          if (turn !== generation) return
          const apply = await m.bindAccount(el('theme-account'), t)
          if (turn === generation) saveAppearance = apply
        })
        .catch(() => {
          if (turn === generation) el('theme-account').hidden = true
        })
    }
    el('theme-library').open = false
    message()
    fill(prefs)
    try {
      list(read())
    } catch {
      list([])
    }
    form.scrollTop = 0
  }
}
