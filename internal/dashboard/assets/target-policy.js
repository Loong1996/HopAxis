import {html, $, $$, title, input, button, notice, status, select, empty, stamp} from './ui.js'
import {ui, request} from './state.js'
import {open, ask, close, notify} from './sheet.js'

const resource = '/target-policy'
const kind = {primary:'主目标', alternate:'备用目标', mapping:'商家映射'}
const actions = {stop:'停用', restore:'恢复', set:'保存名单'}
const pageSize = 40

function view() {
  return html`${title('禁止转发目标','全局按主机和端口精确匹配。保存名单后，新建、修改和启用线路都会检查主目标、备用目标和商家映射。',button('refresh','刷新','refresh'))}
    <div id="target-policy" aria-live="polite">正在核对转发目标…</div>`
}

function service(row, editable = false) {
  const action = row.action
  return html`<article class="record">
    <div class="between">
      <div class="inline">
        ${editable && action && html`<input type="checkbox" value="${row.id}" data-target-action="${action}" aria-label="${actions[action]+' '+(row.name||row.id)}">`}
        <strong translate="no">${row.name || row.id}</strong>
        ${row.name && html`<small translate="no">${row.id}</small>`}
        ${row.disabled ? status(row.stopped?'策略已停用':'原已停用','muted') : status('已启用',row.hits?.length?'bad':'ok')}
        ${row.protected && status('受保护','warn')}
        ${action==='restore' && status('可恢复','ok')}
      </div>
      ${editable && action && button('target-one','预览'+actions[action],action==='stop'?'pause':'play','small',row.id)}
    </div>
    <small>主目标　<code translate="no">${row.target}</code></small>
    ${row.hits?.map(hit=>html`<div>命中${kind[hit.kind]}　<code translate="no">${hit.target}</code></div>`)}
    ${row.cleared?.map(hit=>html`<div>解除${kind[hit.kind]}　<code translate="no">${hit.target}</code></div>`)}
    ${row.protected && html`<small>${row.protected}</small>`}
  </article>`
}

function summary(list) {
  const active = list.filter(row=>row.hits?.length && !row.disabled)
  const protectedCount = active.filter(row=>row.protected).length
  const recoverable = list.filter(row=>row.action==='restore').length
  return html`<div class="inline">
    ${status('已启用且命中 '+active.length,active.length?'bad':'ok')}
    ${status('其中受保护 '+protectedCount,protectedCount?'warn':'muted')}
    ${status('可恢复 '+recoverable,recoverable?'ok':'muted')}
  </div>`
}

function addresses(label, targets) {
  if (!targets?.length) return ''
  return html`<label class="field"><span>${label} · ${targets.length}</span>
    <textarea translate="no" readonly spellcheck="false" rows="${Math.min(6,targets.length)}">${targets.join('\n')}</textarea>
    </label>`
}

async function mount() {
  const box = $('#target-policy')
  if (!box) return
  const data = await request(resource)
  if (!box.isConnected) return
  box.report = data
  const rows = data.services
  box.innerHTML = html`
    <section class="surface block">
      <div class="between"><h2>禁止列表 · ${data.targets.length}</h2>
        ${button('target-edit','编辑名单','edit','primary small')}</div>
      <small>名单版本 ${data.version} · 目录版本 ${data.revision}</small>
      ${data.targets.length ? addresses('当前禁止的目标',data.targets) : html`<p>名单为空。可添加域名、IPv4 或带方括号的 IPv6 地址和端口。</p>`}
      ${notice('保存名单不会自动停用或恢复线路。现有连接仍可能转发，请核对下方命中记录，再单独确认停用。','warn')}
    </section>
    <section class="surface block">
      <h2>线路审核</h2>
      ${summary(rows)}
      ${!rows.length ? empty('target','暂无待处理线路','命中名单、由策略停用及可恢复的线路会显示在这里。') : html`
        <div class="fields">
          ${input('查找线路或目标','target_search','',html`type="search" placeholder="线路名、ID 或目标地址" autocomplete="off"`)}
          ${select('处理状态','target_filter',[['','全部'],['stop','可停用'],['restore','可恢复'],['protected','受保护'],['disabled','已停用']],'')}
        </div>
        <div id="target-results"></div>`}
    </section>`
  if (!rows.length) return
  const search = $('[name=target_search]',box)
  const filter = $('[name=target_filter]',box)
  const results = $('#target-results',box)
  let page = 0
  function render() {
    const q = search.value.trim().toLowerCase()
    const state = filter.value
    const found = rows.filter(row=>(!state || (state==='protected' ? row.protected : state==='disabled' ? row.disabled : row.action===state))
      && (!q || [row.id,row.name,row.target,...(row.hits||[]).map(h=>h.target)].some(v=>v.toLowerCase().includes(q))))
    const items = found.slice(page*pageSize,(page+1)*pageSize)
    const pages = Math.max(1,Math.ceil(found.length/pageSize))
    results.innerHTML = html`
      <div class="between"><small>共 ${found.length} 条 · 第 ${page+1} / ${pages} 页</small>
        <div class="inline">${page>0 && button('target-page','上一页','back','small',-1)}
          ${page+1<pages && button('target-page','下一页','next','small',1)}</div></div>
      ${items.some(v=>v.action) && html`<div class="between">
        <label class="check"><input type="checkbox" name="target_all">选择本页可操作的线路</label>
        <div class="inline" id="target-batch"></div>
      </div>`}
      ${items.map(row=>service(row,true))}
      ${!items.length && notice('没有匹配的线路。')}`
    const all = $('[name=target_all]',results)
    const checks = $$('[data-target-action]',results)
    if (!all) return
    const update = ()=>{
      const checked = checks.filter(el=>el.checked)
      all.checked = checks.length===checked.length
      all.indeterminate = !!checked.length && !all.checked
      $('#target-batch',results).innerHTML = html`${['stop','restore'].map(action=>{
        const count = checked.filter(el=>el.dataset.targetAction===action).length
        return count>0 && button('target-selected','预览'+actions[action]+' · '+count,action==='stop'?'pause':'play','small',action)
      })}`
    }
    all.onchange = ()=>{for(const el of checks) el.checked=all.checked; update()}
    for (const el of checks) el.onchange=update
  }
  search.oninput = filter.onchange = ()=>{page=0;render()}
  box.turn = step=>{page+=step;render()}
  render()
}

