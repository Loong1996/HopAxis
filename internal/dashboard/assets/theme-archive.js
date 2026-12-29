import {html,$,button,input,notice,details,makeID} from './ui.js'
import {t} from './i18n.js'
import {request} from './state.js'
import {open} from './sheet.js'
import {defaultAccents,readable} from './theme-library.js'
import {destinations,layouts,bindings} from './theme-runtime.js'
import {preview,paint,swatches,drawImages} from './theme-editor.js'

async function encode(file,limit){
  if (!file?.name) return undefined
  if (!file.size || file.size>limit) throw new Error(t('文件为空或超出大小限制。'))
  const bytes=new Uint8Array(await file.arrayBuffer())
  let text=''
  for (let i=0;i<bytes.length;i+=8192) text+=String.fromCharCode(...bytes.subarray(i,i+8192))
  return btoa(text)
}

export async function downloadTheme(data,id){
  const result=await request('/themes/archive',{action:'export',id,revision:data.revision})
  const bytes=Uint8Array.from(atob(result.bundle),c=>c.charCodeAt(0))
  const link=document.createElement('a')
  link.href=URL.createObjectURL(new Blob([bytes],{type:'application/zip'}))
  link.download=result.id+'.zip'
  link.click()
  setTimeout(()=>URL.revokeObjectURL(link.href),30000)
}

function review(data,{package:p,images,sha256},save,source){
  const old=data.installed[p.id], active=data.active===p.id
  const d=p.design||{}, header=old?'升级':'安装'
  const rows=[
    ['包标识',p.id],['版本',old?'v'+old.version+' → v'+p.version:'v'+p.version],
    ['来源',source?source.source+' / '+source.version:t('本地文件')],
    ['SHA-256',source?.sha256||sha256],['公钥指纹',source?.fingerprint],
    ['品牌名称',p.brand],['登录说明',d.login],['控制台布局',p.layout&&t(layouts[p.layout])],
    ...Object.entries(d.pages||{}).map(([page,v])=>[destinations[page],v.light+' / '+v.dark]),
    ...Object.entries({node_fields:'节点卡片字段',route_fields:'线路卡片字段',route_sections:'线路详情顺序',portal_sections:'订阅页顺序'})
      .map(([name,title])=>[title,d[name]?.map(k=>t(bindings[name][k])).join(' › ')]),
  ].filter(([,v])=>v)
  open({title:'核对主题包',push:true,body:html`<h3 translate="no">${p.name}</h3>
    <div id="theme-demo">${preview()}<div class="theme-pictures"></div></div>
    <div class="theme-meta">${details(rows.map(([k,v])=>[k,html`<span translate="no">${v}</span>`]))}</div>
    ${old&&p.version<=old.version?notice('已安装相同或更高版本。','warn'):
      active?notice('升级将更新全站配色、图片和未覆盖的布局。','warn'):
      notice('安装后仍需在「品牌与布局」中发布。')}`,
    apply:header,confirm:old&&p.version<=old.version?null:()=>save(old?'upgrade':'install',p.id,sha256)})
  paint($('#theme-demo'),d.pages?.console||p,p.brand||data.brand||'HopAxis',p.layout||data.layout)
  drawImages($('#theme-demo .theme-pictures'),images)
}

export function archive(data,save,create=false,upgradeID=''){
  const id=makeID('custom-')
  open({title:create?'新建主题包':'导入 ZIP',body:create?html`
    ${input('方案名称','name','',html`maxlength="32" required`)}
    ${swatches('base',defaultAccents)}
    ${input('站点标志','logo','',html`type="file" accept="image/png,.png"`,'PNG，最大 512 × 512，256 KiB。')}
    ${input('登录背景','background','',html`type="file" accept="image/png,image/jpeg,.png,.jpg,.jpeg"`,'PNG 或 JPEG，最大 2048 × 2048，1 MiB。')}
    ${notice('图片可选。发布后，任何人都能看到品牌、图片和登录说明。')}`:html`
    ${upgradeID&&html`<code>${upgradeID}</code>`}
    ${input('主题压缩包','zip','',html`type="file" accept="application/zip,.zip" required`,'ZIP 最大 1.5 MiB。根目录包含 theme.json，可附带 logo.png 和 login.png 或 login.jpg。')}
    ${notice('请先核对来源。ZIP 为本地副本，不保留签名身份。')}`,apply:'核对主题包',
    confirm:async f=>{
      let payload
      if (create){
        const light=f.get('base-light'),dark=f.get('base-dark')
        if (!readable(light,dark)) throw new Error(t('对比度不足。浅色模式请选更深的颜色，深色模式请选更亮的颜色。'))
        payload={package:{id,name:f.get('name').trim(),version:1,light,dark},
          logo:await encode(f.get('logo'),256<<10),background:await encode(f.get('background'),1<<20)}
      } else payload={bundle:await encode(f.get('zip'),1536<<10)}
      const result=await request('/themes/archive',{action:'preview',...payload})
      const key=result.package.id
      if (upgradeID && upgradeID!==key) throw new Error(t('请选择相同标识的更高版本。'))
      if (data.origins?.[key]) throw new Error(t('该主题已绑定签名来源，请从应用市场升级。'))
      review(data,result,(action,id,sha256)=>save({action,id,sha256,...payload},'/themes/archive'))
    }})
}

export async function signedCatalog(data,save,target=''){
  const {catalog,blocked}=await request('/market')
  const offers=catalog.filter(p=>p.kind==='theme' && (!target||p.id===target))
  open({title:'签名主题',body:html`
    ${notice('在应用市场同步签名目录。安装时控制器会重新核对来源、版本和摘要。')}
    ${!offers.length&&notice('当前签名目录暂无此主题。','warn')}
    ${offers.map(p=>{
      const old=data.installed[p.id]
      return html`<div class="record theme-offer">
        <div class="between">
          <h3 translate="no">${p.name} · v${p.theme.revision}</h3>
          ${!blocked[p.sha256]&&(!old||old.version<p.theme.revision)&&button('theme-offer','核对主题包','eye','small',p.id)}
        </div>
        <small translate="no">${p.source} / ${p.id} · ${p.theme.light} · ${p.theme.dark}</small>
        ${blocked[p.sha256]?notice(blocked[p.sha256],'warn'):old&&old.version>=p.theme.revision&&notice(t('已安装相同或更高版本。'))}
      </div>`
    })}`,secondary:button('theme-market-link','应用市场','grid','small')})
  $('#sheet .sheet-body').themeOffer=async id=>{
    const item=offers.find(p=>p.id===id)
    if (!item || blocked[item.sha256]) return
    const {theme}=item
    const info=theme.bundle?await request('/themes/archive',{action:'preview',bundle:theme.bundle}):
      {package:{id,name:item.name,version:theme.revision,light:theme.light,dark:theme.dark}}
    review(data,info,(action,id)=>save({action,id,sha256:item.sha256}),item)
  }
}
