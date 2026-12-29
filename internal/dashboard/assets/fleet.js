import {html,$,title,icon,button,tool,select,input,check,notice,empty,stamp,details,size} from './ui.js'
import {ui,catalog,node,monthlyEntry,name,request,find} from './state.js'
import {open,close,ask,notify} from './sheet.js'
import {coast} from './land.js'
let zoom=1,focused=''
export function locationFields(item){
 return html`<details class="fold"><summary>地图位置</summary><p>手动标注经纬度。留空时不在地图上定位，不向外部服务发送地址。</p>
 <div class="fields">${input('纬度','latitude',item.location?.latitude??'',html`type="number" min="-90" max="90" step="any"`)}
 ${input('经度','longitude',item.location?.longitude??'',html`type="number" min="-180" max="180" step="any"`)}</div></details>`
}
export function getLocation(d){
 const x=d.get('longitude'),y=d.get('latitude')
 if(!x&&!y)return undefined
 if(!x||!y)throw new Error('请填写完整的经纬度或同时留空。')
 return {longitude:+x,latitude:+y}
}
function mapView(){
 const c=catalog()
 const active=c.services.filter(s=>!s.disabled)
 if(focused&&!active.some(s=>s.id===focused)) focused=''
 const services=active.filter(s=>!focused||s.id===focused)
 const locations=new Map()
 const findBy=rows=>new Map(rows.map(n=>[n.id,n]))
 const nodes=findBy(c.nodes),templates=findBy(c.templates),targets=findBy(c.destinations),mappings=findBy(c.mappings)
 for(const obj of [...c.nodes,...c.destinations,...c.mappings]){
  if(!obj.location)continue
  const {latitude,longitude}=obj.location
  locations.set(obj,{x:3*(longitude+180),y:3*(90-latitude)})
 }
 const arcs=[],joins=new Set()
 for(const s of services){
  const template=templates.get(s.template_id)
  for(const path of template?.paths||[]){
   const branches=template.policy?.exits?.length?template.policy.exits.map(x=>[...(path.hops||[]),x]):[path.hops||[]]
   for(const branch of branches){
    const chain=[nodes.get(path.entry),...branch.map(id=>nodes.get(id))]
    if(path.mapping)chain.push(mappings.get(path.mapping))
    chain.push(targets.get(s.destination_id))
    for(let i=0;i+1<chain.length;i++){
     const a=locations.get(chain[i]),b=locations.get(chain[i+1])
     if(!a||!b)continue
     const key=[a.x,a.y,b.x,b.y].join('-')
     if(joins.has(key))continue
     joins.add(key)
     const y=Math.max(0,Math.min(a.y,b.y)-Math.min(Math.abs(b.x-a.x)*.25+5,90))
     arcs.push(html`<path d="M${a.x} ${a.y}Q${(a.x+b.x)/2} ${y} ${b.x} ${b.y}"/>`)
    }
   }
  }
 }
 const city=[...locations].map(([obj,p])=>{
  const state=nodes.get(obj.id)===obj?(node(obj.id).online?'on':'off'):'end'
  const type=nodes.get(obj.id)===obj?'nodes':targets.get(obj.id)===obj?'destinations':'mappings'
  return html`<g class="map-pin ${state}" data-map-kind="${type}" data-map-id="${obj.id}"><title>${obj.name}</title><circle cx="${p.x}" cy="${p.y}" r="${6/zoom}"/><circle cx="${p.x}" cy="${p.y}" r="${11/zoom}" opacity=".15"/></g>`
 })
 const sorted=active.map(s=>[s,monthlyEntry(s.id)]).sort((a,b)=>b[1].total-a[1].total)
 return html`${title('线路地图','显示标注位置与规划路径，多出口显示所有可选分支。',button('global-focus','显示全部','globe'))}
 <section class="surface block fleet-map">
  <div class="between"><strong>${locations.size} 个已标注位置</strong><div class="inline">
    ${[1,2,4,8].map(n=>button('map-zoom',n+'×',null,'small '+(n===zoom?'primary':''),n))}
  </div></div>
  <div class="world-scroll" tabindex="0" aria-label="网络地理位置">
    <svg viewBox="0 0 1080 540" class="world z${zoom}"><path class="land" d="${coast}"/><g class="arcs">${arcs}</g>${city}</svg>
  </div>
  ${!locations.size&&notice('编辑节点、商家映射或落地资源，在「地图位置」标注经纬度。未标注的线路段不会绘制。')}
  <div class="between"><small>蓝色为在线节点，橙色为未连接，绿色为商家或落地。</small><small>Natural Earth · 离线底图</small></div>
  <div class="inline">${[...locations.keys()].map(n=>button('inspect-'+(nodes.get(n.id)===n?'nodes':targets.get(n.id)===n?'destinations':'mappings'),n.name,'node','small',n.id))}</div>
  <h2>本月入口用量</h2>
  ${sorted.map(([s,total])=>html`<div class="between key-line"><button class="open-line" type="button" data-do="global-focus" data-id="${s.id}">${s.name}${s.id===focused?' · 已聚焦':''}</button><small>${s.target}</small><strong>${total.count?(total.missing?'≥ ':'')+size(total.total):'暂无用量'}</strong>${button('show-line','线路详情','next','small plain',s.id)}</div>`)}
 </section>`
}
function mountMap(){
 const map=$('.world')
 if(!map)return
 map.onclick=e=>{
  const pin=e.target.closest('[data-map-id]')
  if(!pin)return
  for(const b of document.querySelectorAll('.fleet-map button')) if(b.dataset.id===pin.dataset.mapId&&b.dataset.do==='inspect-'+pin.dataset.mapKind)b.click()
 }
 if(zoom>1 && !map.parentElement.scrollLeft) {
  const first=$('.map-pin circle',map)
  const x=first?+first.getAttribute('cx')/1080:.5
  const y=first?+first.getAttribute('cy')/540:.5
  map.parentElement.scrollTo(x*map.clientWidth-map.parentElement.clientWidth/2,y*map.clientHeight-map.parentElement.clientHeight/2)
 }
}
export const world={id:'map',label:'线路地图',icon:'globe',group:'转发管理',view:mapView,mount:mountMap,
 actions:{'global-focus':id=>{focused=id;ui.redraw()},'map-zoom':n=>{zoom=+n;ui.redraw()}}}
