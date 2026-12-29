import { html, $, $$, tool, button, icon, stamp, status } from './ui.js'
import { ui, request, normalize, activeJob, labels, find } from './state.js'
import { open, close, back, copy, copyField, copyFrom, notify, guarded, report } from './sheet.js'
import { installI18n, setTheme } from './i18n.js'
import { navigation, showSection, rememberPage, morePage, filterFeatures, canOpen, currentPage } from './navigation.js'
import { jobFeedback, syncResult, dismissResult, leaveSection } from './feedback.js'
import { routesPage, watchMaps, filterServices } from './routes.js'
import { resourcesPage, inspect, enroll, revoke } from './resources.js'
import { trafficPage, focusDay } from './traffic.js'
import { activityPage, settingsPage, jobDetails, newKey, deleteKey, cancelJob, downloadBackup, protectedBackup } from './admin.js'
import { edit, remove, toggle, rollback } from './changes.js'
import { editPath, updateEditor } from './editor.js'
import { modules, moduleById } from './modules.js'
import { installStaffScope } from './staff-scope.js'
import { adminFactorActions } from './admin-factor.js'
import { openBatch } from './batch.js'

const shell = $('#shell')
const themes = { system:'跟随系统', light:'浅色', dark:'深色' }
installI18n({ui})
const syncStaff=installStaffScope(ui)
function themeTool() {
  const dark = document.documentElement.dataset.dark === 'true'
  return tool('theme',dark ? '切换为浅色' : '切换为深色',dark ? 'sun' : 'moon',dark ? 'light' : 'dark')
}

