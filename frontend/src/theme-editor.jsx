import {mountRegion, textPart} from './react-root.js'
import {stageControls} from './theme-stage.js'
import {$, $$, input, select, check, icon, notice, button} from './ui.js'
import {t} from './i18n.js'
import {open} from './sheet.js'
import {readable, safeName} from './theme-library.js'
import {
  layouts,
  shapes,
  bindings,
  defaultBinding,
  destinations,
  templates,
  styleBounds,
  wallpapers,
  effects,
  ripple,
} from './theme-runtime.js'

const titles = {
  route_sections: '线路详情顺序',
  portal_sections: '订阅页顺序',
  node_fields: '节点卡片字段',
  route_fields: '线路卡片字段',
}
const choices = entries => Object.entries(entries).map(([key, label]) => [key, t(label)])
// Compare page maps independently of their insertion order. Publishing an
// unchanged package should keep tracking its defaults on the next upgrade.
const canonical = value =>
  value && typeof value === 'object' && !Array.isArray(value)
    ? Object.fromEntries(
        Object.keys(value)
          .sort()
          .map(k => [k, canonical(value[k])]),
      )
    : value
const same = (a, b) => JSON.stringify(canonical(a)) === JSON.stringify(canonical(b))
const colorError = '对比度不足。浅色模式请选更深的颜色，深色模式请选更亮的颜色。'

export function preview() {
  return (
    <div className="theme-pair" aria-hidden="true">
      {['light', 'dark'].map(mode => (
        <div key={mode} className="theme-sample" data-mode={mode ?? ''}>
          <strong translate="no"></strong>
          <i></i>
          <div>
            <b></b>
            <b></b>
            <b></b>
          </div>
        </div>
      ))}
    </div>
  )
}
export function paint(el, p, brand, layout) {
  if (!readable(p.light, p.dark)) return
  el.dataset.layout = layout
  for (const sample of $$('.theme-sample', el)) {
    sample.style.setProperty('--sample-color', p[sample.dataset.mode])
    $('strong', sample).textContent = brand
  }
}

function list(name, active) {
  const options = bindings[name]
  const selected = active || defaultBinding(name)
  const all = [...selected, ...Object.keys(options).filter(k => !selected.includes(k))]
  const toggles = name.endsWith('_fields')
  return (
    <details className="theme-fold" data-binding={name ?? ''}>
      <summary data-i18n="">{titles[name]}</summary>
      <div className="theme-order">
        {all.map((k, index) => (
          <div key={index} data-key={k ?? ''}>
            {toggles ? (
              check(options[k], name + '-' + k, selected.includes(k))
            ) : (
              <span data-i18n="">{options[k]}</span>
            )}
            {['up', 'down'].map((direction, index) => (
              <button
                key={index}
                type="button"
                className="tool"
                data-move={direction ?? ''}
                aria-label={t(direction === 'up' ? '上移' : '下移') + ' ' + t(options[k])}
              >
                {icon(direction)}
              </button>
            ))}
          </div>
        ))}
      </div>
      <small data-i18n="">
        {toggles ? '至少保留一个字段。名称、状态和操作始终可见。' : '所有页区都会保留，可调整阅读顺序。'}
      </small>
    </details>
  )
}

export function swatches(name, p) {
  return (
    <div className="theme-swatches">
      {['light', 'dark'].map(mode =>
        input(mode === 'light' ? '浅色模式强调色' : '深色模式强调色', name + '-' + mode, p[mode], {
          type: 'color',
        }),
      )}
    </div>
  )
}

function pageColors(p, design) {
  return (
    <details className="theme-fold">
      <summary data-i18n="">各端配色</summary>
      <small data-i18n="">未单独设置的页面沿用主题配色。</small>
      {Object.entries(destinations).map(([name, label]) => (
        <div key={name} className="theme-page-color" data-destination={name ?? ''}>
          {check(label, 'override-' + name, !!design.pages?.[name])}
          {swatches(name, design.pages?.[name] || p)}
        </div>
      ))}
    </details>
  )
}

