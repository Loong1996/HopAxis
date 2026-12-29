import { $, $$, size, html, button, notice, status, input, select, stamp, details } from './ui.js'
import { request } from './state.js'
import { open, close, notify, ask } from './sheet.js'

const categories={general:'一般咨询',service:'线路故障',billing:'订单与计费',account:'账户安全'}
const priorities={normal:'普通',high:'紧急',low:'低'}
const states={open:'待回复',answered:'已回复',closed:'已关闭'}
const desks=new WeakMap()
const when=at=>stamp(at*1000)
const scope=()=>desks.get($('#ticket-desk'))
const service=(s,id)=>s.data.plans.find(p=>p.id===id)?.body.name||'历史套餐'
const field=(label,name,values,value)=>select(label,name,Object.entries(values),value)
const text=html`<label class="field">内容<textarea name="text" maxlength="4000" required rows="5"></textarea></label>
 ${notice('请勿粘贴支付密钥、密码或令牌。')}`
const options=t=>html`<div class="fields">${field('分类','category',categories,t?.category)}${field('优先级','priority',priorities,t?.priority)}</div>`
const upload=enabled=>enabled&&html`<label class="field">附件（可选）
 <input type="file" name="file" multiple accept=".txt,.log,.png,.jpg,.jpeg,.pdf"><small>PNG、JPEG、普通 PDF 或 UTF-8 txt/log。图片最多 419 万像素。每个最多 2 MiB，每次最多 3 个、共 4 MiB，每张工单最多 6 个、共 8 MiB。请先移除凭据。</small></label>`