function edit() {
  const data = $('#target-policy').report
  open({title:'编辑禁止列表',apply:'预览名单变更',body:html`
    <label class="field"><span>每行一个主机和端口，最多 4096 项</span>
      <textarea name="targets" rows="10" translate="no" autocapitalize="off" spellcheck="false"
        placeholder="example.org:443&#10;192.0.2.10:8080&#10;[2001:db8::10]:443">${data.targets.join('\n')}</textarea>
      <small>域名忽略大小写和末尾的点。仅匹配填写的主机和端口，不解析 DNS，不支持通配符、CIDR 或端口范围。</small>
    </label>
    ${notice('删除一行即可解除该目标的限制。留空并确认将清空整份名单。')}`,
    confirm:form=>preview(data,{action:'set',targets:form.get('targets').split(/\r?\n/).map(s=>s.trim()).filter(Boolean)})})
}

function selectServices(action, id) {
  const box = $('#target-policy')
  const data = box.report
  if (id) action=data.services.find(v=>v.id===id).action
  const services = id ? [id] : $$('[data-target-action]:checked',box).filter(el=>el.dataset.targetAction===action).map(el=>el.value)
  return preview(data,{action,services})
}

async function preview(data, command) {
  const p = await request(resource+'/preview',{revision:data.revision,version:data.version,...command})
  const action = command.action
  const editing = action==='set'
  const label = editing ? (p.targets.length?'保存名单':'清空名单') : actions[action]+' '+p.services.length+' 条线路'
  const warning = editing ? '只更新全局名单。已启用的命中线路仍在转发，需另行停用。解除限制后线路也会保持停用。'
    : action==='stop' ? '所选线路的所有入口都将停用，包括未命中的目标。现有连接可能中断。'
      : '将重新开放下列线路的入口。请确认分配到的端口及访问范围。'
  ask('确认'+label,html`
    ${notice(warning,'warn')}
    ${editing && html`${addresses('新增禁止',p.added)}${addresses('解除禁止',p.removed)}
      <h3>保存后的线路状态</h3>${summary(p.services)}`}
    ${!editing && html`<small>涉及节点 · <span translate="no">${p.nodes?.join('、')}</span></small>`}
    ${p.services.length>40
      ? html`<label class="field">审核线路 · ${p.services.length}<textarea rows="12" readonly translate="no">${p.services.map(v=>
        [v.id,v.name,v.disabled?'已停用':'已启用',...(v.hits||[]).map(h=>kind[h.kind]+' '+h.target),...(v.cleared||[]).map(h=>'解除 '+h.target),v.protected].filter(Boolean).join(' · ')).join('\n')}</textarea></label>`
      : p.services.map(v=>service(v))}
    ${p.changes?.length && html`<details class="fold" open><summary>监听变更 · ${p.changes.length}</summary>
      ${p.changes.map(line=>html`<p translate="no">${line}</p>`)}</details>`}
    <small>预览有效至 ${stamp(p.expires_at)}</small>`, '确认'+label,async()=>{
    const result = await request(resource+'/apply',{ticket:p.ticket})
    close()
    notify(editing?'已更新禁止列表，线路状态未变':result.status==='succeeded'?'线路变更已完成':'已提交作业，请等待节点确认')
    await ui.refresh()
  })
}

export default {id:'target-policy',label:'禁止转发目标',group:'转发管理',icon:'lock',view,mount,
  actions:{'target-edit':edit,'target-one':id=>selectServices('',id),'target-selected':action=>selectServices(action),
    'target-page':step=>$('#target-policy').turn(Number(step))}}
