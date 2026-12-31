// Allowed display slots are deliberately separate from business data. No
// selectors, URLs, object paths or markup come from a theme.
import {$,$$,html,icon} from './ui.js'
import {readable,safeName} from './theme-library.js'

export const destinations={console:'控制台',login:'控制台登录',portal:'客户门户',pay:'收银台',status:'公开状态页'}
export const layouts={classic:'侧边导航',compact:'紧凑布局',top:'顶部导航',xboard:'Xboard 布局'}
export const templates={
  console:{normal:'标准宽度',wide:'宽屏'},
  login:{center:'居中登录',split:'分栏登录'},
  ...Object.fromEntries(['portal','pay','status'].map(page=>[page,{columns:'并排展示',stack:'纵向排列'}]))
}
export const styleBounds={radius:['圆角半径',4,32],gap:['区块间距',10,28],pad:['面板内边距',16,32],rail:['侧栏宽度',200,260]}
export const wallpapers={login:'仅登录页使用上传图片',site:'全站使用上传图片',orbit:'轨道',dawn:'晨光'}
export const effects={none:'不启用',ripple:'点击波纹',drift:'壁纸缓动',both:'波纹与缓动'}
export const shapes={soft:'适中圆角',square:'小圆角',round:'大圆角'}
export const bindings={
  node_fields:{address:'对外地址',drivers:'启用驱动',pool:'端口池',limit:'节点共享限速',version:'Node 版本',last_seen:'上次上报'},
  route_fields:{port:'入口监听端口',entries:'入口数量',rate:'上传 / 下载限速',usage:'本月入口用量',target:'落地地址',protocol:'协议'},
  route_sections:{topology:'路径拓扑',summary:'线路摘要',addresses:'连接地址',details:'访问权限与更多参数'},
  portal_sections:{summary:'订阅概览',entries:'我的入口',help:'用量说明与选购'},
}
export const defaultBinding=key=>Object.keys(bindings[key]).slice(0,key.endsWith('_fields')?4:undefined)
const imageHash=v=>typeof v==='string' && /^[a-f0-9]{64}$/.test(v)
const imagePath=(role,digest)=>'/api/v2/public/theme/'+role+'/'+digest
let publication=null,observer,accountStarted=false
function syncPage(){
  if(publication) applyPage()
  if (accountStarted || $('.console,.portal-shell,#pay-lookup')) {
    accountStarted=true
    import('./theme-account.js').then(m=>m.syncAccount()).catch(()=>{})
  }
}
function mount(){
  const target=$('#shell,#portal,#pay-body')
  if(!target||observer)return
  observer=new MutationObserver(syncPage)
  observer.observe(target,{childList:true})
  syncPage()
}
function sheet(name,enabled){
  let link=$('link[data-theme-sheet="'+name+'"]')
  if(!enabled){link?.remove();return}
  if(link)return
  link=document.createElement('link')
  link.rel='stylesheet'
  link.href='/assets/'+name+'.css'
  link.dataset.themeSheet=name
  document.head.append(link)
}
function decorate(next){
  const root=document.documentElement,d=next?.design||{}
  const xb=next?.layout==='xboard'
  sheet('xboard',xb)
  sheet('theme-surface',!!(xb||d.wallpaper||d.effects||d.styles||d.template))
  for(const [page] of Object.entries(templates)){
    const value=d.template?.[page]||(xb&&page==='login'?'split':'')
    if(value)root.setAttribute('data-theme-'+page,value)
    else root.removeAttribute('data-theme-'+page)
  }
  for(const key of Object.keys(styleBounds)){
    if(d.styles?.[key])root.style.setProperty('--theme-'+key,d.styles[key]+'px')
    else root.style.removeProperty('--theme-'+key)
    root.toggleAttribute('data-theme-'+key,!!d.styles?.[key])
  }
  if(d.wallpaper&&d.wallpaper!=='login')root.dataset.themeWallpaper=d.wallpaper
  else delete root.dataset.themeWallpaper
  if(d.effects&&d.effects!=='none')root.dataset.themeEffects=d.effects
  else delete root.dataset.themeEffects
  if(!root.dataset.themeEffects) $('.theme-ripple')?.remove()
}
export function ripple(event,effect,box=document.body){
  if(!['ripple','both'].includes(effect)||document.documentElement.dataset.themeMotion==='off'||
     matchMedia('(prefers-reduced-motion: reduce)').matches||!event.detail)return
  $('.theme-ripple',box)?.remove()
  const wave=document.createElement('i')
  wave.setAttribute('aria-hidden','true')
  wave.className='theme-ripple'
  wave.style.left=event.clientX+'px'
  wave.style.top=event.clientY+'px'
  box.append(wave)
  setTimeout(()=>wave.remove(),650)
}


