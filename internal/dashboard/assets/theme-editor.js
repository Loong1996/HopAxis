import {html,$,$$,input,select,check,icon,notice} from './ui.js'
import {t} from './i18n.js'
import {open} from './sheet.js'
import {readable,safeName} from './theme-library.js'
import {layouts,shapes,bindings,defaultBinding,destinations} from './theme-runtime.js'

const titles={route_sections:'线路详情顺序',portal_sections:'订阅页顺序',node_fields:'节点卡片字段',route_fields:'线路卡片字段'}
const choices=entries=>Object.entries(entries).map(([key,label])=>[key,t(label)])
// Compare page maps independently of their insertion order. Publishing an
// unchanged package should keep tracking its defaults on the next upgrade.
const canonical=value=>value && typeof value==='object' && !Array.isArray(value)
  ? Object.fromEntries(Object.keys(value).sort().map(k=>[k,canonical(value[k])])) : value
const same=(a,b)=>JSON.stringify(canonical(a))===JSON.stringify(canonical(b))
const colorError='对比度不足。浅色模式请选更深的颜色，深色模式请选更亮的颜色。'

export function preview(){
  return html`<div class="theme-pair" aria-hidden="true">
    ${['light','dark'].map(mode=>html`<div class="theme-sample" data-mode="${mode}">
      <strong translate="no"></strong><i></i><div><b></b><b></b><b></b></div>
    </div>`)}
  </div>`
}
export function paint(el,p,brand,layout){
  if (!readable(p.light,p.dark)) return
  el.dataset.layout=layout
  for (const sample of $$('.theme-sample',el)){
    sample.style.setProperty('--sample-color',p[sample.dataset.mode])
    $('strong',sample).textContent=brand
  }
}

function list(name,active){
  const options=bindings[name]
  const selected=active||defaultBinding(name)
  const all=[...selected,...Object.keys(options).filter(k=>!selected.includes(k))]
  const toggles=name.endsWith('_fields')
  return html`<details class="theme-fold" data-binding="${name}">
    <summary data-i18n>${titles[name]}</summary>
    <div class="theme-order">${all.map(k=>html`<div data-key="${k}">
      ${toggles?check(options[k],name+'-'+k,selected.includes(k)):html`<span data-i18n>${options[k]}</span>`}
      ${['up','down'].map(direction=>html`<button type="button" class="tool" data-move="${direction}"
        aria-label="${t(direction==='up'?'上移':'下移')+' '+t(options[k])}">${icon(direction)}</button>`)}
    </div>`)}</div>
    <small data-i18n>${toggles?'至少保留一个字段。名称、状态和操作始终可见。':'所有页区都会保留，可调整阅读顺序。'}</small>
  </details>`
}

export function swatches(name,p){
  return html`<div class="theme-swatches">
    ${['light','dark'].map(mode=>input(mode==='light'?'浅色模式强调色':'深色模式强调色',name+'-'+mode,p[mode],html`type="color"`))}
  </div>`
}

function pageColors(p,design){
  return html`<details class="theme-fold">
    <summary data-i18n>各端配色</summary>
    <small data-i18n>未单独设置的页面沿用主题配色。</small>
    ${Object.entries(destinations).map(([name,label])=>html`<div class="theme-page-color" data-destination="${name}">
      ${check(label,'override-'+name,!!design.pages?.[name])}
      ${swatches(name,design.pages?.[name]||p)}
    </div>`)}
  </details>`
}

function readDesign(form,base,strict){
  const d={},fields=form.elements
  const login=fields.login.value.trim()
  if (login) {
    if (strict && !safeName(login,48)) throw new Error(t('登录说明仅支持文字、数字、空格及常用连接符。'))
    d.login=login
  }
  if (base.shape || fields.shape.value!=='soft') d.shape=fields.shape.value
  for (const page of Object.keys(destinations)) {
    const enabled=fields['override-'+page].checked
    const pair={light:fields[page+'-light'].value,dark:fields[page+'-dark'].value}
    fields[page+'-light'].disabled=fields[page+'-dark'].disabled=!enabled
    if (!enabled) continue
    if (strict && !readable(pair.light,pair.dark)) throw new Error(t(destinations[page])+' · '+t(colorError))
    d.pages??={}
    d.pages[page]=pair
  }
  for (const group of $$('[data-binding]',form)){
    const name=group.dataset.binding
    const rows=$$('[data-key]',group)
    const keys=rows.filter(row=>$('input',row)?.checked!==false).map(row=>row.dataset.key)
    if (strict && !keys.length) throw new Error(t(titles[name])+' · '+t('请至少选择一个字段。'))
    if (base[name] || !same(keys,defaultBinding(name))) d[name]=keys
    rows.forEach((row,i)=>{
      $('[data-move=up]',row).disabled=i===0
      $('[data-move=down]',row).disabled=i===rows.length-1
    })
  }
  return d
}

