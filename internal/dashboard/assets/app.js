import { html, $, $$, tool, button, icon, stamp, status } from './ui.js'
import { ui, request, normalize, activeJob, labels, find } from './state.js'
import { open, close, back, copy, copyField, copyFrom, notify, guarded, report } from './sheet.js'
import { routesPage, watchMaps, filterServices } from './routes.js'
import { resourcesPage, inspect, enroll, revoke } from './resources.js'
import { trafficPage, focusDay } from './traffic.js'
import { activityPage, settingsPage, progress, newKey, deleteKey, cancelJob } from './admin.js'
import { edit, remove, toggle, rollback } from './changes.js'
import { editPath, updateEditor } from './editor.js'

const shell = $('#shell')
const themes = { system:'跟随系统', light:'浅色', dark:'深色' }
const darkMedia = window.matchMedia('(prefers-color-scheme: dark)')
try { ui.theme = localStorage.getItem('hopaxis-theme') || 'system' } catch {}
if (!Object.hasOwn(themes,ui.theme)) ui.theme = 'system'
function applyTheme() {
  document.documentElement.dataset.dark = String(ui.theme === 'dark' || ui.theme === 'system' && darkMedia.matches)
}
applyTheme()
darkMedia.addEventListener('change',applyTheme)
function themeTool() {
  const dark = document.documentElement.dataset.dark === 'true'
  return tool('theme',dark ? '切换为浅色' : '切换为深色',dark ? 'sun' : 'moon',dark ? 'light' : 'dark')
}

const pages = {
  routes:['线路','routes',routesPage],
  resources:['资源','stack',resourcesPage],
  traffic:['流量','flow',trafficPage],
  activity:['诊断','pulse',activityPage],
  settings:['设置','settings',settingsPage],
}
let epoch = 0
let pollTimer
let failed = false
function login(message = '') {
  close()
  epoch++
  clearTimeout(pollTimer)
  Object.assign(ui, {state:null,page:'routes',current:'',resource:'nodes',search:'',waiting:null,
    activity:'nodes',traffic:'host',period:'month',nodeFilter:'',serviceFilter:'',mobileDetail:false})
  document.title = '登录 HopAxis'
  shell.innerHTML = html`<main class="login-shell">
    <div class="login-theme">${themeTool()}</div>
    <form id="login" class="glass login">
      <img src="/assets/logo.svg" width="80" height="80" alt="">
      <h1>HopAxis</h1>
      <p>登录转发控制台</p>
      <input type="text" name="username" value="admin" autocomplete="username" hidden>
      <label for="password">管理员密码</label>
      <div class="password">
        ${icon('lock')}
        <input id="password" name="password" type="password" autocomplete="current-password" required placeholder="输入管理密码">
        ${tool('toggle-password','显示密码','eye')}
      </div>
      <div id="login-error" class="error" role="alert" ${message ? '' : 'hidden'}>${message}</div>
      <button type="submit" class="btn primary">登录</button>
      <small>${icon('globe')}${location.host}</small>
    </form>
  </main>`
  $('#password').focus({ preventScroll:true })
}
window.addEventListener('session-expired',()=>login('会话已过期，请重新登录。'))
document.addEventListener('submit',event=>{
  if (event.target.id !== 'login') return
  event.preventDefault()
  guarded(async()=>{
    try {
      await request('/login',{password:$('#password').value})
      $('#password').value = ''
    } catch (error) {
      report(error)
      $('#password').select()
      return
    }
    await refresh()
  })
})

function render(keep = false) {
  if (!ui.state) return
  const openSections = keep ? $$('main details').map(d=>d.open) : []
  const scroll = keep ? $$('.service-list,.map-scroll').map(el=>[el.scrollLeft,el.scrollTop]) : []
  const { version, revision, nodes } = ui.state
  const online = nodes.filter(n=>n.online).length
  const [label,,view] = pages[ui.page]
  document.title = label + ' · HopAxis'
  shell.innerHTML = html`<div class="console">
    <header class="topbar">
      <div class="brand"><img src="/assets/logo.svg" alt="" width="42" height="42">HopAxis</div>
      <nav aria-label="控制台">
        ${Object.entries(pages).map(([id,[title,glyph]])=>html`<button type="button" data-do="page" data-id="${id}" aria-current="${ui.page===id?'page':'false'}">${icon(glyph)}${title}</button>`)}
      </nav>
      <div class="tools">${tool('refresh','刷新状态','refresh')}${themeTool()}${tool('logout','退出登录','logout')}</div>
    </header>
    <aside id="unavailable" role="alert" hidden>无法同步控制器，正在显示上次获取的数据。${button('refresh','重试','refresh','small plain')}</aside>
    ${progress()}
    <main>${view()}</main>
    <footer>
      <div>${nodes.length ? status(online + ' / ' + nodes.length + ' 个节点在线',online===nodes.length?'ok':'warn') : status('控制器已连接','ok')}
        <span>${version}　配置版本 ${revision}</span></div>
      <time title="${stamp(ui.updated)}">更新于 ${new Date(ui.updated).toLocaleTimeString('zh-CN',{hour12:false})}</time>
    </footer>
  </div>`
  $('#unavailable').hidden = !failed
  if (ui.page === 'routes') filterServices()
  $$('main details').forEach((d,i)=>{if(openSections[i])d.open=true})
  $$('.service-list,.map-scroll').forEach((el,i)=>{if (scroll[i]) el.scrollTo(...scroll[i])})
  watchMaps()
}
function changePage(page) {
  $('#toast').classList.remove('visible')
  ui.page = page
  ui.mobileDetail = false
  render()
  window.scrollTo(0,0)
}