function design(data){
  const next={}
  if (!data || typeof data!=='object') return next
  if (safeName(data.login,48)) next.login=data.login
  for (const [key,values] of Object.entries({wallpaper:wallpapers,effects})){
    if(typeof data[key]==='string'&&Object.hasOwn(values,data[key]))next[key]=data[key]
  }
  for(const [key,[,min,max]] of Object.entries(styleBounds)){
    const value=data.styles?.[key]
    if(Number.isInteger(value)&&value>=min&&value<=max)(next.styles??={})[key]=value
  }
  for(const [page,values] of Object.entries(templates)){
    const name=data.template?.[page]
    if(typeof name==='string'&&Object.hasOwn(values,name))(next.template??={})[page]=name
  }
  if (typeof data.shape==='string' && Object.hasOwn(shapes,data.shape)) next.shape=data.shape
  for (const [name,fields] of Object.entries(bindings)){
    const keys=data[name], max=Object.keys(fields).length
    if (Array.isArray(keys) && keys.length>0 && keys.length<=max && new Set(keys).size===keys.length &&
        (!name.endsWith('_sections') || keys.length===max) && keys.every(k=>typeof k==='string' && Object.hasOwn(fields,k))) next[name]=keys
  }
  for (const page of Object.keys(destinations)) {
    const pair=data.pages?.[page]
    if (pair && readable(pair.light,pair.dark)) (next.pages??={})[page]={light:pair.light,dark:pair.dark}
  }
  return next
}
export function siteTheme({brand,layout,light,dark,design:options,logo,background}){
  if (!safeName(brand,24) || typeof layout!=='string' || !Object.hasOwn(layouts,layout) || !readable(light,dark)) return null
  return {brand,layout,light,dark,design:design(options),logo:imageHash(logo)?logo:'',background:imageHash(background)?background:''}
}
export const nodeTheme=()=>publication?.design.node_fields
export function themeParts(name,parts){
  return (publication?.design[name]||defaultBinding(name)).map(key=>parts[key])
}

export function orderPortal(box){
  if (!box) return
  const order=publication?.design.portal_sections||defaultBinding('portal_sections')
  const slots=$$(':scope > [data-theme-slot]',box)
  const sorted=order.flatMap(k=>slots.filter(el=>el.dataset.themeSlot===k))
  // Never replace the search form or reset the customer's pagination.
  if (sorted.some((el,i)=>el!==slots[i])) box.append(...sorted)
}