// These pixels have already been decoded and re-encoded by the controller.
// A bitmap keeps previews private without relaxing the page's image CSP.
export async function drawImages(root,images){
  if (!images || !root?.isConnected) return
  for (const role of ['logo','background']) {
    if (!images[role]) continue
    const frame=document.createElement('figure')
    const label=document.createElement('figcaption')
    label.textContent=t(role==='logo'?'站点标志':'登录背景')
    frame.append(label)
    root.append(frame)
    try {
      const buffer=Uint8Array.from(atob(images[role]),c=>c.charCodeAt(0))
      const img=await createImageBitmap(new Blob([buffer]))
      const canvas=document.createElement('canvas')
      canvas.width=img.width
      canvas.height=img.height
      canvas.getContext('2d').drawImage(img,0,0)
      img.close()
      frame.prepend(canvas)
    } catch { label.textContent+=' · '+t('预览不可用') }
  }
}

export function editAppearance({data,p,publish,images,save}){
  const active=data.active===p.id
  const brand=(active&&data.brand)||p.brand||data.brand||'HopAxis'
  const layout=(active&&data.layout)||p.layout||data.layout
  const base=(active&&data.design)||p.design||{}
  open({title:publish?'品牌与布局':'主题预览',wide:true,body:html`<div class="theme-editor">
    <div id="theme-demo">
      <h3 translate="no">${p.name} · v${p.version}</h3>
      ${select('预览页面','destination',choices(destinations),'console')}
      ${preview()}
      <p class="theme-preview-caption" translate="no"></p>
      <div class="theme-pictures"></div>
      <div class="theme-outline"></div>
      <small class="theme-check" role="status" aria-live="polite"></small>
    </div>
    <div class="theme-controls">
      ${input('品牌名称','brand',brand,html`maxlength="24" required`)}
      ${input('登录说明','login',base.login||'',html`maxlength="48"`,'会公开显示在控制台和客户门户的登录页。')}
      <div class="theme-selects">${select('控制台布局','layout',choices(layouts),layout)}
        ${select('面板圆角','shape',choices(shapes),base.shape||'soft')}</div>
      ${pageColors(p,base)}
      ${Object.keys(titles).map(k=>list(k,base[k]))}
      ${notice(t(publish?'发布到控制台、客户门户、收银台和状态页。手机保留原有导航。':'仅在此预览，不会更改任何设置。'))}
    </div>
  </div>`,apply:'全局发布',confirm:publish?(_,form)=>{
    const d=readDesign(form,base,true)
    const design=same(d,p.design||{}) ? undefined:d
    return save({action:'publish',id:p.id,brand:form.elements.brand.value.trim(),layout:form.elements.layout.value,design})
  }:null})
  const el=$('#theme-demo'),form=el.closest('form'),f=form.elements
  const update=()=>{
    const d=readDesign(form,base,false),dest=f.destination.value
    const colors=d.pages?.[dest]||p
    const valid=readable(colors.light,colors.dark)
    paint(el,valid?colors:p,f.brand.value||'HopAxis',f.layout.value)
    el.dataset.shape=f.shape.value
    $('.theme-preview-caption',el).textContent=d.login||''
    $('.theme-check',el).textContent=valid?'':t(colorError)
    $('.theme-outline',el).innerHTML=html`${Object.keys(titles).map(name=>html`<div>
      <small data-i18n>${titles[name]}</small>
      <p>${(d[name]||defaultBinding(name)).map(k=>t(bindings[name][k])).join(' › ')||t('请至少选择一个字段。')}</p>
    </div>`)}`
  }
  form.oninput=e=>{
    const page=e.target.closest('[data-destination]')
    if (page) f.destination.value=page.dataset.destination
    update()
  }
  form.onclick=e=>{
    const key=e.target.closest('[data-move]')
    if (!key) return
    const row=key.closest('[data-key]')
    if (key.dataset.move==='up') row.previousElementSibling?.before(row)
    else row.nextElementSibling?.after(row)
    update()
    const focus=key.disabled?$('button:not(:disabled)',row):key
    focus?.focus()
  }
  update()
  drawImages($('.theme-pictures',el),images)
}