function extensions(d, images) {
  const options = {...wallpapers}
  if (!images?.background && d.wallpaper !== 'site') delete options.site
  return (
    <>
      {' '}
      <details className="theme-fold">
        <summary data-i18n="">页面模板</summary>
        <div className="theme-selects">
          {Object.entries(templates).map(([page, modes]) =>
            select(
              destinations[page],
              'template-' + page,
              choices({'': '使用默认值', ...modes}),
              d.template?.[page] || '',
            ),
          )}
        </div>
      </details>
      <details className="theme-fold">
        <summary data-i18n="">壁纸与动效</summary>
        {select('全站背景', 'wallpaper', choices(options), d.wallpaper || 'login')}
        {!images?.background && <small data-i18n="">全站图片需先在新建主题包时上传登录背景。</small>}
        {select('交互动效', 'effects', choices(effects), d.effects || 'none')}
        <small data-i18n="">壁纸缓动需要全站背景。</small>
      </details>
      <details className="theme-fold">
        <summary data-i18n="">受限样式</summary>
        <small data-i18n="">单位为像素。留空继承模板，圆角半径优先于面板圆角。</small>
        <div className="theme-selects">
          {Object.entries(styleBounds).map(([name, [label, min, max]]) =>
            input(label, 'style-' + name, d.styles?.[name] ?? '', {
              type: 'number',
              step: '1',
              min: min,
              max: max,
              placeholder: textPart(min) + ' – ' + textPart(max),
            }),
          )}
        </div>
      </details>
    </>
  )
}

function readDesign(form, base, strict) {
  const d = {},
    fields = form.elements
  const login = fields.login.value.trim()
  for (const page of Object.keys(templates)) {
    const mode = fields['template-' + page].value
    if (mode) (d.template ??= {})[page] = mode
  }
  for (const name of Object.keys(styleBounds)) {
    const el = fields['style-' + name]
    if (el.value && el.validity.valid) (d.styles ??= {})[name] = el.valueAsNumber
  }
  if (base.wallpaper || fields.wallpaper.value !== 'login') d.wallpaper = fields.wallpaper.value
  if (base.effects || fields.effects.value !== 'none') d.effects = fields.effects.value
  if (strict && (!d.wallpaper || d.wallpaper === 'login') && ['drift', 'both'].includes(d.effects))
    throw new Error(t('壁纸缓动需要全站背景。'))
  if (login) {
    if (strict && !safeName(login, 48)) throw new Error(t('登录说明仅支持文字、数字、空格及常用连接符。'))
    d.login = login
  }
  if (base.shape || fields.shape.value !== 'soft') d.shape = fields.shape.value
  for (const page of Object.keys(destinations)) {
    const enabled = fields['override-' + page].checked
    const pair = {light: fields[page + '-light'].value, dark: fields[page + '-dark'].value}
    fields[page + '-light'].disabled = fields[page + '-dark'].disabled = !enabled
    if (!enabled) continue
    if (strict && !readable(pair.light, pair.dark))
      throw new Error(t(destinations[page]) + ' · ' + t(colorError))
    d.pages ??= {}
    d.pages[page] = pair
  }
  for (const group of $$('[data-binding]', form)) {
    const name = group.dataset.binding
    const rows = $$('[data-key]', group)
    const keys = rows.filter(row => $('input', row)?.checked !== false).map(row => row.dataset.key)
    if (strict && !keys.length) throw new Error(t(titles[name]) + ' · ' + t('请至少选择一个字段。'))
    if (base[name] || !same(keys, defaultBinding(name))) d[name] = keys
    rows.forEach((row, i) => {
      $('[data-move=up]', row).disabled = i === 0
      $('[data-move=down]', row).disabled = i === rows.length - 1
    })
  }
  return d
}

