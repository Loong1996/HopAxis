// Allowed display slots are deliberately separate from business data. No
// selectors, URLs, object paths or markup come from a theme.
import {$,$$} from './ui.js'
import {readable,safeName} from './theme-library.js'

export const destinations={console:'控制台',login:'控制台登录',portal:'客户门户',pay:'收银台',status:'公开状态页'}
export const layouts={classic:'侧边导航',compact:'紧凑布局',top:'顶部导航'}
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
let publication=null,observer

function design(data){
  const next={}
  if (!data || typeof data!=='object') return next
  if (safeName(data.login,48)) next.login=data.login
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

function applyPage(){
  const root=document.documentElement
  const page=({'/portal':'portal','/pay':'pay','/status':'status'})[location.pathname]||($('#login')?'login':'console')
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
export function applySiteTheme(next,admin){
  if (publication===next) {
    if (next) applyPage()
    return
  }
  const old=publication
  publication=next
  observer?.disconnect()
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
  const target=$('#shell,#portal')
  if (target && next) {
    observer??=new MutationObserver(applyPage)
    observer.observe(target,{childList:true})
  }
  if (admin?.state && ['resources','routes'].includes(admin.page) && !admin.editing &&
      JSON.stringify(old?.design)!==JSON.stringify(next?.design)) admin.redraw?.()
}