function schedule() {
  clearTimeout(pollTimer)
  if (!ui.state) return
  pollTimer = setTimeout(async()=>{
    if (!canRefresh()) return schedule()
    try { await refresh(true) }
    catch (error) {
      if (error.status === 401) return login('会话已过期，请重新登录。')
      failed = true
      if ($('#unavailable')) $('#unavailable').hidden = false
    }
    schedule()
  },activeJob() ? 2000 : 12000)
}
function canRefresh() {
  return !document.hidden && !ui.busy && !ui.editing &&
    !document.activeElement?.matches('input,textarea,select') && !window.getSelection()?.toString()
}
async function refresh(background = false) {
  const turn = ++epoch
  const data = normalize(await request('/state'))
  if (turn !== epoch || (background && !canRefresh())) return
  ui.state = data
  if (ui.nodeFilter && !find('nodes',ui.nodeFilter)) ui.nodeFilter = ''
  if (ui.serviceFilter && !find('services',ui.serviceFilter)) ui.serviceFilter = ''
  failed = false
  ui.updated = Date.now()
  if (ui.waiting) {
    const job = data.jobs.find(j=>j.id===ui.waiting.id)
    if (job && ['succeeded','failed'].includes(job.status)) {
      if (job.status === 'failed') {
        ui.page = 'activity'
        ui.activity = 'jobs'
        notify('变更失败，请检查作业记录。')
      } else notify(ui.waiting.label + '已完成')
      ui.waiting = null
    }
  }
  render(true)
  schedule()
}
ui.refresh = refresh

const actions = {
  'toggle-password':(_,el)=>{
    const field = $('#password')
    const hidden = field.type === 'password'
    field.type = hidden ? 'text' : 'password'
    el.innerHTML = icon(hidden ? 'hide' : 'eye')
    el.title = hidden ? '隐藏密码' : '显示密码'
    el.setAttribute('aria-label',el.title)
    field.focus()
  },
  theme:id=>{
    ui.theme = id
    applyTheme()
    try { localStorage.setItem('hopaxis-theme',id) } catch {}
    if (ui.state) render(true)
    else $('.login-theme').innerHTML = themeTool()
  },
  logout:async()=>{ await request('/logout',{}); login() },
  refresh:async()=>{ await refresh(); notify('状态已刷新') },
  page:changePage,
  'back-to-list':()=>changePage('routes'),
  'select-service':id=>{
    ui.current = id
    ui.mobileDetail = true
    render(true)
    if (matchMedia('(max-width: 800px)').matches) window.scrollTo(0,0)
  },
  'select-resource':id=>{ui.resource=id; render()},
  'view-jobs':()=>{ui.activity='jobs'; changePage('activity')},
  'view-nodes':()=>{ui.resource='nodes'; changePage('resources')},
  'view-templates':()=>{ui.resource='templates'; changePage('resources')},
  period:id=>{ui.period=id; render()},
  scope:id=>{ui.traffic=id; render()},
  day:(_,el)=>focusDay(el),
  activity:id=>{ui.activity=id; render()},
  back, close, copy:copyFrom,
  'copy-address':async address=>{
    const success = await copy(address)
    if (success) notify('已复制入口地址')
    else open({title:'复制入口地址',body:copyField('copy-endpoint','入口地址',address)})
  },
  'show-address':id=>open({title:'落地服务',body:copyField('copy-endpoint','落地地址',id)}),
  enroll, revoke:id=>revoke(id,refresh), toggle, rollback,
  duplicate:id=>edit('services',id,true),
  'view-audit':async()=>{
    const events = await request('/audit')
    const names = {
      commit:'提交版本',apply:'应用变更',cancel:'取消作业',login:'登录',revoke:'撤销身份',
      enroll_token:'签发凭据',enrolled:'节点接入',renew:'续期',rolled_back:'已回退',
      create_key:'创建密钥',revoke_key:'撤销密钥',backup:'备份',
    }
    open({title:'最近的管理操作',wide:true,body:events?.length ? events.map(e=>html`<div class="record">
      <div class="between"><strong>${Object.hasOwn(names,e.action) ? names[e.action] : e.action}</strong><small>${stamp(e.at)}</small></div>
      <p>${e.actor}　${e.object}</p></div>`) : '暂无记录'})
  },
  'new-key':newKey,'delete-key':deleteKey,'cancel-job':cancelJob,
}
for (const kind in labels) {
  actions['new-'+kind] = ()=>edit(kind)
  actions['edit-'+kind] = id=>edit(kind,id)
  actions['delete-'+kind] = id=>remove(kind,id)
  actions['inspect-'+kind] = id=>inspect(kind,id)
}
for (const key of ['add-path','remove-path','add-hop','remove-hop']) {
  actions[key] = (_,el)=>editPath(key,el)
}

document.addEventListener('click',event=>{
  const el = event.target.closest('button[data-do]')
  if (!el || el.disabled) return
  const action = actions[el.dataset.do]
  if (action) guarded(()=>action(el.dataset.id,el))
})
document.addEventListener('input',event=>{
  if (event.target.id === 'search') {
    ui.search = event.target.value
    filterServices()
  }
})
document.addEventListener('change',event=>{
  const el = event.target
  if (el.dataset.filter) {
    ui[el.dataset.filter] = el.value
    render()
  } else if (el.matches('select') && el.closest('.sheet-form')) updateEditor(el.form)
})
document.addEventListener('pointerover',event=>focusDay(event.target))
document.addEventListener('focusin',event=>focusDay(event.target))
window.addEventListener('pageshow',event=>{
  if (event.persisted) location.reload()
})
refresh().catch(error=>login(error.status === 401 ? '' : error.message))