// These pixels have already been decoded and re-encoded by the controller.
// A bitmap keeps previews private without relaxing the page's image CSP.
export async function drawImages(root, images) {
  if (!images || !root?.isConnected) return
  for (const role of ['logo', 'background', 'preview']) {
    if (!images[role]) continue
    const frame = document.createElement('figure')
    const label = document.createElement('figcaption')
    frame.dataset.role = role
    label.textContent = t({logo: '站点标志', background: '登录背景', preview: '预览截图'}[role])
    frame.append(label)
    root.append(frame)
    try {
      const buffer = Uint8Array.from(atob(images[role]), c => c.charCodeAt(0))
      const img = await createImageBitmap(new Blob([buffer]))
      const canvas = document.createElement('canvas')
      canvas.width = img.width
      canvas.height = img.height
      canvas.getContext('2d').drawImage(img, 0, 0)
      img.close()
      frame.prepend(canvas)
    } catch {
      label.textContent += ' · ' + t('预览不可用')
    }
  }
}

function defaults(data, p, active) {
  return {
    brand: (active && data.brand) || p.brand || data.brand || 'HopAxis',
    layout:
      (active && data.layout) ||
      p.layout ||
      (['xboard', 'qinglan'].includes(data.layout) ? 'classic' : data.layout),
    design: (active && data.design) || p.design || {},
  }
}

// A preview has no submit action unless the user explicitly chooses to install
// the package. Closing the sheet never touches the live site or browser prefs.
export function displayPreview({data, p, images, push = false, draft, save}) {
  const {brand, layout, design} = draft || defaults(data, p, !push && data.active === p.id)
  const installed = data.installed[p.id]
  open({
    title: '主题预览',
    wide: true,
    push,
    body: (
      <section id="theme-demo" className="theme-viewer">
        <div className="theme-viewer-top">
          <div>
            <strong translate="no">
              {p.name}
              {' · v'}
              {p.version}
            </strong>
            <small translate="no">{brand}</small>
          </div>
          {select('预览页面', 'destination', choices(destinations), draft?.dest || 'console')}
        </div>
        {stageControls()}
        <div className="theme-pictures"></div>
        <small data-i18n="">仅显示示例数据。关闭后返回当前主题。</small>
      </section>
    ),
    secondary: !push && installed && button('theme-publish', '品牌与布局', 'settings', 'primary', p.id),
    apply: '安装',
    confirm: !push && !installed && save ? () => save({action: 'install', id: p.id}) : null,
  })
  const el = $('#theme-demo'),
    field = $('[name=destination]', el)
  const update = () => {
    const dest = field.value
    el.dataset.layout = layout
    el.dataset.destination = dest
    $('hopaxis-theme-stage', el).show({layout, design, brand, dest, palette: design.pages?.[dest] || p})
  }
  field.onchange = update
  update()
  drawImages($('.theme-pictures', el), images).then(() => {
    if (el.isConnected) update()
  })
}

