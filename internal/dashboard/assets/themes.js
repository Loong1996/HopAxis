import {html,$,$$,button,title,status,makeID,input,select,notice} from './ui.js'
import {request} from './state.js'
import {open,close,notify,ask} from './sheet.js'
import {t,refreshBrand,storedThemes,openLanguage} from './i18n.js'
import {readable} from './theme-library.js'
const layouts={classic:'侧边导航',compact:'紧凑布局',top:'顶部导航'}
const presets={blue:['#0750aa','#9ccaff'],teal:['#006259','#57d2c6'],violet:['#54329d','#c1a7ff']}
const market=()=>$('#theme-market')
const current=()=>market()?.payload
function view(){
  return html`${title('主题市场','预览浅色与深色外观，统一各端品牌。',html`<div class="actions">
    ${button('theme-library','本地方案','layers')}${button('theme-custom','从本地安装','add','primary')}</div>`)}
    <div id="theme-market"><p role="status" data-i18n>正在读取主题…</p></div>`
}

function preview(){
  return html`<div class="theme-pair" aria-hidden="true">
    ${['light','dark'].map(mode=>html`<div class="theme-sample" data-mode="${mode}">
      <strong translate="no"></strong><i></i><div><b></b><b></b><b></b></div>
    </div>`)}
  </div>`
}
function paint(el,p,brand,layout){
  if (!readable(p.light,p.dark)) return
  el.dataset.layout=layout
  for (const sample of $$('.theme-sample',el)){
    sample.style.setProperty('--sample-color',p[sample.dataset.mode])
    $('strong',sample).textContent=brand
  }
}
function render(el,data){
  el.payload=data
  const {installed,active,brand,layout,catalog}=data
  const cards=[...catalog,...Object.values(installed).filter(p=>!catalog.some(a=>a.id===p.id))]
  el.innerHTML=html`<section class="surface block theme-current">
    <div><small data-i18n>全局外观</small>
      ${active ? html`<h2 translate="no">${brand} · ${installed[active].name}</h2><span data-i18n>${layouts[layout]}</span>`
        : html`<h2 data-i18n>使用浏览器偏好</h2>`}</div>
    ${active && button('theme-reset','恢复默认外观','history','small')}</section>
    <div class="theme-cards">${cards.map(latest=>{
      const {id}=latest, item=installed[id], p=item||latest
      return html`<article class="surface block" data-theme-id="${id}">
        ${preview()}
        <div class="between"><h2 translate="no">${p.name} <small>v${p.version}</small></h2>
          ${item ? status(id===active?'使用中':'已安装',id===active?'ok':'muted') : status('可安装','muted')}</div>
        <small translate="no">${p.light} · ${p.dark}</small>
        <div class="actions">
          ${button('theme-preview','预览','eye','small',id)}
          ${item ? button('theme-publish','品牌与布局','','small primary',id) : button('theme-install','安装','add','small primary',id)}
          ${item && (latest.version>item.version || id.startsWith('custom-')) && button('theme-upgrade','升级','up','small',id)}
          ${item && active!==id && button('theme-uninstall','卸载','','small red',id)}
        </div>
      </article>`
    })}</div>`
  for (const card of $$('[data-theme-id]',el)){
    const id=card.dataset.themeId
    paint(card,installed[id]||catalog.find(p=>p.id===id),brand||'HopAxis',layout)
  }
}
async function mount(){
  const el=market()
  if (!el) return
  const data=await request('/themes')
  if (el.isConnected) render(el,data)
}
async function change(data,cmd){
  const updated=await request('/themes',{revision:data.revision,...cmd})
  close()
  if (market()) render(market(),updated)
  if (['publish','reset'].includes(cmd.action) || cmd.action==='upgrade'&&data.active===cmd.id) await refreshBrand()
  notify(t('主题设置已更新'))
}

