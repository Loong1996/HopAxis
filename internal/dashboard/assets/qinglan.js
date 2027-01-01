// Qinglan Ferry uses the live catalog. The small path is an illustration of
// one planned route. The full topology is still the authoritative map.
import {html,icon,button,tool,status,size} from './ui.js'
import {ui,name,protocolName,isoDay} from './state.js'
import {english} from './i18n-en.js'

Object.assign(english,{
  '青岚渡':'Qinglan Ferry','近七日入口流量':'7-day ingress','在线节点':'Online nodes',
  '规划路径':'Planned path','规划路径之一':'One planned path','线路概览':'Overview',
})
export const qinglan=()=>document.documentElement.dataset.themeLayout==='qinglan'
const strokes={
  routes:'M3 6h14l-4-4m4 4-4 4M21 18H7l4 4m-4-4 4-4M3 12h18',
  stack:'M12 2 2 7l10 5 10-5ZM3 12l9 5 9-5M3 17l9 5 9-5',
  node:'M4 8h16v12H4zM7 8V5h10v3M9 12h6m-6 4h6M1 20h22',
  pulse:'M2 15h4l4-10 4 15 4-12 2 7h2M3 3h18',
  card:'M3 6q9-4 18 0v13q-9 4-18 0ZM3 10h18m-14 4h3m4 0h3',
  grid:'M12 2 7 7l5 5 5-5ZM7 8l-5 5 5 5 5-5 5 5 5-5-5-5M8 17l4 5 4-5',
  tools:'M5 4v16M12 4v16M19 4v16M2 10h6m1 5h6m1-8h6',
  bell:'M5 16h14l-2-5V9a5 5 0 0 0-10 0v2ZM4 19h16M12 4V2m-2 17q2 5 4 0',
  entry:'M2 20h20M4 20V11h16v9M2 11q6 0 10-8 4 8 10 8M8 20v-7m8 0v7M12 3V1',
  transit:'M2 8q10-1 10-6 0 5 10 6H2M4 8l3 4h10l3-4M8 12v6m8-6v6M3 18h18M1 21h22',
  target:'M2 16l6-9 4 7 4-12 6 14M3 19h15m-10 3h12',
  palette:'M19 16c-2 0-2-7-7-7s-6 6-8 5S2 7 5 5q6-5 13 0t1 11Zm-10 3q10 4 10-3',
  menu:'M3 6h18M3 12h18M3 18h18',
}
export const brush=key=>strokes[key]?html`<svg viewBox="0 0 24 24" class="icon ql-icon" aria-hidden="true"><path d="${strokes[key]}"/></svg>`:icon(key)
export function appearance(canOpen){
  return html`<div class="ql-appearance">
    ${canOpen('themes')&&html`<button type="button" data-do="page" data-id="themes">${brush('palette')}<span data-i18n>青岚渡</span>${icon('next')}</button>`}
    ${canOpen('staff')&&html`<button type="button" class="ql-account" data-do="page" data-id="staff" aria-label="我的账号"><span aria-hidden="true" translate="no">${ui.state.staff?'我':'管'}</span></button>`}
  </div>`
}
export function summary(all,traffic){
  const {nodes}=ui.state
  const reported=traffic&&all.filter(row=>row.usage!==undefined)
  return html`<div class="ql-stats">
    <span><i></i><strong>${nodes.filter(n=>n.online).length} / ${nodes.length}</strong> <span data-i18n>在线节点</span></span>
    <span><strong>${all.filter(row=>row.category==='enabled').length}</strong> <span data-i18n>已启用</span></span>
    ${reported?.length>0&&html`<span><span data-i18n>本月入口用量</span> <strong>${reported.some(row=>row.missing)?'≥ ':''}${size(reported.reduce((n,row)=>n+row.usage,0),1)}</strong></span>`}
  </div>`
}