// Keep all real portal tabs, their unread counts and keyboard focus targets.
// The disclosure is visible only at the narrow breakpoint in xboard.css.
function portalMenu(){
  const nav=$('#portal-nav'),existing=$('#theme-menu')
  if (!nav||publication?.layout!=='xboard') {
    existing?.remove()
    document.removeEventListener('click',portalToggle,true)
    document.removeEventListener('keydown',portalEscape)
    return
  }
  if(existing)return
  const menu=document.createElement('button')
  menu.type='button'
  menu.id='theme-menu'
  menu.setAttribute('aria-controls','portal-nav')
  menu.setAttribute('aria-expanded','false')
  menu.innerHTML=html`${icon('rows')}<span data-i18n>用户中心菜单</span>${icon('down')}`
  nav.before(menu)
  document.addEventListener('click',portalToggle,true)
  document.addEventListener('keydown',portalEscape)
}
function portalEscape(event){
  if(event.key!=='Escape'||event.defaultPrevented||event.isComposing||$('dialog[open]'))return
  const menu=$('#theme-menu')
  if(menu?.offsetWidth&&menu.getAttribute('aria-expanded')==='true'&&
    (menu===event.target||event.target.closest?.('#portal-nav'))){
    menu.setAttribute('aria-expanded','false')
    menu.focus({preventScroll:true})
  }
}
function portalToggle(event){
  const menu=$('#theme-menu')
  if(!menu?.offsetWidth)return
  const trigger=event.target.closest('button')
  if(trigger===menu){
    const open=menu.getAttribute('aria-expanded')!=='true'
    menu.setAttribute('aria-expanded',String(open))
    if(open){
      const nav=$('#portal-nav')
      const top=nav.getBoundingClientRect().top
      if(top<menu.getBoundingClientRect().bottom-1||top>innerHeight-90)nav.scrollIntoView({block:'start'})
    }
  }
  else if(trigger?.dataset.do==='portal-menu')menu.setAttribute('aria-expanded','true')
  else if(trigger?.closest('#portal-nav') && trigger.dataset.do!=='menu-toggle' && !trigger.disabled)menu.setAttribute('aria-expanded','false')
}
function applyPage(){
  if($('#portal'))portalMenu()
  const root=document.documentElement
  const page=({'/portal':'portal','/pay':'pay','/status':'status','/monitor':'status'})[location.pathname]||($('#login')?'login':'console')
  const pair=publication?.design.pages?.[page]||publication
  if (pair) {
    root.style.setProperty('--custom-light',pair.light)
    root.style.setProperty('--custom-dark',pair.dark)
  }
  const logo=publication?.logo?imagePath('logo',publication.logo):'/assets/logo.svg'
  for (const el of $$('.brand img,.login > img,.sb-public > header > img')){
    if (el.getAttribute('src')!==logo) el.src=logo
  }
  const favicon=$('link[rel=icon]')
  if (favicon && favicon.getAttribute('href')!==logo) {
    favicon.type=publication?.logo?'image/png':'image/svg+xml'
    favicon.href=logo
  }
  const login=$('#login,#portal-login')
  if (!login) return
  let line=$('.theme-tagline',login)
  const caption=publication?.design.login
  if (!caption) { line?.remove();return }
  if (!line) {
    line=document.createElement('p')
    line.className='theme-tagline'
    line.setAttribute('translate','no')
    $('h1',login).after(line)
  }
  if (line.textContent!==caption) line.textContent=caption
}
function clickEffect(event){
  if(!event.target.closest('dialog'))ripple(event,publication?.design.effects)
}
export function applySiteTheme(next,admin){
  mount()
  if (publication===next) {
    if (next) applyPage()
    return
  }
  const old=publication
  publication=next
  decorate(next)
  document.removeEventListener('click',clickEffect)
  if(['ripple','both'].includes(next?.design.effects))document.addEventListener('click',clickEffect)
  const root=document.documentElement
  if (next?.design.shape) root.dataset.themeShape=next.design.shape
  else delete root.dataset.themeShape
  if (next?.background) {
    root.style.setProperty('--theme-background','url("'+imagePath('background',next.background)+'")')
    root.dataset.themeBackground='true'
  } else {
    root.style.removeProperty('--theme-background')
    delete root.dataset.themeBackground
  }
  applyPage()
  orderPortal($('#portal-home'))
  if (admin?.state && ['resources','routes'].includes(admin.page) && !admin.editing &&
      JSON.stringify(old?.design)!==JSON.stringify(next?.design)) admin.redraw?.()
}