function inspect(id,publish){
  const data=current()
  if (!data) return
  const p=data.installed[id]||data.catalog.find(a=>a.id===id)
  open({title:publish?'品牌与布局':'主题预览',body:html`
    <h3 translate="no">${p.name} · v${p.version}</h3>
    <div id="theme-demo">${preview()}</div>
    ${input('品牌名称','brand',data.brand||'HopAxis',html`maxlength="24" required`)}
    ${select('控制台布局','layout',Object.entries(layouts).map(([key,label])=>[key,t(label)]),data.layout)}
    ${notice(publish?'发布到控制台、客户门户、收银台和状态页。手机保留原有导航。':'仅在此预览，不会更改任何设置。')}`,
    apply:'全局发布',confirm:publish ? f=>change(data,{action:'publish',id,brand:f.get('brand').trim(),layout:f.get('layout')}) : null})
  const el=$('#theme-demo'),form=el.closest('form')
  const update=()=>paint(el,p,form.elements.brand.value||'HopAxis',form.elements.layout.value)
  form.oninput=update
  update()
}
function custom(id){
  const data=current()
  if (!data) return
  const profiles=storedThemes()
  if (!profiles.length) {
    openLanguage()
    $('#theme-library').open=true
    $('#theme-name').focus()
    return
  }
  const old=data.installed[id]
  const key=old ? id : makeID('custom-')
  const pack=()=>{
    const p=profiles[$('#sheet [name=profileIndex]').value]
    const [light,dark]=presets[p.color]||[p.light,p.dark]
    return {id:key,name:p.name,version:(old?.version||0)+1,light,dark}
  }
  open({title:old?'升级主题包':'从本地安装',body:html`
    ${old && html`<h3 translate="no">${old.name} · v${old.version} → v${old.version+1}</h3>`}
    ${select('本地方案','profileIndex',profiles.map((p,i)=>[String(i),p.name]),'0',html`translate="no"`)}
    <div id="theme-demo">${preview()}</div>
    ${notice('仅复制方案名与配色。语言、明暗偏好和本地品牌名称均保留在浏览器中。')}
    ${old && id===data.active && notice('正在使用此主题，升级将同步更新全站配色。','warn')}`,
    apply:old?'升级':'安装',confirm:()=>change(data,{action:old?'upgrade':'install',id:key,package:pack()})})
  const update=()=>paint($('#theme-demo'),pack(),data.brand||'HopAxis',data.layout)
  $('#sheet [name=profileIndex]').onchange=update
  update()
}
function confirmChange(action,id){
  const data=current()
  if (!data) return
  if (action==='upgrade' && id.startsWith('custom-')) return custom(id)
  const p=data.catalog.find(a=>a.id===id)||data.installed[id]
  const labels={upgrade:'升级',uninstall:'卸载',reset:'恢复默认外观'}
  const label=labels[action]
  const body=action==='reset' ? notice('各端将恢复浏览器偏好，已安装主题仍会保留。')
    : html`<h3 translate="no">${p.name} · v${p.version}</h3>
      ${action==='upgrade' && html`<div id="theme-demo">${preview()}</div>`}
      ${action==='upgrade' && id===data.active && notice('正在使用此主题，升级将同步更新全站配色。','warn')}`
  ask(label,body,label,()=>change(data,{action,id}),action!=='upgrade')
  if (action==='upgrade') paint($('#theme-demo'),p,data.brand||'HopAxis',data.layout)
}
const actions={
  'theme-library':()=>{openLanguage();$('#theme-library').open=true},
  'theme-custom':()=>custom(''),
  'theme-install':id=>change(current(),{action:'install',id}),
  'theme-preview':id=>inspect(id,false),
  'theme-publish':id=>inspect(id,true),
  'theme-upgrade':id=>confirmChange('upgrade',id),
  'theme-uninstall':id=>confirmChange('uninstall',id),
  'theme-reset':()=>confirmChange('reset','')
}
export default {id:'themes',label:'主题市场',group:'系统运维',icon:'display',view,mount,actions}