function link(){
  return html`<svg viewBox="0 0 190 54" aria-hidden="true" preserveAspectRatio="none" class="ql-stream">
    <path d="M0 30C55 27 113 5 190 26"/><path d="M0 30C64 23 109 13 190 26"/>
    <path d="M93 13L105 17 93 22Z"/>
  </svg>`
}
function crossing(row){
  if(!row)return ''
  const {item,paths,template}=row
  const path=paths[0],branch=path.exits?.[0]
  const multiple=paths.length>1||path.exits?.length>1||path.relay_paths?.length||item.targets?.addresses?.length>1
  const ids=branch?.listener_ids?.length?branch.listener_ids:path.listener_ids
  const config=template?.paths?.find(p=>p.entry===path.entry)||template?.group_path
  const via=branch?(branch.via||path.via||[]).slice(0,-1):path.via||[]
  const listeners=new Map()
  for(const l of ui.state.plan.listeners||[])if(ids?.includes(l.id))listeners.set(l.id,l.node_id)
  const steps=[['entry',name('nodes',path.entry),'入口',path.endpoint]]
  via.forEach((address,i)=>{
    const id=listeners.get(ids?.[i+1])||config?.hops?.[i]
    steps.push(['transit',id?name('nodes',id):config?.mapping?name('mappings',config.mapping):address,'中转',address])
  })
  if(branch)steps.push(['transit',name('nodes',branch.node_id),template?.policy?.strategy==='reverse'?'反向出口':'候选出口',branch.endpoint])
  const target=item.targets?.addresses?.[0]||item.target
  steps.push(['target',item.destination_id?name('destinations',item.destination_id):target,'落地',target])
  return html`<div class="ql-map">
    <button type="button" class="ql-track" data-do="select-service" data-id="${item.id}">
      ${steps.map(([role,label,caption,address],i)=>html`<span class="ql-bank" title="${address}">
        <span class="ql-round">${brush(role)}</span>
        <bdi translate="no">${label}</bdi><small><span data-i18n>${caption}</span>${role==='entry'&&template?.protocol&&html` · ${protocolName(template.protocol)}`}</small>
        ${i<steps.length-1&&link()}
      </span>`)}
    </button>
    <span class="ql-caption"><span data-i18n>${multiple?'规划路径之一':'规划路径'}</span> · <bdi translate="no">${item.name||target}</bdi></span>
  </div>`
}

// Do not turn a missing day into a zero or interpolate across a reporting gap.
function sevenDays(visible){
  const end=Date.now()
  const days=new Map(Array.from({length:7},(_,i)=>[isoDay(end-(6-i)*86400000),i]))
  const lines=new Map(visible.filter(row=>row.template?.meter).map(row=>[row.item.id,Array(7).fill(null)]))
  for(const u of ui.state.usage){
    const line=lines.get(u.service_id),day=days.get(u.day)
    if(line&&day!==undefined&&u.role==='entry')line[day]=(line[day]||0)+u.rx+u.tx
  }
  return lines
}
function chart(line){
  if(!line?.some(n=>n!==null))return '—'
  const top=Math.max(...line,1)
  let d=''
  const points=line.map((n,i)=>{
    if(n===null)return ''
    const x=i*14+3,y=23-20*n/top
    d+=(i&&line[i-1]!==null?'L':'M')+x+' '+y
    return html`<circle cx="${x}" cy="${y}" r="1.85"/>`
  })
  return html`<svg class="ql-spark" role="img" viewBox="0 0 90 26"><title>${line.map(n=>size(n,1)).join(' · ')}</title><path d="${d}"/>${points}</svg>`
}

export function overview(visible,selected,controls,traffic,portCell){
  const featured=selected.paths.length?selected:visible.find(row=>row.paths.length)
  const lines=traffic&&sevenDays(visible)
  return html`${crossing(featured)}
    <div class="ql-lines">
      <table><thead><tr>${['线路名称','入口端口','传输协议',...traffic?['近七日入口流量','本月入口用量']:[],'状态','操作'].map(label=>html`<th data-i18n scope="col">${label}</th>`)}</tr></thead>
      <tbody>${visible.map(row=>{
        const {item,template,paths,tone,text,usage,missing}=row
        const entry=paths[0]?.entry||template?.paths?.[0]?.entry
        const mark=entry?name('nodes',entry):item.name||item.target
        const volume=!template?.meter?'未采集':usage===undefined?(item.disabled?'暂无用量':'待上报'):(missing?'≥ ':'')+size(usage,1)
        return html`<tr data-row-key="${item.id}">
          <th scope="row"><button type="button" data-do="select-service" data-id="${item.id}">
            <i aria-hidden="true" translate="no">${Array.from(mark||'·')[0]}</i><bdi translate="no">${item.name||item.target}</bdi></button></th>
          <td class="ql-port">${portCell(row)}</td><td class="ql-protocol">${protocolName(template?.protocol)||'—'}</td>
          ${traffic&&html`<td class="ql-trend">${chart(lines.get(item.id))}</td>
            <td class="ql-bytes">${template?.meter?html`<button type="button" data-i18n data-do="service-usage" data-id="${item.id}">${volume}</button>`:html`<span data-i18n>${volume}</span>`}</td>`}
          <td class="ql-status">${status(text,tone)}</td>
          <td class="ql-actions">${!ui.state.staff&&paths.length>0&&button('route-health','诊断','','small plain',item.id)}
            ${tool('select-service','查看路径','more',item.id)}</td>
        </tr>`
      })}</tbody></table>
      ${controls||html`<small data-i18n>共 ${visible.length} 条线路</small>`}
    </div>`
}
