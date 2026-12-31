import { html, $, $$, tool, button, icon } from './ui.js'
import { ui, request, loadState, activeJob } from './state.js'
import { close, notify, guarded, report } from './sheet.js'
import { installI18n, setTheme, themeTool } from './console-preferences.js'
import { dismissResult } from './feedback.js'

const shell = $('#shell')
installI18n({ui})
let epoch = 0
let pollTimer
let panel, loading

function login(message = '') {
  panel?.syncStaff(null)
  close()
  document.documentElement.classList.remove('staff-mode')
  epoch++
  clearTimeout(pollTimer)
  dismissResult()
  $('#toast').classList.remove('visible')
  Object.assign(ui, {state:null,earth:null,routePager:null,page:'routes',current:'',resource:'nodes',search:'',routeFilter:'all',routeView:'map',mapAccess:false,sort:'name',descending:false,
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
      ${ui.portal!==false&&html`<a href="/portal" class="portal-login">进入用户中心 ${icon('next')}</a>`}
    </form>
  </main>`
  $('#password').focus({ preventScroll:true })
}
window.addEventListener('session-expired',()=>login('会话已过期，请重新登录。'))
document.addEventListener('submit',event=>{
  if (event.target.id !== 'login') return
  event.preventDefault()
  guarded(async()=>{
    const turn = epoch
    try {
      const otp=$('#admin-otp')
      const credentials={username:$('#admin-name').value.trim(),password:$('#password').value}
      if (!otp.hidden) credentials.otp=otp.value.trim()
      await request('/login',credentials)
      if (turn !== epoch) return
      $('#password').value = ''
      otp.value=''
    } catch (error) {
      if (turn !== epoch) return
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

// Moving the inert links in place preserves the cascade. Wait for all sheets,
// including staff restrictions, before mounting any application content.
function loadConsole() {
  const pending = [import('./console.js')]
  for (const template of $$('template[data-console]')) {
    for (const link of $$('link',template.content)) {
      pending.push(new Promise((resolve,reject)=>{
        link.onload = resolve
        link.onerror = reject
      }))
    }
    template.replaceWith(template.content)
  }
  return Promise.all(pending)
}
function loadError() {
  // An ES module fetch failure can be cached for the life of the document.
  // Offer a clean reload or sign out without asking for credentials again.
  shell.innerHTML = html`<main class="startup">
    <p role="alert" data-i18n>控制台资源加载失败，请重新加载页面。</p>
    <div>${button('reload','重新加载','refresh','primary')} ${button('logout','退出登录')}</div>
  </main>`
  $('[data-do=reload]').focus()
}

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
  try { data = await loadState(background) }
  catch (error) {
    if (turn !== epoch) return
    if (ui.state && error.status !== 401) {
      panel.unavailable()
      schedule()
    }
    throw error
  }
  if (turn !== epoch || (background && !canRefresh())) return
  if (!panel) {
    loading ??= loadConsole()
    try {
      const [loaded] = await loading
      if (turn !== epoch) return
      panel = loaded
    } catch {
      if (turn === epoch) loadError()
      return
    }
  }
  panel.update(data,background)
  schedule()
}
ui.refresh = refresh

const actions = {
  reload:()=>location.reload(),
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
    if (ui.state) panel.render(true)
    else $('.login-theme [data-do="theme"]')?.focus()
  },
  logout:async()=>{ await request('/logout',{}); login() },
  refresh:async()=>{ await refresh(); notify('状态已刷新') },
  // Pass the actual trigger. WebKit does not always focus a clicked button.
  period:(id,el)=>{ui.period=id; panel.render(true,el)},
  scope:(id,el)=>{ui.traffic=id; panel.render(true,el)},
}
document.addEventListener('click',event=>{
  const el = event.target.closest('button[data-do]')
  if (!el || el.disabled) return
  const action = actions[el.dataset.do] || (ui.state && panel.actions[el.dataset.do])
  if (action) guarded(()=>action(el.dataset.id,el))
})
document.addEventListener('change',event=>{
  const el = event.target
  if (ui.state && el.matches('select[data-filter]')) {
    ui[el.dataset.filter] = el.value
    panel.render(true,el)
  }
})
window.addEventListener('pageshow',event=>{
  if (event.persisted) location.reload()
})
refresh().catch(error=>login(error.status === 401 ? '' : error.message))
