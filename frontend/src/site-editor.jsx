import {mountRegion, appendRegion} from './react-root.js'
import {$, $$, button, tool, title, stamp, status, notice, input, check, select, makeID, icon} from './ui.js'
import {open, guarded, close, notify} from './sheet.js'
import {ui, request} from './state.js'
import {siteCard, siteGlobe} from './site-card.js'

const labels = {
  public: '访客',
  customer: '普通用户',
  admin: '主管理员',
  observer: '观察员',
  auditor: '审计员',
  operator: '线路运维员',
  custom: '自定义角色',
}
const icons = [
  ['link', '链接'],
  ['globe', '地球'],
  ['history', '历史'],
  ['bell', '消息'],
  ['pulse', '状态'],
  ['routes', '线路'],
  ['card', '账单'],
  ['people', '用户'],
  ['info', '帮助'],
  ['display', '页面'],
  ['package', '套餐'],
]
const layout = {atlas: '地球', journal: '公告'}
const editRoot = () => $('#site-editor')
function view() {
  return (
    <>
      {' '}
      {title(
        '首页与导航',
        '控制台始终可以从 /admin 打开。按角色发布的页面不会增加接口权限。',
        button('site-edit', '编辑首页', 'edit', 'primary'),
      )}
      <div id="site-editor">{notice('正在载入…')}</div>
    </>
  )
}
function summary(pages) {
  return pages?.length
    ? pages.map((p, index) => (
        <div key={index} className="hx-site-entry">
          {icon(p.icon)}
          <div>
            <strong translate="no">{p.name}</strong>
            <small translate="no">{p.url}</small>
            <div className="inline">{p.roles.map(r => status(labels[r], 'muted'))}</div>
          </div>
          <small data-i18n="">{p.mode === 'embed' ? '隔离嵌入' : '新窗口'}</small>
        </div>
      ))
    : notice('尚未设置导航页。')
}
async function mount() {
  const box = editRoot()
  if (!box) return
  const data = await request('/site')
  if (!box.isConnected) return
  box.data = data
  const head = data.published?.[0]
  mountRegion(
    box,
    <>
      {' '}
      <section className="surface block">
        <div className="between">
          <h2>公开首页</h2>
          {head?.site.enabled ? status('已启用', 'ok') : status('未启用', 'muted')}
        </div>
        {head ? (
          <div className="between">
            <strong translate="no">{head.site.title}</strong>
            <small>
              v{head.number}
              {' · '}
              {stamp(head.at * 1000)}
            </small>
          </div>
        ) : (
          notice('发布前，根地址默认显示用户中心。')
        )}
        <div className="inline">
          {head?.site.enabled && (
            <a href="/" className="btn small" target="_blank" rel="noopener noreferrer" data-i18n="">
              打开首页
            </a>
          )}
          {button('site-view', '预览草稿', 'eye', 'small')}
          {data.version !== (head?.number || 0) && status('有未发布的草稿', 'warn')}
        </div>
      </section>
      <section className="surface block">
        <h2>已发布的导航</h2>
        {summary(head?.site?.pages)}
        {!head?.site?.enabled && notice('首页关闭时访客入口不可用。其他角色的导航独立生效。')}
      </section>
      <section className="surface block">
        <h2>发布历史</h2>
        <p>保留最近 10 次发布，回退会再发布一个版本并替换当前草稿。</p>
        {(data.published || []).map((r, i) => (
          <div key={i} className="between key-line">
            <div>
              <strong translate="no">
                v{r.number}
                {'　'}
                {r.site.title}
              </strong>
              <br />
              <small>
                {stamp(r.at * 1000)}
                {' · '}
                {layout[r.site.layout]}
              </small>
            </div>
            {i ? button('site-view', '预览回退', 'history', 'small', r.number) : status('当前版本', 'ok')}
          </div>
        ))}
      </section>
    </>,
  )
}
function row(p = {}) {
  return (
    <fieldset className="hx-page-row" data-site-page={(p.id || makeID('pg-')) ?? ''}>
      <legend data-i18n="">导航页</legend>
      <div className="fields">
        {input('名称', 'name', p.name, {required: true, maxLength: '42'})}
        {select('图标', 'icon', icons, p.icon)}
        {select(
          '打开方式',
          'mode',
          [
            ['window', '新窗口'],
            ['embed', '隔离嵌入'],
          ],
          p.mode,
        )}
      </div>
      {input(
        'HTTPS 地址',
        'url',
        p.url,
        {
          required: true,
          type: 'url',
          maxLength: '1024',
          placeholder: 'https://docs.example.org/guide',
          autoComplete: 'off',
        },
        '使用独立域名，端口 443，不含参数、凭据和片段。',
      )}
      <div className="hx-roles">
        {Object.entries(labels).map(([id, label]) => check(label, id, p.roles?.includes(id)))}
      </div>
      <div className="inline">
        {tool('site-up', '上移', 'up')}
        {tool('site-down', '下移', 'down')}
        {button('site-remove', '移除', 'trash', 'small plain red')}
      </div>
    </fieldset>
  )
}
function edit() {
  const data = editRoot()?.data
  if (!data) return
  const draft = data.draft
  open({
    title: '编辑首页与导航',
    wide: true,
    body: (
      <div id="site-draft">
        {check('启用公开首页', 'enabled', draft.enabled, '关闭后根地址恢复为用户中心。')}
        {select('页面模板', 'layout', Object.entries(layout), draft.layout)}
        {input('首页标题', 'title', draft.title, {required: true, maxLength: '72'})}
        {input('首页简介', 'text', draft.text, {maxLength: '320'})}
        {select(
          '正文格式',
          'format',
          [
            ['html', '安全 HTML'],
            ['text', '纯文本'],
            ['markdown', 'Markdown'],
          ],
          draft.body?.format,
        )}
        <label className="field">
          <span>正文</span>
          <textarea name="source" rows="6" maxLength="16384" spellCheck="false">
            {draft.body?.source}
          </textarea>
          <small>最多 16 KiB。保留段落、标题、列表和表格，过滤脚本、媒体和属性。链接请单独添加到导航。</small>
        </label>
        <h3>站点导航</h3>
        <p>只选择需要此入口的角色。访客页对所有人可见，外站访问权限由对方管理。</p>
        <div id="site-pages">{(draft.pages || []).map(row)}</div>
        {button('site-add', '添加导航页', 'add', 'small')}
      </div>
    ),
    secondary: button('site-save', '保存草稿', 'backup', 'plain'),
    apply: '预览并核对',
    confirm: () => review(data, 0, read()),
  })
  // Bind directly to this editor. Native focus after moving a row stays
  // on the same record instead of selecting the new occupant of its index.
  const host = $('#site-draft')
  const pages = $('#site-pages', host)
  host.addEventListener('click', event => {
    const b = event.target.closest('button[data-do^="site-"]')
    if (!b || ui.busy) return
    event.stopPropagation()
    const area = b.closest('fieldset')
    switch (b.dataset.do) {
      case 'site-add':
        if (pages.children.length >= 24) return notify('最多可设置 24 个导航页。', true)
        appendRegion(pages, row())
        $('[name=name]', pages.lastElementChild).focus()
        return
      case 'site-up':
        if (area.previousElementSibling) pages.insertBefore(area, area.previousElementSibling)
        break
      case 'site-down':
        if (area.nextElementSibling) pages.insertBefore(area.nextElementSibling, area)
        break
      case 'site-remove':
        area.remove()
        $('[data-do=site-add]', host).focus()
        return
    }
    b.focus()
  })
  $('[data-do=site-save]', $('#sheet')).onclick = event => {
    event.stopPropagation()
    guarded(async () => {
      if (!host.closest('form').reportValidity()) return
      await request('/site', {version: data.version, action: 'draft', site: read()})
      if (!host.isConnected) return
      close()
      notify('草稿已保存，访客页面未变更。')
      await mount()
    })
  }
}
function read() {
  const form = $('#site-draft'),
    field = (name, root = form) => $('[name="' + name + '"]', root)
  return {
    enabled: field('enabled').checked,
    layout: field('layout').value,
    title: field('title').value.trim(),
    text: field('text').value.trim(),
    body: {format: field('format').value, source: field('source').value},
    pages: $$('fieldset[data-site-page]', form).map(area => ({
      id: area.dataset.sitePage,
      name: field('name', area).value.trim(),
      url: field('url', area).value.trim(),
      icon: field('icon', area).value,
      mode: field('mode', area).value,
      roles: Object.keys(labels).filter(k => field(k, area).checked),
    })),
  }
}
async function review(data, from, site) {
  if (!data) return
  const req = {version: data.version, from, site}
  const snapshot = await request('/site', {...req, action: 'preview'})
  open({
    title: from ? '核对回退内容' : '发布预览',
    wide: true,
    push: true,
    body: (
      <>
        {' '}
        {notice(
          snapshot.enabled
            ? '将公开以下首页。预览中的链接不会打开外站。'
            : '将关闭公开首页。其他角色的导航仍按下方配置发布。',
          snapshot.enabled ? '' : 'warn',
        )}
        <div className="hx-site-preview">{siteCard(snapshot.home, true)}</div>
        <h3 data-i18n="">核对页面与可见角色</h3>
        {summary(snapshot.pages)}
      </>
    ),
    apply: from ? '确认回退并发布' : '确认发布',
    confirm: async () => {
      await request('/site', {...req, action: 'publish', proof: snapshot.proof})
      close()
      notify('首页和导航已发布。')
      await ui.refresh()
    },
  })
  siteGlobe($('#sheet'))
}
export default {
  id: 'website',
  label: '首页与导航',
  icon: 'globe',
  group: '通知与集成',
  view,
  mount,
  actions: {
    'site-edit': edit,
    'site-view': n => {
      const data = editRoot()?.data
      return review(data, +n || 0, n ? undefined : data?.draft)
    },
  },
}
