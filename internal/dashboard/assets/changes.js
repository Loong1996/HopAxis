import { html, $, button, details, notice, makeID } from './ui.js'
import { ui, node, labels, name, find, catalog, request, normalizePlan, activeJob, limitText } from './state.js'
import { notify, open, close } from './sheet.js'
import { editorFields, updateEditor, readFields } from './editor.js'
import { routeList, pathChain } from './routes.js'
import { enroll } from './resources.js'

const plural = { nodes:'n', mappings:'m', templates:'t', services:'s' }
const token = /\b[nmts][0-9a-f]{18}\b/g
function index(c) {
  return new Map(Object.values(c).flat().filter(Boolean).map(item=>[item.id,item.name]))
}
export function changes(messages, c = catalog()) {
  const names = index(c), before = index(catalog())
  return html`<ul class="changes">${messages.map(text => {
    const readable = text.replace(token,id=>names.get(id) || before.get(id) || id)
    return html`<li title="${text}">${readable}</li>`
  })}</ul>`
}

function idle() {
  if (activeJob()) throw new Error('已有变更正在执行，请在「诊断」中核对进度。')
}
function compactPreview(plan, ctx) {
  const { draft = catalog(), item, kind, remove, rollback } = ctx
  const byId = index(draft)
  const nodeName = id => byId.get(id) || name('nodes',id)
  const prior = new Map(ui.state.plan.listeners.map(l=>[l.id,l]))
  const byListener = new Map(plan.listeners.map(l=>[l.id,l]))
  const involved = new Set(plan.listeners.filter(l=>JSON.stringify(prior.get(l.id)) !== JSON.stringify(l)).map(l=>l.id))
  const affected = plan.routes.filter(r=>
    rollback || r.service_id === item?.id || r.listener_ids?.some(id=>involved.has(id)))
  const missing = plan.order.filter(id=>!node(id).online)
  const changed = new Set(plan.order)
  const unavailable = new Set(plan.listeners.filter(l=>changed.has(l.node_id) && node(l.node_id).online &&
    !node(l.node_id).drivers?.includes(l.tunnel ? 'gost-relay' : l.driver)).map(l => nodeName(l.node_id)))
  const allowed = plan.listeners.filter(l=>involved.has(l.id) && l.role === 'entry')
  const broad = allowed.some(l=>l.allow?.some(a=>a.endsWith('/0')))
  const oldCount = ui.state.plan.listeners.filter(l=>!byListener.has(l.id)).length
  const newCount = plan.listeners.filter(l=>!prior.has(l.id)).length
  const transit = new Map()
  for (const r of plan.routes) for (const id of r.listener_ids?.slice(1) || []) transit.set(id,(transit.get(id)||0)+1)
  const used = [...new Set(affected.flatMap(r=>r.listener_ids?.slice(1) || []))]
  return html`
    ${rollback && notice('将整个资源目录恢复到版本 ' + ctx.revision + '，按当前占用重新分配监听。请核对所有线路和端口。','warn')}
    ${remove && notice('将删除' + labels[kind] + '「' + item.name + '」。请先确认使用方已经迁移。','warn')}
    ${!remove && !rollback && html`<div class="preview-title">
      <small>${ctx.label}</small><h3>${item.name}</h3>
      ${kind === 'nodes' && html`<p>${item.address}　${limitText(item)}</p>`}
      ${kind === 'services' && html`<p>${item.target}　${limitText(item)}</p>`}
      ${kind === 'templates' && html`<p>允许来源　${item.allow.join('、')}</p>`}
      ${kind === 'mappings' && pathChain([item.endpoint,item.target])}
    </div>`}
    ${missing.length > 0 && notice('这些节点未连接，请先完成接入并重新预览。' + missing.map(nodeName).join('、'),'warn')}
    ${unavailable.size > 0 && notice('缺少所选驱动，请检查 ' + [...unavailable].join('、'),'warn')}
    ${broad && notice('来源包含 /0，将允许该地址族的所有来源访问。请核对暴露范围。','warn')}
    ${plan.order.length > 0 && html`
      <div class="preview-title"><h3>按此顺序下发</h3>${pathChain(plan.order.map(nodeName))}
        <small>新增 ${newCount} 个监听，移除 ${oldCount} 个。更新监听可能中断已有连接。</small></div>`}
    ${affected.length > 0 && html`
      <div><h3>分配结果</h3>${routeList(affected,r=>nodeName(r.entry) + ' · ' + (byId.get(r.service_id) || r.service_id))}</div>`}
    ${used.length > 0 && html`<div><h3>自管中转</h3>${details(used.map(id=>{
      const l = byListener.get(id)
      const count = transit.get(id)
      return [nodeName(l.node_id) + ' · ' + l.port,
        (prior.has(id) ? '沿用' : '新增') + (count > 1 ? '，' + count + ' 条路径共享' : '')]
    }))}</div>`}
    ${allowed.length > 0 && html`<details class="fold"><summary>允许访问入口的来源</summary>
      ${details(allowed.map(l=>[nodeName(l.node_id)+' · '+l.port, l.allow?.join('、')]))}</details>`}
    <div><h3>变更明细</h3>${changes(plan.changes,draft)}</div>
    <small>预览保留 5 分钟，不占用端口。确认时会再次检查版本和节点状态。</small>`
}

