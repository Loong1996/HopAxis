import {mountRegion} from './react-root.js'
import './theme-console-en.js'
import {$, $$, button, status, makeID, select, notice} from './ui.js'
import {ui} from './state.js'
import {request} from './theme-request.js'
import {open, close, notify, ask} from './sheet.js'
import {t, refreshBrand, storedThemes, openLanguage} from './i18n.js'
import {layouts} from './theme-runtime.js'
import {preview, paint, editAppearance} from './theme-editor.js'
import {editorStyles, signedCatalog, archive, downloadTheme, importLink} from './theme-archive.js'
import {hubHeader} from './app-hub.js'
const presets = {blue: ['#0750aa', '#9ccaff'], teal: ['#006259', '#57d2c6'], violet: ['#54329d', '#c1a7ff']}
const market = () => $('#theme-market')
const current = () => market()?.payload
function view() {
  return (
    <>
      {' '}
      {hubHeader(
        '预览浅色与深色外观，统一各端品牌。',
        <div className="actions">
          {button('theme-signed', '签名主题', 'key')}
          {button('theme-link', '从直链导入', 'link')}
          {button('theme-import-zip', '导入 ZIP', 'up')}
          {button('theme-create', '新建主题包', 'add', 'primary')}
        </div>,
      )}
      <div id="theme-market">
        <p role="status" data-i18n="">
          正在读取主题…
        </p>
      </div>
    </>
  )
}

function render(el, data) {
  el.payload = data
  const {installed, active, brand, layout, catalog} = data
  const cards = [...catalog, ...Object.values(installed).filter(p => !catalog.some(a => a.id === p.id))]
  mountRegion(
    el,
    <>
      {' '}
      <section className="surface block theme-current">
        <div>
          <small data-i18n="">全局外观</small>
          {active ? (
            <>
              {' '}
              <h2 translate="no">
                {brand}
                {' · '}
                {installed[active].name}
              </h2>
              <span data-i18n="">{layouts[layout]}</span>
            </>
          ) : data.default_theme === 'qinglan' ? (
            <>
              {' '}
              <h2 data-i18n="">默认主题 · 青岚渡</h2>
              <span data-i18n="">已选的浏览器配色会保留。</span>
            </>
          ) : (
            <h2 data-i18n="">默认主题 · 经典</h2>
          )}
        </div>
        <div className="actions">
          {button('theme-library', '本地方案', 'layers', 'small')}
          {button('theme-custom', '从本地安装', 'add', 'small')}
          {active && button('theme-reset', '恢复默认外观', 'history', 'small')}
        </div>
      </section>
      <div className="theme-cards">
        {cards.map((latest, index) => {
          const {id} = latest,
            item = installed[id],
            p = item || latest
          return (
            <article key={index} className="surface block" data-theme-id={id ?? ''}>
              {preview()}
              <div className="between">
                <h2 translate="no">
                  {p.name} <small>v{p.version}</small>
                </h2>
                {item
                  ? status(id === active ? '使用中' : '已安装', id === active ? 'ok' : 'muted')
                  : status('可安装', 'muted')}
              </div>
              <small translate="no">
                {p.light}
                {' · '}
                {p.dark}
                {data.origins?.[id] && ' · ' + data.origins[id].source}
              </small>
              <div className="actions">
                {button('theme-preview', '预览', 'eye', 'small', id)}
                {item
                  ? button('theme-publish', '品牌与布局', '', 'small primary', id)
                  : button('theme-install', '安装', 'add', 'small primary', id)}
                {item &&
                  (latest.version > item.version || id.startsWith('custom-')) &&
                  button('theme-upgrade', '升级', 'up', 'small', id)}
                {item && button('theme-export-zip', '导出 ZIP', 'down', 'small', id)}
                {item && active !== id && button('theme-uninstall', '卸载', '', 'small red', id)}
              </div>
            </article>
          )
        })}
      </div>
    </>,
  )
  for (const card of $$('[data-theme-id]', el)) {
    const id = card.dataset.themeId
    const p = installed[id] || catalog.find(p => p.id === id)
    const design = id === active ? data.design || p.design : p.design
    paint(
      card,
      design?.pages?.console || p,
      id === active ? brand : p.brand || brand || 'HopAxis',
      id === active ? layout : p.layout || (['xboard', 'qinglan'].includes(layout) ? 'classic' : layout),
    )
    card.dataset.wallpaper = design?.wallpaper || 'login'
  }
}
async function mount() {
  const el = market()
  if (!el) return
  editorStyles()
  const data = await request('/themes')
  if (el.isConnected) render(el, data)
}
async function change(data, cmd, path = '/themes') {
  const updated = await request(path, {revision: data.revision, ...cmd})
  close()
  if (market()) render(market(), updated)
  if (['publish', 'reset'].includes(cmd.action) || (cmd.action === 'upgrade' && data.active === cmd.id))
    await refreshBrand()
  notify(t('主题设置已更新'))
}

