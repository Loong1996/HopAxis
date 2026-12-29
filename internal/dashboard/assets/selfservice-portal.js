import { html, $, button, input, select, notice, status, empty } from './ui.js'
import { request } from './state.js'
import { open, ask, close, notify } from './sheet.js'

const path = '/portal/selfservice'
let current, timer, serial = 0

function view(account) {
  return html`<div id="selfservice-portal" data-account="${account}" aria-live="polite">正在读取自助规则…</div>`
}
const choices = items => (items || []).map(item => [item.id, item.label])
const label = (options, id) => options?.find(item => item.id === id)?.label || '原授权已失效'

function render(data) {
  const { grant:g, rules } = data
  const waiting = ['pending','rolling_back'].includes(data.status)
  return html`<div class="between">
    <h3>我的转发规则${g.enabled && ' · '+rules.length+' / '+g.limit}</h3>
    <div class="actions">${button('self-refresh','刷新','refresh','small')}
    ${g.enabled && !waiting && rules.length < g.limit && button('self-create','新建规则','add','small primary')}</div></div>
    ${g.enabled ? notice('入口端口范围 '+g.first+'–'+g.last+'。停用的规则仍占数量配额，删除后释放。') :
       notice('自助授权未开通或已失效。仍可停用或删除原有规则。')}
    ${waiting && notice(data.status==='pending'?'正在等待节点确认，当前显示已生效的配置。':'下发未完成，正在回退。','warn')}
    ${data.status==='failed' && notice('上次变更未生效，已回退。请检查配置后重试。','warn')}
    ${!rules.length && !waiting && empty('route','暂无规则',g.enabled?'选择模板与落地，填写授权范围内的入口端口。':'请联系管理员分配资源。')}
    ${rules.map(r=>html`<div class="record"><div class="between">
      <div class="inline"><strong>${r.name}</strong>${r.disabled ? status('已停用','muted') : status('已启用','ok')}</div>
      ${!waiting && html`<div class="actions">
        ${g.enabled && button('self-edit','修改','edit','small',r.id)}
        ${r.disabled ? g.enabled && button('self-start','启用','play','small',r.id) : button('self-stop','停用','pause','small',r.id)}
        ${button('self-delete','删除','trash','small plain',r.id)}
      </div>`}</div>
      <p>入口端口 ${r.port} ${g.enabled && ' · '+label(g.templates,r.template)+' → '+label(g.destinations,r.destination)}</p>
      ${r.endpoints?.map(ep=>html`<div class="between"><code>${ep}</code>${button('biz-copy','复制','copy','small plain',ep)}</div>`)}
    </div>`)}
  `
}

async function mount() {
  clearTimeout(timer)
  const box = $('#selfservice-portal'), token = ++serial
  if (!box) return
  const account = box.dataset.account
  try {
    const data = await request(path+'?account='+encodeURIComponent(account))
    if (token !== serial || !box.isConnected) return
    if(data.account !== account)throw Object.assign(new Error('登录状态已变更'),{status:401})
    current = data
    box.innerHTML = render(data)
    if (['pending','rolling_back'].includes(data.status)) {
      timer = setTimeout(()=>{ if (box.isConnected) void mount() },3000)
    }
  } catch (e) {
    if (token !== serial || !box.isConnected) return
    if (e.status === 401) window.dispatchEvent(new Event('session-expired'))
    else box.innerHTML = html`${notice(e.message,'warn')}${button('self-refresh','重新加载','refresh','small')}`
  }
}
async function save({account,revision,version},payload) {
  const result = await request(path,{account,revision,version,...payload})
  if ($('#selfservice-portal')?.dataset.account !== account) return
  close()
  notify(result.status === 'pending' ? '变更已提交，等待节点确认' : '变更已生效')
  await mount()
}
function edit(id) {
  const snapshot=current, g=snapshot.grant
  const r = snapshot.rules.find(item=>item.id===id)
  if (id && !r) return mount()
  open({title:r?'修改转发规则':'新建转发规则',apply:r?'保存修改':'创建并启用',
    body:html`${input('规则名称','name',r?.name,html`required maxlength="60"`)}
      ${select('线路模板','template',choices(g.templates),r?.template,html`required`)}
      ${select('落地','destination',choices(g.destinations),r?.destination,html`required`)}
      ${input('入口端口','port',r?.port,html`type="number" min="${g.first}" max="${g.last}" required`,'可选范围 '+g.first+'–'+g.last)}
      ${notice(r?.disabled?'保存后仍处于停用状态，请另行启用。':'变更将直接下发，节点确认后生效。')}`,
    confirm:d=>save(snapshot,{action:r?'update':'create',id:r?.id,name:d.get('name').trim(),
      template:d.get('template'),destination:d.get('destination'),port:Number(d.get('port'))})})
}
function change(action,text,id) {
  const snapshot=current,r=snapshot.rules.find(item=>item.id===id)
  if (!r) return mount()
  ask(text+'规则',html`<strong>${r.name} · ${r.port}</strong>
    ${notice(action==='delete'?'删除后无法恢复，正在使用的连接将中断。':action==='stop'?'停用将中断连接，恢复时需重新检查端口。':'启用后将开放已配置的入口。')}`,
    '确认'+text,()=>save(snapshot,{action,id}),action!=='start')
}
const actions = {
  'self-refresh':mount, 'self-create':()=>edit(), 'self-edit':edit,
  'self-stop':id=>change('stop','停用',id), 'self-start':id=>change('start','启用',id),
  'self-delete':id=>change('delete','删除',id)
}
export default {view,mount,actions}