async function preview(ctx) {
  idle()
  const { draft, revision, rollback } = ctx
  let data
  try {
    data = rollback ? await request('/history/'+revision+'/preview',{}) :
      await request('/plans',{revision:ui.state.revision,catalog:draft})
  } catch (err) {
    const names = index(draft || catalog())
    err.message = err.message.replace(token,id=>names.get(id) || id)
    throw err
  }
  const plan = normalizePlan(data.plan)
  if (!plan.changes.length) throw new Error('与当前配置相同，无需应用。')
  const destructive = ctx.remove || rollback || ctx.label === '停用线路'
  open({
    title:rollback ? '回退预览' : '变更预览',
    body:compactPreview(plan,ctx), push:true, wide:true,
    danger:destructive, apply:ctx.remove ? '确认删除' : rollback ? '确认回退' : '确认应用',
    confirm:async()=>{
      const {job} = await request('/plans/'+encodeURIComponent(data.id)+'/apply',{})
      close()
      if (ctx.kind === 'services') {
        ui.current = ctx.remove ? '' : ctx.item.id
        ui.mobileDetail = !ctx.remove
        ui.search = ''
      }
      if (job.status === 'pending') {
        ui.waiting = { id:job.id, label:ctx.label }
      } else {
        notify('已应用变更')
      }
      if (ctx.kind === 'nodes' && ctx.fresh) {
        ui.resource = 'nodes'
        ui.page = 'resources'
      }
      await ui.refresh()
      if (ctx.kind === 'nodes' && ctx.fresh && find('nodes',ctx.item.id)) {
        await enroll(ctx.item.id)
      }
    },
  })
}

export function edit(kind,id,duplicate = false) {
  idle()
  if (['services','templates'].includes(kind) && !catalog().nodes.length) {
    open({title:'先接入入口节点', body:notice('每条线路至少需要一个入口节点。'), secondary:button('new-nodes','接入节点','add','primary')})
    return
  }
  const fresh = !id || duplicate
  const item = id ? structuredClone(find(kind,id)) : {}
  if (duplicate) {
    delete item.id
    item.name = item.name + ' 副本'
    item.port = 0
    item.disabled = false
  }
  const label = duplicate ? '复制线路' : (fresh ? '新建' : '编辑') + labels[kind]
  const join = kind === 'nodes' && fresh
  open({
    title:join ? '接入节点' : label,
    body:html`${editorFields[kind](item)}
      ${join && notice('保存节点后将生成接入凭据，请在目标机器上启动独立的 Node。')}`,
    apply:'预览变更',
    confirm:async(data,form)=>{
      const draft = structuredClone(catalog())
      const result = { ...item, id:item.id || makeID(plural[kind]), ...readFields(kind,form,data,draft) }
      if (fresh) draft[kind].push(result)
      else draft[kind][draft[kind].findIndex(item=>item.id===id)] = result
      await preview({kind, draft, item:result, label, fresh})
    },
  })
  updateEditor($('.sheet-form'))
}
export function remove(kind,id) {
  const item = find(kind,id)
  const draft = structuredClone(catalog())
  draft[kind] = draft[kind].filter(r=>r.id !== id)
  return preview({draft, kind, item, remove:true, label:'删除'+labels[kind]})
}
export function toggle(id) {
  const draft = structuredClone(catalog()), item = draft.services.find(s=>s.id===id)
  item.disabled = !item.disabled
  return preview({draft, kind:'services', item, label:item.disabled ? '停用线路' : '启用线路'})
}
export function rollback(revision) {
  return preview({rollback:true, revision, label:'回退配置'})
}