async function inspect(id, publish) {
  const data = current()
  if (!data) return
  const p = data.installed[id] || data.catalog.find(a => a.id === id)
  const images = data.media?.[id] ? await request('/themes/media/' + id) : null
  editAppearance({data, p, publish, images, save: cmd => change(data, cmd)})
}
function custom(id) {
  const data = current()
  if (!data) return
  const profiles = storedThemes()
  if (!profiles.length) {
    openLanguage()
    $('#theme-library').open = true
    $('#theme-name').focus()
    return
  }
  const old = data.installed[id]
  const key = old ? id : makeID('custom-')
  const pack = () => {
    const p = profiles[$('#sheet [name=profileIndex]').value]
    const [light, dark] = presets[p.color] || [p.light, p.dark]
    return {id: key, name: p.name, version: (old?.version || 0) + 1, light, dark}
  }
  open({
    title: old ? '升级主题包' : '从本地安装',
    body: (
      <>
        {' '}
        {old && (
          <h3 translate="no">
            {old.name}
            {' · v'}
            {old.version}
            {' → v'}
            {old.version + 1}
          </h3>
        )}
        {select(
          '本地方案',
          'profileIndex',
          profiles.map((p, i) => [String(i), p.name]),
          '0',
          {translate: 'no'},
        )}
        <div id="theme-demo">{preview()}</div>
        {notice('仅复制方案名与配色。语言、明暗偏好和本地品牌名称均保留在浏览器中。')}
        {old && id === data.active && notice('正在使用此主题，升级将同步更新全站配色。', 'warn')}
      </>
    ),
    apply: old ? '升级' : '安装',
    confirm: () => change(data, {action: old ? 'upgrade' : 'install', id: key, package: pack()}),
  })
  const update = () => paint($('#theme-demo'), pack(), data.brand || 'HopAxis', data.layout)
  $('#sheet [name=profileIndex]').onchange = update
  update()
}
function confirmChange(action, id) {
  const data = current()
  if (!data) return
  if (action === 'upgrade' && id.startsWith('custom-')) {
    if (data.origins?.[id]) return signedCatalog(data, change.bind(null, data), id)
    const pack = data.installed[id]
    if (pack.design || pack.brand || pack.layout || data.media?.[id])
      return archive(data, change.bind(null, data), false, id)
    return custom(id)
  }
  const p = data.catalog.find(a => a.id === id) || data.installed[id]
  const labels = {upgrade: '升级', uninstall: '卸载', reset: '恢复默认外观'}
  const label = labels[action]
  const body =
    action === 'reset' ? (
      notice(
        data.default_theme === 'qinglan'
          ? '恢复青岚渡，保留本地配色和已安装的主题。'
          : '各端将恢复浏览器偏好，已安装主题仍会保留。',
      )
    ) : (
      <>
        {' '}
        <h3 translate="no">
          {p.name}
          {' · v'}
          {p.version}
        </h3>
        {action === 'upgrade' && <div id="theme-demo">{preview()}</div>}
        {action === 'upgrade' &&
          id === data.active &&
          notice('正在使用此主题，升级将同步更新全站配色。', 'warn')}
      </>
    )
  ask(label, body, label, () => change(data, {action, id}), action !== 'upgrade')
  if (action === 'upgrade') paint($('#theme-demo'), p, data.brand || 'HopAxis', data.layout)
}
function fromMarket(fn, ...args) {
  const data = current()
  if (data) return fn(data, change.bind(null, data), ...args)
}
const actions = {
  'theme-create': () => fromMarket(archive, true),
  'theme-import-zip': () => fromMarket(archive),
  'theme-link': () => fromMarket(importLink),
  'theme-export-zip': id => downloadTheme(current(), id),
  'theme-signed': () => fromMarket(signedCatalog),
  'theme-offer': (id, el) => el.closest('.sheet-body').themeOffer?.(id),
  'theme-market-link': () => ui.navigate('market'),
  'theme-library': () => {
    openLanguage()
    $('#theme-library').open = true
  },
  'theme-custom': () => custom(''),
  'theme-install': id => change(current(), {action: 'install', id}),
  'theme-preview': id => inspect(id, false),
  'theme-publish': id => inspect(id, true),
  'theme-upgrade': id => confirmChange('upgrade', id),
  'theme-uninstall': id => confirmChange('uninstall', id),
  'theme-reset': () => confirmChange('reset', ''),
}
export default {id: 'themes', label: '主题外观', group: '应用与外观', icon: 'display', view, mount, actions}