const pages = {
  more:['更多','more',morePage],
  ...Object.fromEntries(modules.map(m=>[m.id,[m.label,m.icon,m.view]])),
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
  syncStaff(null)
  close()
  document.documentElement.classList.remove('staff-mode')
  epoch++
  clearTimeout(pollTimer)
  dismissResult()
  $('#toast').classList.remove('visible')
  Object.assign(ui, {state:null,routePager:null,page:'routes',current:'',resource:'nodes',search:'',routeFilter:'all',routeView:'map',sort:'name',descending:false,
    activity:'nodes',traffic:'host',period:'month',nodeFilter:'',serviceFilter:'',mobileDetail:false})
  document.title = '登录 HopAxis'
  shell.innerHTML = html`<main class="login-shell">
    <div class="login-theme"><button type="button" data-language class="tool" aria-label="语言">${icon('globe')}</button>${themeTool()}</div>
    <form id="login" class="glass login">
      <img src="/assets/logo.svg" width="80" height="80" alt="">
      <h1>HopAxis</h1>
      <p>登录转发控制台</p>
      <label for="admin-name">管理员账号</label>
      <input type="text" id="admin-name" name="username" value="admin" maxlength="32" required autocomplete="username" autocapitalize="off" spellcheck="false">
      <label for="password">管理员密码</label>
      <div class="password">
        ${icon('lock')}
        <input id="password" name="password" type="password" autocomplete="current-password" required placeholder="输入管理密码">
        ${tool('toggle-password','显示密码','eye')}
      </div>
      <label for="admin-otp" hidden>动态码或恢复码</label>
      <input id="admin-otp" type="text" name="otp" spellcheck="false" autocapitalize="off" autocomplete="one-time-code" maxlength="128" hidden>
      <div id="login-error" class="error" role="alert" ${message ? '' : 'hidden'}>${message}</div>
      <button type="submit" class="btn primary">登录</button>
      <small>${icon('globe')}${location.host}</small>
      <a href="/portal" class="portal-login">进入用户中心 ${icon('next')}</a>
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
      const otp=$('#admin-otp')
      const credentials={username:$('#admin-name').value.trim(),password:$('#password').value}
      if (!otp.hidden) credentials.otp=otp.value.trim()
      await request('/login',credentials)
      $('#password').value = ''
      otp.value=''
    } catch (error) {
      report(error)
      const otp=$('#admin-otp')
      if (error.status===428 || !otp.hidden) {
        $('label[for=admin-otp]').hidden=false
        otp.hidden=false
        otp.required=true
        otp.value=''
        otp.focus()
      } else $('#password').select()
      return
    }
    await refresh()
  })
})

function render(keep = false) {
  if (!ui.state) return
  const openSections = keep ? $$('main details').map(d=>d.open) : []
  const navTop=$('.nav-scroll')?.scrollTop
  const featureQuery=keep ? $('#feature-search')?.value : ''
  const scroll = keep ? $$('.service-list,.map-scroll,.table-scroll').map(el=>[el.scrollLeft,el.scrollTop]) : []
  const active = document.activeElement
  const search = keep && active?.id==='search' && [active.selectionStart,active.selectionEnd]
  const { version, revision, nodes } = ui.state
  const online = nodes.filter(n=>n.online).length
  const [label,,view] = pages[ui.page]
  shell.innerHTML = html`<div class="console">
    ${navigation(themeTool(),failed)}
    <div class="content">
      <aside id="unavailable" role="alert" hidden>无法同步控制器，正在显示上次获取的数据。${button('refresh','重试','refresh','small plain')}</aside>
      ${jobFeedback()}
      <main tabindex="-1">${view()}</main>
      <footer>
        <div>${nodes.length ? status(online + ' / ' + nodes.length + ' 个节点在线',online===nodes.length?'ok':'warn') : status('控制器已连接','ok')}
          <span>${version}　配置版本 ${revision}</span></div>
        <time title="${stamp(ui.updated)}">更新于 ${new Date(ui.updated).toLocaleTimeString('zh-CN',{hour12:false})}</time>
      </footer>
    </div>
  </div>`
  document.title = ($('main h1')?.textContent || label) + ' · HopAxis'
  $('#unavailable').hidden = !failed
  $$('main details').forEach((d,i)=>{if(openSections[i])d.open=true})
  const rail=$('.nav-scroll')
  if (navTop!=null) rail.scrollTop=navTop
  const selected=$('[aria-current=page]',rail)
  if (selected && (!keep || navTop==null)) {
    const row=selected.getBoundingClientRect(), box=rail.getBoundingClientRect()
    if (row.bottom>box.bottom) rail.scrollTop += row.bottom - box.bottom + 4
    else if (row.top<box.top) rail.scrollTop -= box.top - row.top + 4
  }
  if (featureQuery && $('#feature-search')) {
    $('#feature-search').value=featureQuery
    filterFeatures(featureQuery)
  }
  $$('.service-list,.map-scroll,.table-scroll').forEach((el,i)=>{if (scroll[i]) el.scrollTo(...scroll[i])})
  if (search && $('#search')) {
    $('#search').focus({preventScroll:true})
    $('#search').setSelectionRange(...search)
  } else if (keep && active?.dataset.do && !ui.editing) {
    const replacement = $$('button[data-do]').find(el => el.offsetWidth && el.dataset.do===active.dataset.do && el.dataset.id===active.dataset.id)
    replacement?.focus({preventScroll:true})
  }
  document.documentElement.classList.toggle('staff-mode',!!ui.state.staff)
  if(ui.state.staff) {
    for(const el of $$('main button[data-do=activity],main button[data-do=page]')){
      const id=el.dataset.id==='nodes'?'activity':el.dataset.id
      if(!canOpen(id))el.hidden=true
    }
  }
  watchMaps()
  const currentModule=moduleById.get(ui.page)
  if (currentModule?.mount) Promise.resolve().then(()=>currentModule.mount()).catch(e=>{
    if (e.status===401) login('会话已过期，请重新登录。')
    else if (ui.page===currentModule.id) report(e)
  })
}
function changePage(page,persist = true) {
  if (!ui.state) return
  close()
  $('#toast').classList.remove('visible')
  leaveSection()
  showSection(page)
  if (persist) rememberPage()
  render()
  window.scrollTo(0,0)
  $('main').focus({preventScroll:true})
}
window.addEventListener('popstate',()=>{
  if (ui.editing) { rememberPage(true); return }
  changePage(location.hash.slice(1),false)
})

function schedule() {
  clearTimeout(pollTimer)
  if (!ui.state) return
  pollTimer = setTimeout(async()=>{
    if (!canRefresh()) return schedule()
    try { await refresh(true) }
    catch (error) {
      if (error.status === 401) return login('会话已过期，请重新登录。')
      // refresh() preserves the previous state and displays the sync warning.
    }
    schedule()
  },activeJob() ? 1500 : 12000)
}
function canRefresh() {
  return !document.hidden && !ui.busy && !ui.editing &&
    !document.activeElement?.matches('input:not(#search),textarea,select') && !window.getSelection()?.toString()
}
async function refresh(background = false) {
  const turn = ++epoch
  let data
  try { data = normalize(await request('/state')) }
  catch (error) {
    if (turn !== epoch) return
    if (ui.state && error.status !== 401) {
      failed = true
      render(true)
      schedule()
    }
    throw error
  }
  if (turn !== epoch || (background && !canRefresh())) return
  if (syncStaff(data))return
  const first=!ui.state
  ui.state = data
  if (first) showSection(location.hash.slice(1))
  if (!canOpen(currentPage())) showSection('more')
  if (ui.nodeFilter && !find('nodes',ui.nodeFilter)) ui.nodeFilter = ''
  if (ui.serviceFilter && !find('services',ui.serviceFilter)) ui.serviceFilter = ''
  failed = false
  ui.updated = Date.now()
  syncResult()
  render(true)
  schedule()
}
ui.refresh = refresh
ui.redraw = ()=>render(true)
ui.navigate = changePage

const actions = {
  ...adminFactorActions,
  ...Object.assign({},...modules.map(m=>m.actions)),
  batch:openBatch,
  'backup-encrypted':protectedBackup,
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
    setTheme(id)
    if (ui.state) render(true)
    else $('.login-theme [data-do="theme"]')?.focus()
  },
  logout:async()=>{ await request('/logout',{}); login() },
  refresh:async()=>{ await refresh(); notify('状态已刷新') },
  page:id=>changePage(id),
  'back-to-list':()=>{ui.mobileDetail=false;render(true);window.scrollTo(0,0)},
  'select-service':id=>{
    leaveSection()
    ui.current = id
    ui.mobileDetail = true
    ui.routeView = 'map'
    render(true)
    window.scrollTo(0,0)
    $('.service-head h2')?.focus({preventScroll:true})
  },
  'route-view':id=>{ ui.routeView = id; ui.mobileDetail=false; render(true) },
  'route-sort':id=>{
    ui.descending = ui.sort===id ? !ui.descending : id==='usage'
    ui.sort=id
    render(true)
  },
  'route-filter':id=>{ui.routeFilter=id;ui.mobileDetail=false;render(true)},
  'clear-search':()=>{ui.search='';ui.routeFilter='all';render();$('#search')?.focus()},
  'service-usage':id=>{
    ui.nodeFilter='';ui.traffic='entry';ui.serviceFilter=id;ui.period='month'
    changePage('traffic')
  },
  'select-resource':id=>changePage(id==='nodes'?'resources':id),
  'view-jobs':()=>changePage('jobs'),
  'view-nodes':()=>changePage('resources'),
  'view-templates':()=>changePage('templates'),
  'use-template':id=>edit('services','',false,id),
  'show-line':id=>{
    ui.current = id
    ui.routeFilter = 'all'
    ui.search = ''
    ui.routeView = 'map'
    changePage('routes')
    if (matchMedia('(max-width:800px)').matches) {ui.mobileDetail=true;render(true)}
  },
  'job-details':jobDetails,
  'dismiss-result':dismissResult,
  'hide-toast':()=>$('#toast').classList.remove('visible'),
  period:id=>{ui.period=id; render()},
  scope:id=>{ui.traffic=id; render()},
  day:(_,el)=>focusDay(el),
  activity:id=>changePage(id==='nodes'?'activity':id),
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
  const backup = event.target.closest('a[data-backup]')
  if (backup) {
    event.preventDefault()
    guarded(()=>downloadBackup(backup))
    return
  }
  const el = event.target.closest('button[data-do]')
  if (!el || el.disabled) return
  const action = actions[el.dataset.do]
  if (action) guarded(()=>action(el.dataset.id,el))
})
matchMedia('(max-width: 800px)').addEventListener('change',()=>{
  if (ui.page==='routes' && ui.state) render(true)
})
document.addEventListener('keydown', event=>{
  if (event.isComposing || ui.busy || ui.editing || !ui.state || $('dialog[open]')) return
  if ((event.metaKey || event.ctrlKey) && event.key.toLowerCase()==='k') {
    event.preventDefault()
    if (ui.page!=='more') changePage('more')
    $('#feature-search')?.select()
  } else if (event.target.id==='feature-search' && event.key==='Enter') {
    event.preventDefault()
    $('.feature-groups .module-link:not([hidden])')?.click()
  }
})
document.addEventListener('input',event=>{
  if (event.target.id==='feature-search') filterFeatures(event.target.value)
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