let cfg
function dnsView(){
 return html`${title('动态 DNS','按优先级发布入口地址。绑定线路后，依据已应用的监听、现有探测结果和额度筛选节点。',button('new-dns','新建记录','add','primary'))}
 <section class="surface block" id="dns-list">正在载入…</section>`
}
function dnsRecord({rule:r,last,checked,address,error,results,active_member}){
 const group=(catalog().entry_groups||[]).find(g=>g.id===r.entry_group)
 const order=(r.entry_group?group?.nodes:r.nodes)||[]
 const label=group?(group.name||group.id)+' · ':''
 const probe=r.service_id?name('services',r.service_id)+' · '+(r.probe==='ping'?'Ping':'TCPing'):'仅检查节点在线状态'
 const rows=[['状态',r.enabled?'已启用':'未启用'],['地址来源',label+order.map(id=>name('nodes',id)).join(' → ')],
  ['健康依据',probe],['每类地址上限',r.max_answers||1],['观察窗口','故障 '+(r.fail_seconds||0)+' 秒 · 恢复 '+(r.recover_seconds||0)+' 秒'],
  ['优先级',r.no_failback?'保留可用成员，不主动回切':'恢复后优先回切'],['最近检查',stamp(checked||last)]]
 rows.push(['取址顺序',r.interfaces_only?'仅网卡公网候选':'手填对外 IP 优先，再取网卡公网候选'],
   ['成员地址',r.all_addresses?'按上限同步全部匹配地址':'每台每族取一个地址'])
 if(r.family==='A+AAAA')rows.push(['双栈策略',r.same_member?'跟随同一活动成员':'按地址族独立选择'])
 if(r.same_member)rows.push(['最近确认成员',active_member?name('nodes',active_member):'尚未确认'],['缺族处理',r.clear_missing?'确认新值后清理本任务旧值':'保留原记录'])
 if(!results)rows.push(['地址',address||'—'])
 return html`<div class="record">
  <div class="between"><strong>${r.name==='@'?'':r.name+'.'}${r.zone} · ${r.family}</strong>
   <div class="inline">${r.enabled&&button('sync-dns','同步','refresh','small',r.id)}
    ${tool('edit-dns','编辑','edit',r.id)}${tool('delete-dns','移除','trash',r.id,'red')}</div></div>
  ${details(rows)}
  ${Object.entries(results||{}).map(([family,f])=>html`<details class="fold">
    <summary>${family} · ${f.published?.map(p=>p.address).join('、')||(f.cleared?'已清理旧值':'尚无成功记录')}</summary>
    <small>最近成功同步 · ${stamp(f.last)}</small>
    ${f.note && notice(f.note, f.published?.length ? 'warn' : '')}
    ${(f.members||[]).map(m=>{
     const active=f.published?.some(a=>a.node===m.node&&a.address===m.address)
     return html`<div class="dns-choice"><span>${name('nodes',m.node)} · ${m.address||'—'}<br>
      <small>${m.reason||(active?'已发布':'可用备选')} · 自 ${stamp(m.since)}${m.probe_at&&' · 探测于 '+stamp(m.probe_at)}</small></span></div>`
    })}
   </details>`)}
  ${error&&notice(error,'bad')}</div>`
}
async function mountDNS(){
 const el=$('#dns-list')
 if (!el)return
 const data=await request('/dns')
 if(!el.isConnected)return
 cfg=data
 el.innerHTML=html`${Object.keys(data.profiles).length===0&&notice('控制器未配置凭据。请先配置 HOPAXIS_DNS_FILE。支持 Cloudflare、阿里云、腾讯云 DNSPod、华为云与 HTTPS Webhook。','warn')}
 ${data.rules?.length?data.rules.map(dnsRecord):empty('globe','暂无记录','为专用域名创建单值、双栈或多值同步任务。')}`
}
function editDNS(id){
 if(!cfg||!Object.keys(cfg.profiles).length)throw new Error('请先配置 DNS 凭据文件。')
 const item=cfg.rules?.find(x=>x.rule.id===id)?.rule||{}
 const nodes=catalog().nodes
 const groups=catalog().entry_groups||[]
 const services=catalog().services.filter(s=>!s.disabled||s.id===item.service_id)
 const profiles=Object.entries(cfg.profiles).map(([k,v])=>[k,k+' · '+v])
 if(item.profile&&!Object.hasOwn(cfg.profiles,item.profile))profiles.unshift([item.profile,item.profile+' · 凭据不可用'])
 if (!nodes.length) throw new Error('请先登记提供地址的节点。')
 const picked=[...item.nodes||[]]
 const row = n => {
   if(!n)return ''
   const p=node(n.id).resources?.primary
   const extra=[p?.ipv4?.selected,p?.ipv6?.selected].filter(ip=>ip&&ip!==n.address)
   return [n.name||n.id,n.address,...extra].join(' · ')
 }
 const describe = id=>row(nodes.find(n=>n.id===id)) || id
 function choices(focusIndex) {
   const el=$('#dns-priority')
   const group=groups.find(g=>g.id===groupField.value)
   if(group){
     el.innerHTML=html`${group.nodes.map((id,i)=>html`<div class="dns-choice"><small>${i+1}</small><span>${describe(id)}</span></div>`)}
      ${notice('授权跟随入口组的成员和排序。仅已绑定所选线路的入口可发布。最多 16 个成员。')}`
     return
   }
   const rest=nodes.filter(n=>!picked.includes(n.id))
   el.innerHTML=html`${picked.map((id,i)=>html`<div class="dns-choice">
     <small>${i+1}</small><span>${describe(id)}</span>
     ${i>0&&tool('move-dns','上移','up',i)}
     ${tool('drop-dns','移除','close',i)}
   </div>`)}
   ${rest.length>0 && picked.length<16 && select('','dns-picker',[['','选择节点'],...rest.map(n=>[n.id,row(n)])],'',html`aria-label="选择节点"`)}`
   const selectNode=$('select',el)
   if(selectNode)selectNode.onchange=()=>{
     if(!selectNode.value)return
     picked.push(selectNode.value)
     choices(picked.length)
   }
   if(focusIndex!=null) {
     const target=$('.dns-choice:nth-child('+(focusIndex+1)+') button',el)||selectNode||$('button',el)
     target?.focus()
   }
 }
 open({title:'动态 DNS 记录',apply:'保存',body:html`
 ${select('服务商配置','profile',profiles,item.profile)}
 <div class="fields">${input('区域','zone',item.zone,html`placeholder="example.com" required`)}
 ${input('记录名','record',item.name||'@',html`required`)}</div>
 <div class="fields">${select('记录类型','family',[['A','IPv4 · A'],['AAAA','IPv6 · AAAA'],['A+AAAA','双栈 · A + AAAA']],item.family)}
 ${input('每类地址上限','max_answers',item.max_answers||1,html`type="number" required min="1" max="16"`,'填 1 只发布首选。按成员和地址顺序选取，最多 16 个。')}</div>
 <div id="dns-dual">
   ${check('双栈跟随同一活动成员','same_member',!!item.same_member,'按节点优先级选择，两个地址族不从不同入口拼接。单族监听只发布匹配的一族。')}
   <div id="dns-clear">${check('清理活动成员缺少的地址族','clear_missing',!!item.clear_missing,'仅在另一族已确认后，清理本任务登记的旧值。Webhook 须支持条件清理。')}</div>
 </div>
 <div><h3 data-i18n>地址来源</h3>
 ${check('仅使用网卡公网候选','interfaces_only',!!item.interfaces_only,'勾选后跟随网卡主地址。默认先用手填对外 IP，再从近期网卡采样取值。')}
 <div id="dns-all">${check('同步每台入口的全部匹配地址','all_addresses',!!item.all_addresses,'主地址优先，按每类上限去重。默认每台每族最多取一个。')}</div>
 ${select('入口优先级','entry_group',[['','手动选择节点'],...groups.map(g=>[g.id,(g.name||g.id)+' · '+g.nodes.length+' 台'])],item.entry_group)}
 <small data-i18n>首选节点排在最上面。只选一台时不切换。</small>
 <div id="dns-priority"></div></div>
 <div class="fields">${select('绑定线路','service_id',[['','仅在线状态（兼容单值）'],...services.map(s=>[s.id,(s.name||s.id)+' · '+s.id])],item.service_id)}
 ${select('已有探测结果','probe',[['tcp','TCPing'],['ping','Ping']],item.probe)}</div>
 ${notice('双栈、多值和入口组需绑定线路。请先在「监控与测速」为每个入口配置相应探测。DNS 只读取当前路径已有的结果。')}
 <div class="fields">${input('故障观察（秒）','fail_seconds',item.fail_seconds||0,html`type="number" required min="0" max="86400"`)}
 ${input('恢复观察（秒）','recover_seconds',item.recover_seconds||0,html`type="number" required min="0" max="86400"`)}</div>
 ${check('保留可用成员，不主动回切','no_failback',!!item.no_failback,'默认恢复后按优先级回切。每分钟检查一次，0 秒表示无需等待。')}
 <div id="dns-scope"></div>
 ${check('启用定时同步，允许更新 DNS','enabled',!!item.enabled)}
 `,
 confirm:async d=>{
  const entry_group=d.get('entry_group'),service_id=d.get('service_id'),profile=d.get('profile')
  const family=d.get('family'),max_answers=+d.get('max_answers'),managed=family==='A+AAAA'||max_answers>1
  const same_member=d.has('same_member'),clear_missing=d.has('clear_missing'),all_addresses=d.has('all_addresses')
  if(same_member&&max_answers>1&&!all_addresses)throw new Error('同一活动成员每族默认只发布一个地址，请把上限改为 1 或勾选同步全部匹配地址。')
  if(!entry_group&&!picked.length)throw new Error('请选择至少一台节点。')
  if(entry_group&&groups.find(g=>g.id===entry_group).nodes.length>16)throw new Error('动态 DNS 最多可使用 16 个入口，请选择较小的组。')
  if((entry_group||managed)&&!service_id)throw new Error('请绑定入口对应的业务线路。')
  if(managed&&!['cloudflare','webhook'].includes(cfg.profiles[profile]))throw new Error('双栈与多值仅支持 Cloudflare 或 HTTPS Webhook。')
  await request('/dns',{id:item.id||'',profile,zone:d.get('zone').trim().toLowerCase(),name:d.get('record').trim().toLowerCase(),
    family,max_answers,...(same_member&&{same_member}),...(clear_missing&&{clear_missing}),
    ...(all_addresses&&{all_addresses}),...(d.has('interfaces_only')&&{interfaces_only:true}),entry_group,nodes:entry_group?[]:picked,service_id,probe:service_id?d.get('probe'):'',
    fail_seconds:+d.get('fail_seconds'),recover_seconds:+d.get('recover_seconds'),no_failback:d.has('no_failback'),enabled:d.has('enabled')})
  close();notify('DNS 设置已保存');await mountDNS()
 }})
 const field=key=>$('#sheet [name="'+key+'"]')
 const groupField=field('entry_group')
 groupField.onchange=()=>choices()
 function scope(){
   field('probe').disabled=!field('service_id').value
   const dual=field('family').value==='A+AAAA',multiple=+field('max_answers').value>1
   $('#dns-dual').hidden=field('same_member').disabled=!dual
   if(!dual)field('same_member').checked=false
   const same=dual&&field('same_member').checked
   if(!same)field('clear_missing').checked=false
   $('#dns-clear').hidden=field('clear_missing').disabled=!same
   $('#dns-all').hidden=field('all_addresses').disabled=!multiple
   if(!multiple)field('all_addresses').checked=false
   $('#dns-scope').innerHTML=notice(same?
     (field('clear_missing').checked?
      '授权清理本任务缺少的地址族。先确认活动成员的新值，再校验并删除上一成员的旧记录。所有成员不可用时不清理。':
      '双栈只选择一个活动成员。若它只监听一族，另一族会保留旧记录，可能继续指向其他入口。'):
     dual||multiple?
     '双栈与多值限 Cloudflare 或支持记录集的 HTTPS Webhook。请使用专用空记录。每个地址族独立同步，无可用地址时保留该族原值。':
     '只授权专用单值记录。启用后允许替换对应类型的原地址，无可用地址时保留原值。','warn')
 }
 for(const key of ['family','max_answers','service_id','same_member','clear_missing'])field(key).oninput=scope
 scope()
 const priority=$('#dns-priority')
 priority.addEventListener('click',e=>{
   const btn=e.target.closest('button[data-do]')
   if (!btn || ui.busy)return
   const i=Number(btn.dataset.id)
   if(btn.dataset.do==='move-dns' && i>0) {
     picked.splice(i-1,0,...picked.splice(i,1))
     choices(i-1)
   } else if(btn.dataset.do==='drop-dns') {
     picked.splice(i,1)
     choices(i)
   }
 })
 choices()
}
export const dns={id:'dns',label:'动态 DNS',icon:'dns',group:'网络资源',view:dnsView,mount:mountDNS,actions:{
 'new-dns':()=>editDNS(),'edit-dns':editDNS,
 'delete-dns':id=>ask('移除同步任务','这会停止后续同步，已有 DNS 记录保持不变。','确认移除',async()=>{await request('/dns/'+id,undefined,'DELETE');close();notify('任务已移除');await mountDNS()}),
 'sync-dns':id=>ask('同步 DNS',cfg?.rules?.find(x=>x.rule.id===id)?.rule?.clear_missing?
   '按当前健康状态和观察窗口选择活动成员。确认新地址后，允许清理该成员未监听地址族的本任务旧记录。':
   '按当前健康状态和观察窗口核对已授权的记录。某个地址族无可用地址时会单独保留原值。','确认同步',async()=>{
   try{await request('/dns/'+id+'/sync',{});close();notify('同步检查通过')}
   finally{await mountDNS()}
 },false)
}}