export function ticketDesk(){
 return html`<div id="ticket-desk"><p role="status">正在读取工单…</p></div>`
}
export async function mountTickets(data,refresh,admin=false){
 const box=$('#ticket-desk')
 if(!box||!data.ticket_tools)return
 const account=admin?'':data.accounts[0].id
 const path=admin?'/commerce/tickets':'/portal/tickets'
 const result=await request(path+(admin?'':'?account='+encodeURIComponent(account)))
 if(!box.isConnected)return
 const s={box,data,admin,refresh,account,path,...result}
 desks.set(box,s)
 box.innerHTML=html`<div class="between"><h3>工单</h3>
  ${admin?html`<div class="actions">${button('ticket-library','管理快捷回复','edit','small')}${button('ticket-policy',s.attachments?'关闭附件':'开启附件','settings','small')}</div>`:
   button('biz-new-ticket','提交工单','add','small primary')}</div>
  <div class="ticket-filters">
   ${input(admin?'主题、编号或邮箱':'主题或编号','q','',html`type="search" maxlength="100"`)}
   ${field('状态','state',{'':'全部',unread:'未读',...states})}
   ${field('分类','category',{'':'全部',...categories})}
   ${field('优先级','priority',{'':'全部',...priorities})}
   ${admin&&select('负责人','assignee',[['','全部'],['-','未指派'],...s.staff.map(name=>[name,name])])}
   ${select('每页','limit',[['5','5 张'],['10','10 张'],['20','20 张']],String(s.limit))}
   ${button('ticket-search','搜索','search','small')}
  </div><div class="ticket-results"></div>`
 box.onchange=e=>{
  if(e.target.matches('.ticket-filters select'))search(s,1)
 }
 box.onkeydown=e=>{
  if(e.target.name==='q'&&e.key==='Enter'&&!e.isComposing){e.preventDefault();search(s,1)}
 }
 render(s)
}
async function search(s,page){
 const params=new URLSearchParams({account:s.account,page})
 for(const el of $$('.ticket-filters [name]',s.box))params.set(el.name,el.value)
 const token={}
 s.query=token
 const results=$('.ticket-results',s.box)
 results.textContent='正在查询…'
 try{
  const data=await request(s.path+'?'+params)
  if(!s.box.isConnected||token!==s.query)return
  Object.assign(s,data)
  render(s)
 }catch(e){if(token===s.query)results.textContent=e.message}
}
function render(s){
 const list=s.items
 $('.ticket-results',s.box).innerHTML=html`<div class="between">
  <small role="status">第 ${s.page} 页 · 本页 ${list.length} 张 · ${list.filter(t=>t.unread).length} 张未读</small>
  <div class="actions">
   ${s.admin&&list.some(t=>t.state!=='closed')&&button('ticket-bulk','批量关闭','','small')}
   ${s.page>1&&button('ticket-page','上一页','back','small',s.page-1)}
   ${s.has_more&&button('ticket-page','下一页','next','small',s.page+1)}
  </div></div>
  ${list.map(t=>html`<div class="biz-row"><div>
   ${s.admin&&t.state!=='closed'&&html`<label class="check"><input name="selected" type="checkbox" value="${t.id}" aria-label="选择 ${t.subject}"><span>选择</span></label>`}
   <strong translate="no">${t.subject}</strong> ${t.unread&&status('未读','warn')} ${status(states[t.state],t.state==='closed'?'muted':'ok')}
   <p translate="no">${[categories[t.category],priorities[t.priority],t.plan&&service(s,t.plan),t.rating&&t.rating+' / 5',when(t.updated)].filter(Boolean).join(' · ')}</p>
   ${s.admin&&html`<small translate="no">${t.email} · ${t.assignee||'未指派'}</small>`}
   </div>${button('biz-ticket','查看','next','small',t.id)}</div>`)}
  ${!list.length&&html`<div class="biz-empty">暂无匹配的工单。</div>`}`
}
async function attach(form){
 const files=form.getAll('file').filter(f=>f.name)
 if(files.length>3||files.reduce((n,f)=>n+f.size,0)>4*1024*1024)throw new Error('一次最多 3 个文件，合计最多 4 MiB。')
 const uploads=[]
 for(const file of files){
  if(!file.size||file.size>2*1024*1024||!/^([^.]+)\.(txt|log|png|jpe?g|pdf)$/i.test(file.name))throw new Error('请检查文件名、类型和大小。')
  const bytes=new Uint8Array(await file.arrayBuffer())
  let value=''
  for(let i=0;i<bytes.length;i+=8192)value+=String.fromCharCode(...bytes.subarray(i,i+8192))
  uploads.push({name:file.name,data:btoa(value)})
 }
 return uploads
}
async function call(s,command){
 if(!s?.box.isConnected)throw new Error('工单页面已更新，请重新打开。')
 return request(s.path,{...command,account:s.account})
}
async function save(s,command,message){
 await call(s,command)
 if(!s.box.isConnected)return
 close()
 notify(message)
 await s.refresh()
}
export function newTicket(send){
 const s=scope(),a=s.data.accounts[0]
 const plans=s.data.subscriptions.map(sub=>[sub.plan,service(s,sub.plan)])
 open({title:'提交工单',apply:'提交',body:html`${details([['账户',a.email]])}
  ${input('主题','subject','',html`required maxlength="100"`)}
  ${options()}${plans.length>0&&select('关联订阅','plan',[['','不关联'],...plans])}
  ${text}${upload(s.attachments)}`,confirm:async form=>{
   const files=await attach(form)
   if(!s.box.isConnected)return
   const payload={action:'create',subject:form.get('subject'),text:form.get('text')}
   const category=form.get('category'),priority=form.get('priority'),plan=form.get('plan')||''
   if(!files.length&&!plan&&category==='general'&&priority==='normal')return send({...payload,account:a.id},'工单已提交')
   return save(s,{...payload,plan,category,priority,files},'工单已提交')
  }})
}
export async function openTicket(id){
 const s=scope(),item=s.items.find(t=>t.id===id)
 const result=await call(s,{action:'open',id})
 if(!s.box.isConnected)return
 // Use the same snapshot as the version, even if assignment changed after listing.
 Object.assign(item,{version:result.version,unread:false,state:result.state,category:result.category,priority:result.priority,
  assignee:result.assignee,rating:result.rating})
 render(s)
 const current={id,version:result.version}
 s.current=current
 const active=result.state!=='closed',rate=!active&&!s.admin&&!result.rating
 open({title:item.subject,body:html`
  <small translate="no">编号 ${id}</small>
  <div class="biz-thread">${result.messages.map((msg,i)=>html`<article>
   <small>${msg.actor==='admin'?'管理员':'用户'} · ${when(msg.at)}</small>
   <p>${msg.body}</p>
   ${result.files?.filter(f=>f.reply===i+1).map(f=>button('ticket-download','下载 '+f.name+' · '+size(f.size),'down','plain small',f.id))}
  </article>`)}</div>
  ${s.admin&&html`<div class="actions">${button('ticket-assign','分类与指派','people','small',id)}
    ${button('ticket-note','添加内部备注','edit','small',id)}</div>
   ${result.notes?.map(note=>html`<div class="ticket-note" translate="no"><small>仅管理员可见 · ${when(note.at)}</small><p>${note.text}</p></div>`)}`}
  ${active&&s.admin&&s.snippets.length>0&&html`<details class="fold"><summary>快捷回复</summary>${s.snippets.map((v,i)=>button('ticket-snippet',v.slice(0,60)+(v.length>60?'…':''),'','small',i))}</details>`}
  ${active&&html`${text}${upload(result.attachments)}`}
  ${rate&&select('满意度','rating',[['','请选择'],['5','5 分 · 非常满意'],['4','4 分'],['3','3 分'],['2','2 分'],['1','1 分 · 不满意']],'',html`required`)}
  ${rate&&html`<label class="field">评价（可选）<textarea name="comment" maxlength="500" rows="3"></textarea></label>`}
  ${result.rating>0&&details([['满意度',result.rating+' / 5'],['评价',result.comment||'未填写']])}`,
  secondary:active?button('ticket-close','关闭工单','done','small'):result.messages.length<100&&button('ticket-reopen','重开工单','refresh','small'),
  apply:active?'发送回复':'提交评价',confirm:active?async d=>save(s,{...current,action:'reply',text:d.get('text'),files:await attach(d)},'回复已发送'):
   rate?d=>save(s,{...current,action:'rate',rating:Number(d.get('rating')),comment:d.get('comment').trim()},'评价已提交'):null})
}
const editor=(v,i)=>html`<label class="field">回复 ${i+1}<textarea name="snippet" rows="3" maxlength="500">${v}</textarea></label>`
function library(s,items){
 const version=s.snippets_version
 open({title:'管理共享快捷回复',apply:'保存',body:html`${notice('最多 20 条，每条最多 500 字。清空内容即可删除。保存后所有管理员共享。')}
  <div id="ticket-snippets">${items.map(editor)}</div>${button('ticket-add-snippet','添加回复','add','small')}`,
  confirm:d=>save(s,{action:'snippets',version,snippets:d.getAll('snippet').map(v=>v.trim()).filter(Boolean)},'快捷回复已更新')})
}
export const ticketActions={
 'ticket-add-snippet':()=>{
  const box=$('#ticket-snippets')
  if(box.children.length>=20)throw new Error('最多 20 条快捷回复')
  box.insertAdjacentHTML('beforeend',editor('',box.children.length))
  box.lastElementChild.querySelector('textarea').focus()
 },
 'ticket-search':()=>search(scope(),1),
 'ticket-page':page=>search(scope(),page),
 'ticket-library':()=>library(scope(),scope().snippets),
 'ticket-bulk':()=>{
  const s=scope()
  const selected=new Set($$('[name=selected]:checked',s.box).map(el=>el.value))
  const tickets=s.items.filter(t=>selected.has(t.id)).map(({id,version})=>({id,version}))
  if(!tickets.length)throw new Error('请先勾选要关闭的工单。')
  ask('批量关闭工单',notice('确认关闭所选 '+tickets.length+' 张工单？如有工单发生变化，本次不会关闭任何工单。'),'确认关闭',()=>save(s,{action:'bulk_close',tickets},'已批量关闭工单'))
 },
 'ticket-reopen':()=>{
  const s=scope()
  ask('重开工单',notice('恢复为待回复状态，保留已有评价和回复。'),'确认重开',()=>save(s,{...s.current,action:'reopen'},'工单已重开'),false)
 },
 'ticket-close':()=>{
  const s=scope()
  ask('关闭工单',notice('关闭后暂停回复，重开后可继续跟进。'),'确认关闭',()=>save(s,{...s.current,action:'close'},'工单已关闭'))
 },
 'ticket-note':()=>{
  const s=scope()
  open({push:true,title:'添加内部备注',body:html`${notice('仅管理员可见，不会发送给用户。')}
   <label class="field">备注<textarea name="note" rows="4" required maxlength="1000"></textarea></label>`,
   apply:'保存备注',confirm:d=>save(s,{...s.current,action:'note',text:d.get('note')},'内部备注已保存')})
 },
 'ticket-assign':id=>{
  const s=scope(),item=s.items.find(t=>t.id===id)
  open({push:true,title:'分类与指派',apply:'保存',body:html`${options(item)}
   ${select('负责人','assignee',[['','未指派'],...s.staff.map(v=>[v,v])],item.assignee)}
   ${notice('指派只记录跟进人，不会授予工单查看权限。')}`,
   confirm:d=>save(s,{...s.current,action:'assign',...Object.fromEntries(d)},'已更新工单')})
 },
 'ticket-snippet':id=>{
  const field=$('#sheet [name=text]')
  const value=field.value+(field.value?'\n':'')+scope().snippets[id]
  if(value.length>field.maxLength)throw new Error('加入后超出回复字数限制。')
  field.value=value
  field.focus()
 },
 'ticket-policy':()=>{
  const s=scope()
  ask(s.attachments?'关闭工单附件':'开启工单附件',notice('支持 PNG、JPEG、普通 PDF 和 UTF-8 txt/log。单文件最多 2 MiB，单工单 8 MiB，单账户 16 MiB，全部账户合计 32 MiB。请勿打开不可信附件。关闭后也将暂停下载已上传的附件。'),
   s.attachments?'关闭附件':'允许上传',()=>save(s,{action:'attachments',enabled:!s.attachments},'已更新附件设置'),s.attachments)
 },
 'ticket-download':async file_id=>{
  const s=scope()
  const result=await call(s,{action:'download',id:s.current.id,file_id})
  if(!s.box.isConnected)return
  const binary=atob(result.data),bytes=new Uint8Array(binary.length)
  for(let i=0;i<bytes.length;i++)bytes[i]=binary.charCodeAt(i)
  const blob=new Blob([bytes],{type:'application/octet-stream'})
  const a=document.createElement('a')
  a.download=result.name
  a.href=URL.createObjectURL(blob)
  a.click()
  setTimeout(()=>URL.revokeObjectURL(a.href),10000)
 },
}
