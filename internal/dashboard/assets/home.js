import {html,$,icon} from './ui.js'
import {installI18n,installEnglish} from './console-preferences.js'
import {loginEnglish} from './console-login-en.js'
import {siteCard,siteGlobe} from './site-card.js'
import {installWidgets} from './plugin-widgets-host.js'
installEnglish({...loginEnglish,
 '管理登录':'Admin sign-in','站点导航':'Site navigation','服务状态':'Service status',
 '示意地球，可拖动或按方向键旋转':'Illustrative globe. Drag or use arrow keys to rotate.',
 '在新窗口打开':'Open in a new window','页面暂时无法加载。':'The page could not be loaded.','重试':'Retry'})
installI18n()
const root=$('#site')
async function load(){
 try{
  const res=await fetch('/api/v2/public/home',{cache:'no-store',credentials:'omit',redirect:'error',signal:AbortSignal.timeout(12000)})
  if(!res.ok)throw Error()
  const data=await res.json()
  document.title=data.title
  root.innerHTML=siteCard(data)
  siteGlobe(root)
  if(data.widgets_revision)installWidgets('public')
 }catch{
  root.innerHTML=html`<div class="hx-home-failure"><p role="alert" data-i18n>页面暂时无法加载。</p><button type="button" class="btn" data-i18n>${icon('refresh')}重试</button><a href="/admin" class="btn primary" data-i18n>管理登录</a></div>`
  $('button',root).onclick=e=>{e.currentTarget.disabled=true;load()}
 }
}
load()
