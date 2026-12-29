import { html, $, title, button, input, select, notice, status, empty } from './ui.js'
import { request } from './state.js'
import { open, ask, close, notify } from './sheet.js'

const path='/selfservice'
let selected, state, catalog, serial=0
function view(){
  return html`${title('自助转发','单独分配可用模板、落地、规则数量和入口端口。',button('self-admin-refresh','刷新','refresh'))}
    <section class="surface block" id="self-admin">正在读取账户…</section>`
}
async function mount(){
  const box=$('#self-admin'), token=++serial
  if(!box)return
  const list=await request(path)
  if(!box.isConnected||token!==serial)return
  if(!list.accounts.length){
    box.innerHTML=empty('people','暂无账户','请先在用户与套餐中创建账户。')
    return
  }
  const user=list.accounts.find(a=>a.id===selected)||list.accounts[0]
  selected=user.id
  const data=await request(path+'?account='+encodeURIComponent(selected))
  if(!box.isConnected||token!==serial)return
  if(data.revision!==list.revision)throw new Error('资源目录已更新，请刷新')
  catalog=list
  state=data
  const {grant:g,rules}=data
  const waiting=['pending','rolling_back'].includes(data.status)
  box.innerHTML=html`${select('选择账户','self-account',list.accounts.map(a=>[a.id,a.email+(a.enabled?'':' · 账户已停用')]),selected)}
    <div class="between"><div class="inline"><h2>资源授权</h2>
      ${!g.enabled?status('未授权','muted'):data.valid?status('已授权','ok'):status('需重新核对','warn')}</div>
      <div class="actions">${user.enabled&&button('self-admin-edit','配置授权','settings','primary')}
      ${g.enabled&&button('self-admin-disable','禁用授权','lock')}</div></div>
    ${g.enabled&&html`<p>规则 ${rules.length} / ${g.limit} · 端口 ${g.first}–${g.last}</p>
      <p>模板 · ${g.templates.map(o=>o.label).join('、')}</p><p>落地 · ${g.destinations.map(o=>o.label).join('、')}</p>`}
    ${waiting&&notice('正在下发或回退，请刷新查看最新结果。')}
    ${data.status==='failed'&&notice('上次变更失败并已回退，请检查节点后重试。','warn')}
    ${!g.enabled&&rules.some(r=>!r.disabled)&&notice('授权已关闭，仍有运行中的规则。请停用或回收。','warn')}
    <div class="between"><h3>现有规则 · ${rules.length}</h3>
    ${!!rules.length&&!waiting&&html`<div class="actions">
      ${rules.some(r=>!r.disabled)&&button('self-admin-stop','全部停用','pause','small')}
      ${button('self-admin-delete','全部回收','trash','small')}</div>`}</div>
    ${rules.map(r=>html`<div class="record between"><strong>${r.name} · ${r.port}</strong>
       ${r.disabled?status('已停用','muted'):status('已启用','ok')}</div>`)}`
  $('[name=self-account]',box).onchange=e=>{
    selected=e.target.value
    box.textContent='正在读取授权…'
    mount().catch(err=>notify(err.message,true))
  }
}
async function save({account,version,revision},action,grant){
  const result=await request(path,{account,version,revision,action,grant})
  close()
  notify(result.status==='pending'?'已提交，请等待节点确认':'已保存')
  await mount()
}
function edit(){
  const snapshot=state, g=state.grant, list=catalog
  const fields=(key,label)=>html`<h3>${label}</h3>
    ${!list[key].length&&notice('请先创建'+label+'资源。','warn')}
    ${list[key].map((item,i)=>{
      const saved=g[key]?.find(o=>o.id===item.id)
      return html`<div class="fields">
        <label class="check"><input type="checkbox" name="${key}" value="${i}" ${saved?'checked':''}>
          <span>${item.label} · ${item.id}</span></label>
        ${input('公开别名',key+i,saved?.label,html`maxlength="60"`)}</div>`
    })}`
  open({title:'配置授权 · '+list.accounts.find(a=>a.id===snapshot.account).email,apply:'保存并授权',wide:true,
    body:html`${notice('选中的模板和落地可自由组合。请给每项填写用户可见的别名，避免包含内部地址或密钥。')}
      ${input('规则上限（含已停用）','limit',g.limit||1,html`type="number" min="1" max="5000" required`)}
      <div class="fields">${['first','last'].map((key,i)=>input(i?'结束端口':'起始端口',key,g[key]||'',html`type="number" min="1" max="65535" required`))}</div>
      ${fields('templates','线路模板')}${fields('destinations','落地')}`,
    confirm:d=>{
      const options=key=>d.getAll(key).map(i=>({id:list[key][i].id,label:d.get(key+i).trim()}))
      return save(snapshot,'grant',{first:+d.get('first'),last:+d.get('last'),limit:+d.get('limit'),
        templates:options('templates'),destinations:options('destinations')})
    }})
}
function confirmAction(action,text,message){
  const snapshot=state
  ask(text,html`<strong>${catalog.accounts.find(a=>a.id===snapshot.account).email}</strong>${notice(message,'warn')}`,
    '确认'+text,()=>save(snapshot,action))
}
const actions={
 'self-admin-refresh':mount,'self-admin-edit':edit,
 'self-admin-disable':()=>confirmAction('disable','禁用授权','禁止新建、修改和启用。已提交的下发会继续执行，已有规则需另行停用或回收。'),
 'self-admin-stop':()=>confirmAction('stop_all','全部停用','将中断该账户全部自助转发。若需禁止重新启用，请先禁用授权。'),
 'self-admin-delete':()=>confirmAction('delete_all','全部回收','将永久删除该账户所有自助规则。若需禁止再次创建，请先禁用授权。')
}
export default {id:'selfservice',label:'自助转发',group:'账户与计费',icon:'route',view,mount,actions}