export function editAppearance({data, p, publish, images, save}) {
  if (!publish) return displayPreview({data, p, images, save})
  const active = data.active === p.id
  const {brand, layout, design: base} = defaults(data, p, active)
  open({
    title: '品牌与布局',
    wide: true,
    secondary: button('theme-expand', '查看大图', 'eye', 'small'),
    body: (
      <div className="theme-editor">
        <div id="theme-demo">
          <h3 translate="no">
            {p.name}
            {' · v'}
            {p.version}
          </h3>
          {select('预览页面', 'destination', choices(destinations), 'console')}
          {stageControls()}
          <button type="button" id="theme-effect-test" className="btn small" hidden>
            试用动效
          </button>
          <p className="theme-preview-caption" translate="no"></p>
          <div className="theme-pictures"></div>
          <div className="theme-outline"></div>
          <small className="theme-check" role="status" aria-live="polite"></small>
        </div>
        <div className="theme-controls">
          {input('品牌名称', 'brand', brand, {maxLength: '24', required: true})}
          {input(
            '登录说明',
            'login',
            base.login || '',
            {maxLength: '48'},
            '会公开显示在控制台和客户门户的登录页。',
          )}
          <div className="theme-selects">
            {select('全站布局', 'layout', choices(layouts), layout)}
            {select('面板圆角', 'shape', choices(shapes), base.shape || 'soft')}
          </div>
          {extensions(base, images)}
          {pageColors(p, base)}
          {Object.keys(titles).map(k => list(k, base[k]))}
          {notice('发布到控制台、客户门户、收银台和状态页。手机适配触控导航。')}
        </div>
      </div>
    ),
    apply: '全局发布',
    confirm: (_, form) => {
      const d = readDesign(form, base, true)
      const design = same(d, p.design || {}) ? undefined : d
      return save({
        action: 'publish',
        id: p.id,
        brand: form.elements.brand.value.trim(),
        layout: form.elements.layout.value,
        design,
      })
    },
  })
  const el = $('#theme-demo'),
    form = el.closest('form'),
    f = form.elements
  const update = () => {
    const d = readDesign(form, base, false),
      dest = f.destination.value
    const colors = d.pages?.[dest] || p
    const valid = readable(colors.light, colors.dark)
    el.dataset.layout = f.layout.value
    $('hopaxis-theme-stage', el).show({
      brand: f.brand.value || 'HopAxis',
      layout: f.layout.value,
      design: d,
      palette: valid ? colors : p,
      dest,
    })
    el.dataset.shape = f.shape.value
    el.dataset.destination = dest
    el.dataset.template =
      d.template?.[dest] || (dest === 'login' && f.layout.value === 'xboard' ? 'split' : '')
    el.dataset.wallpaper = d.wallpaper || 'login'
    el.dataset.effects = d.effects || 'none'
    el.toggleAttribute('data-custom-radius', !!d.styles?.radius)
    el.style.setProperty('--sample-radius', d.styles?.radius ? d.styles.radius / 2 + 'px' : '')
    el.style.setProperty('--sample-gap', d.styles?.gap ? d.styles.gap / 3 + 'px' : '')
    const test = $('#theme-effect-test', el)
    test.hidden = !['ripple', 'both'].includes(d.effects)
    test.disabled =
      document.documentElement.dataset.themeMotion === 'off' ||
      matchMedia('(prefers-reduced-motion: reduce)').matches
    test.textContent = t(test.disabled ? '已减弱动效' : '试用动效')
    test.onclick = e => ripple(e, d.effects, $('#sheet'))
    $('.theme-preview-caption', el).textContent = d.login || ''
    $('.theme-check', el).textContent = valid ? '' : t(colorError)
    mountRegion(
      $('.theme-outline', el),
      Object.keys(titles).map(name => (
        <div key={name}>
          <small data-i18n="">{titles[name]}</small>
          <p>
            {(d[name] || defaultBinding(name)).map(k => t(bindings[name][k])).join(' › ') ||
              t('请至少选择一个字段。')}
          </p>
        </div>
      )),
    )
  }
  $('#sheet [data-do=theme-expand]').onclick = e => {
    e.stopPropagation()
    const design = readDesign(form, base, false)
    displayPreview({
      data,
      p,
      images,
      push: true,
      draft: {brand: f.brand.value || 'HopAxis', layout: f.layout.value, design, dest: f.destination.value},
    })
  }
  form.oninput = e => {
    const page = e.target.closest('.theme-page-color')
    if (page) f.destination.value = page.dataset.destination
    if (e.target.name.startsWith('template-')) f.destination.value = e.target.name.slice(9)
    update()
  }
  form.onclick = e => {
    const key = e.target.closest('[data-move]')
    if (!key) return
    const row = key.closest('[data-key]')
    if (key.dataset.move === 'up') row.previousElementSibling?.before(row)
    else row.nextElementSibling?.after(row)
    update()
    const focus = key.disabled ? $('button:not(:disabled)', row) : key
    focus?.focus()
  }
  update()
  drawImages($('.theme-pictures', el), images).then(() => {
    if (el.isConnected) update()
  })
}
