import {mountRegion} from './react-root.js'
import {$, $$, button, symbol, check, notice, status, tabs, icon} from './ui.js'
import {nativeTools, nativeActions} from './native-apps.js'
import {downloads} from './release-links.js'
import {ui, request} from './state.js'
import {open, close, notify} from './sheet.js'
import {hubHeader} from './app-hub.js'

const actionsText = {
  enable: '启用',
  disable: '停用',
  install: '安装',
  remove: '卸载',
  light: '切到轻量模式',
  full: '启用全部应用',
}
const glyphs = {
  themes: 'display',
  commerce: 'people',
  dns: 'dns',
  statusboard: 'display',
  accounting: 'flow',
  payments: 'card',
  observe: 'gauge',
  notifications: 'bell',
  tickets: 'rows',
  bots: 'link',
  assistant: 'assistant',
  bulletins: 'bell',
  sources: 'globe',
}
const filters = {all: '全部应用', enabled: '已启用', disabled: '已停用', available: '未安装'}
let filter = 'all',
  query = ''
function view() {
  return (
    <>
      {' '}
      {hubHeader(
        '按需启用本机组件，停用后保留配置和数据。',
        <div className="actions">
          {button('apps-downloads', '国内下载', 'down')}
          {button('apps-menu', '菜单偏好', 'rows')}
        </div>,
      )}
      <section className="surface block" id="app-center">
        <p role="status">正在读取应用…</p>
      </section>
    </>
  )
}
function describe(d, a) {
  return a.requires?.map(id => d.apps.find(x => x.id === id)?.name).join('、') || ''
}
function list() {
  const el = $('#app-center')
  if (!el?.payload) return
  const d = el.payload
  const apps = d.apps.filter(
    a =>
      (filter === 'all' || (d.status[a.id] || 'available') === filter) &&
      [a.name, a.id, a.description, a.id === 'themes' ? '主题市场 Xboard themes' : '']
        .join(' ')
        .toLowerCase()
        .includes(query.trim().toLowerCase()),
  )
  mountRegion(
    $('.app-rows', el),
    <>
      {' '}
      {apps.map((a, index) => {
        const state = d.status[a.id] || 'available',
          on = state === 'enabled',
          off = state === 'disabled'
        const deps = describe(d, a),
          dependents = d.dependents?.[a.id] || []
        return (
          <article key={a.id ?? index} data-component={a.id ?? ''} className="app-row">
            {symbol(glyphs[a.id] || 'grid')}
            <div className="app-copy">
              <h3>
                <span data-i18n="">{a.name}</span> {status(filters[state], on ? 'ok' : 'muted')}
              </h3>
              <p data-i18n="">{a.description}</p>
              {deps && (
                <small>
                  <span data-i18n="">依赖</span>
                  {' · '}
                  {deps}
                </small>
              )}
              {dependents.length > 0 && (
                <small>
                  {'已启用的依赖方 · '}
                  {dependents.join('、')}
                </small>
              )}
            </div>
            <div className="actions">
              {on && a.pages?.length > 0 && button('page', '打开', 'next', 'small plain', a.pages[0])}
              {off && button('apps-remove', '卸载', '', 'small red', a.id)}
              {!on && !off && button('apps-install', '仅安装', '', 'small plain', a.id)}
              {button(
                on ? 'apps-disable' : 'apps-enable',
                on ? '停用' : off ? '启用' : '安装并启用',
                on ? 'pause' : 'add',
                on ? 'small' : 'small primary',
                a.id,
              )}
            </div>
          </article>
        )
      })}
      {!apps.length && (
        <p role="status" data-i18n="">
          没有匹配的应用。
        </p>
      )}
    </>,
  )
}
async function mount() {
  const el = $('#app-center')
  if (!el) return
  const d = await request('/apps')
  if (!el.isConnected) return
  el.payload = d
  const count = d.apps.filter(a => d.status[a.id] === 'enabled').length
  const modules = d.modules || []
  mountRegion(
    el,
    <>
      {' '}
      <header className="app-mode">
        <div>
          {symbol('layers')}
          <div>
            <h2 data-i18n="">
              {!count && !modules.length ? '轻量模式' : count === d.apps.length ? '完整模式' : '自定义模式'}
            </h2>
            <p>
              <span data-i18n="">已启用</span> {count}
              {' / '}
              {d.apps.length}
              {' · '}
              <span data-i18n="">核心转发始终可用</span>
            </p>
          </div>
        </div>
        <div className="actions">
          {(count > 0 || modules.length > 0) && button('apps-light', '轻量模式', '', 'small')}
          {count < d.apps.length && button('apps-full', '启用全部', '', 'small')}
        </div>
      </header>
      {nativeTools(d)}
      {modules.length > 0 && (
        <div className="actions market-shortcuts">
          <strong data-i18n="">独立模块</strong>
          {modules.map(m =>
            button('market-open', <span translate="no">{m.name}</span>, 'next', 'small', m.id),
          )}
        </div>
      )}
      <div className="app-filter">
        {tabs('apps-filter', filters, filter, '筛选应用')}
        <label className="search">
          {icon('search')}
          <input
            type="search"
            id="apps-search"
            defaultValue={query ?? ''}
            placeholder="搜索应用"
            aria-label="搜索应用"
          />
        </label>
      </div>
      <div className="app-rows"></div>
    </>,
  )
  $('#apps-search', el).oninput = e => {
    query = e.target.value
    list()
  }
  list()
}
async function save(payload, feedback) {
  await request('/apps', payload)
  close()
  notify(feedback)
  await ui.refresh()
  window.dispatchEvent(new CustomEvent('configuration-saved', {detail: 'apps'}))
}
export function confirmAction(action, id, d = $('#app-center')?.payload) {
  if (!d) return
  const a = d.apps.find(a => a.id === id)
  const enabled = action === 'enable' || action === 'full'
  const subject = actionsText[action] + (a ? '「' + a.name + '」' : '')
  let text =
    action === 'light'
      ? '移除所有可选应用，保留数据。存在客户账户时，请使用菜单偏好精简界面。'
      : action === 'full'
        ? '将启用所有内置应用。外部接入、公开注册和支付开关仍需分别配置。'
        : action === 'remove'
          ? '移除本机应用登记，保留配置与历史数据。可随时重新安装。'
          : action === 'disable'
            ? '停用相应入口与后台任务。已发起的支付仍可接收回调。'
            : action === 'install'
              ? '从本机随附组件安装，应用会保持停用。'
              : '立即启用对应菜单、接口与后台任务。'
  if ((id === 'sources' && action === 'disable') || action === 'light')
    text += ' 来源分析的内存记录将被清空。'
  const required = a && enabled && describe(d, a)
  const dependent = a && d.dependents?.[id]?.join('、')
  if (!enabled && dependent) return open({title: subject, body: notice('请先停用 ' + dependent, 'warn')})
  open({
    title: subject,
    apply: '确认',
    danger: !enabled && action !== 'install',
    body: (
      <>
        {' '}
        {notice(text, enabled ? '' : 'warn')}
        {action === 'light' && notice('切换时会停用独立模块并保留记录。')}
        {required && notice('同时启用依赖应用 ' + required)}
        {action === 'light' &&
          d.modules?.length > 0 &&
          notice('同步停用 ' + d.modules.map(m => m.name).join('、'))}
      </>
    ),
    confirm: () => save({revision: d.revision, action, id: id || ''}, subject + ' · 已完成'),
  })
}
function preferences() {
  const d = $('#app-center')?.payload
  if (!d) return
  const choices = ui.appMenu().filter(m => !['routes', 'staff'].includes(m.id))
  if (ui.hasPluginPages || d.hidden?.includes('plugins'))
    choices.push({id: 'plugins', label: '插件页面快捷入口'})
  const preserved = (d.hidden || []).filter(id => !choices.some(m => m.id === id))
  open({
    title: '菜单偏好',
    apply: '保存菜单',
    body: (
      <>
        {' '}
        {notice('只调整主管理员的侧边栏。隐藏后仍可从「全部功能」搜索打开，权限和后台任务不变。')}
        <div className="fields">
          {choices.map(({id, label}) => check(label, 'show_' + id, !d.hidden?.includes(id)))}
        </div>
      </>
    ),
    confirm: f =>
      save(
        {
          revision: d.revision,
          action: 'menu',
          hidden: preserved.concat(choices.filter(m => !f.has('show_' + m.id)).map(m => m.id)),
        },
        '菜单已保存',
      ),
  })
}
export default {
  id: 'apps',
  label: '应用中心',
  group: '应用与外观',
  icon: 'grid',
  view,
  mount,
  actions: {
    ...nativeActions(mount),
    'apps-locate': id => {
      filter = 'all'
      query = id
      ui.navigate('apps')
    },
    'apps-filter': id => {
      filter = id
      for (const b of $$('[data-do=apps-filter]')) b.setAttribute('aria-pressed', String(b.dataset.id === id))
      list()
    },
    'market-home': () => ui.navigate('market'),
    'market-exit': () => ui.navigate('apps'),
    'apps-downloads': downloads,
    'apps-store': () => ui.navigate('plugins'),
    'apps-menu': preferences,
    ...Object.fromEntries(
      Object.keys(actionsText).map(action => ['apps-' + action, id => confirmAction(action, id)]),
    ),
  },
}
