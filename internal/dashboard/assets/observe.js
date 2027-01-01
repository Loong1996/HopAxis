import {paint} from './live-dom.js'
import {t} from './i18n.js'
import {showRouteHealth} from './route-health.js'
import {udpResult} from './diagnostic-view.js'
import {openCalendar} from './health-probes-calendar.js'
import {startNodeUsage} from './management-traffic.js'
import {html, $, title, options, button, tabs, status, size, stamp, notice, empty, details} from './ui.js'
import {ui, name, node, nodeStatus, request, rate} from './state.js'
import {changeSpeed,speedPlan,speedSelectors,speedControls,speedBudget,speedConfirm,speedReport,exportSpeed} from './observe-speed.js'
import {ask, close, notify} from './sheet.js'

const kinds={tcp:'TCPing', ping:'Ping', 'tcp-rate':'分段 TCP 测速', 'udp-rate':'分段 UDP 测速','tcp-chain-rate':'整链 TCP 测速','udp-chain-rate':'整链 UDP 测速'}
Object.assign(kinds,{traceroute:'Traceroute 路由追踪',mtr:'MTR 路由报告'})
const kindsList=Object.entries(kinds)
const trace=()=>kind==='traceroute'||kind==='mtr'
let selected='', path='', kind='tcp', hop=0, mode='cpu'
let poll, generation=0, running=false, records=[]
const speed = () => kind.endsWith('-rate')
const chain = () => kind.endsWith('-chain-rate')
const intervalOptions=[['0','关闭'],['5','每 5 分钟'],['15','每 15 分钟'],['30','每 30 分钟'],['60','每小时']]
const pct = x => Number.isFinite(x) ? x.toFixed(1)+'%' : '—'
const num = x => Number.isFinite(x) ? +x.toFixed(2) : '—'
const modes={cpu:'CPU',load:'负载',memory:'内存',disk:'磁盘',tcp:'TCP',udp:'UDP',rx:'接收',tx:'发送'}
const format=(field,n)=>!Number.isFinite(n)?'—': ['rx','tx'].includes(field)?rate(n):['cpu','memory','disk'].includes(field)?pct(n):String(n)

function choose(label,id,values,value){
  return html`<label><span>${label}</span><select data-observe="${id}" aria-label="${label}">${options(values,value)}</select></label>`
}
function gauges(sample={}){
  const values=[
    ['CPU',pct(sample.cpu),sample.has_load?'负载 '+sample.load.map(n=>n.toFixed(2)).join(' / '):'暂无负载数据'],
    ['内存',pct(sample.memory),sample.memory_bytes?'共 '+size(sample.memory_bytes):'暂无数据'],
    ['数据盘',pct(sample.disk),sample.disk_bytes?'共 '+size(sample.disk_bytes):'暂无数据'],
    ['TCP / UDP',(sample.tcp??'—')+' / '+(sample.udp??'—'),'已连接 TCP / 在用 UDP 套接字'],
  ]
  return html`<div class="observe-metrics">${values.map(([label,value,hint])=>html`
    <div><small>${label}</small><strong>${value}</strong><small>${hint}</small></div>`)}
  </div>`
}
function metrics(){
  const data=node(selected)
  const m=data.resources
  const local=m?.addresses?.filter(ip=>!m.public?.includes(ip))||[]
  return html`<section class="surface block observe-panel" data-live-node="${selected}">
    <div class="between"><div class="inline"><h2>资源监控</h2>${nodeStatus(data)}</div>
      ${choose('监控节点','node',ui.state.catalog.nodes.map(n=>[n.id,n.name||n.id]),selected)}
    </div>
    ${!data.online&&notice('节点尚未连接。以下读数保留上一次上报结果。','warn')}
    <div data-live-gauges>${m?gauges(m):notice('等待 Node 上报资源样本。旧版节点请先升级。')}</div>
    <small data-live-at></small>
    ${data.enrolled&&!ui.state.staff&&html`<div>${button('observe-calendar','在线日历与离线时段','history','small')}</div>`}
    ${m && html`<div class="observe-addresses">
      ${details([
       ['网卡公网地址',m.public?.join('、')||'未检测到'],
       ['其他网卡地址',local.join('、')||'未检测到'],
       ['运行时间',m.uptime ? Math.floor(m.uptime/86400)+' 天 '+Math.floor(m.uptime%86400/3600)+' 小时':'—'],
       ...(!ui.state.staff?[['诊断与测速端口',m.probe_port||'未启用'],['路由诊断授权',m.linux_tools?.trace_enabled?'已启用':'未启用']]:[]),
       ...(m.linux_tools?[['Linux 工具','Traceroute '+(m.linux_tools.traceroute?'已找到':'未找到')+' · MTR '+(m.linux_tools.mtr?'已找到':'未找到')+(m.linux_tools.builtin?' · 可用内置诊断':'（仅检查本机路径）')]]:[]),
       ['采集时间',html`<span data-live-time>${stamp(m.sampled_at)}</span>`],
      ])}
    </div>`}
    <div class="between"><h3>最近 72 小时</h3>${tabs('observe-mode',modes,mode,'监控指标')}</div>
    <div class="observe-chart" id="observe-chart">读取历史中…</div>
    <p>每分钟保留一个样本。曲线断开表示缺少读数，容器内的读数以节点可见的资源为准。</p>
  </section>`
}
function renderChart(series){
  const chart=$('#observe-chart')
  if(!chart)return
  const points=series.filter(p=>Number.isFinite(p[mode]))
  if(!points.length){
    chart.innerHTML=html`<small>暂无该指标历史。CPU 需要两次采样，无法采集的指标不会记为零。</small>`
    return
  }
  const now=Math.max(Date.now()/1000,points.at(-1).at)
  const max=['cpu','memory','disk'].includes(mode)?100:Math.max(1,...points.map(p=>p[mode]))
  const x=p=>Math.max(0,Math.min(100,(p.at-now+259200)/2592))
  const y=p=>100-100*p[mode]/max
  const d=points.map((p,i)=>(!i||p.at-points[i-1].at>100?'M':'L')+x(p).toFixed(3)+' '+y(p).toFixed(2)).join(' ')
  const last=points.at(-1)
  chart.innerHTML=html`<div class="observe-legend"><span>${format(mode,max)}</span>
    <span>最新 ${format(mode,last[mode])} · ${stamp(last.at*1000)}</span></div>
    <svg viewBox="0 0 100 100" preserveAspectRatio="none" role="img" aria-label="${modes[mode]}用量趋势">
      <path d="M0 25H100M0 50H100M0 75H100" stroke="currentColor" opacity=".16" vector-effect="non-scaling-stroke"/>
      <path d="${d}" stroke="currentColor" fill="none" stroke-width="2" vector-effect="non-scaling-stroke"/>
      ${points.map((p,i)=>html`<path d="M${x(p)} ${y(p)} l.01 0" stroke="currentColor" stroke-width="${i===points.length-1?6:1.5}" stroke-linecap="round" vector-effect="non-scaling-stroke"><title>${stamp(p.at*1000)} · ${format(mode,p[mode])}</title></path>`)}
    </svg>
    <div class="observe-legend"><span>72 小时前</span><span>36 小时前</span><span>现在</span></div>`
}
const pathKey=r=>r.service_id+'/'+r.entry
function route(){return ui.state.plan.routes.find(r=>pathKey(r)===path)}
function inputs(){
  const routes=ui.state.plan.routes
  if(!routes.length)return empty('routes','没有可测试的线路','启用线路后可检查每一段的连接状态。',button('page','查看线路','routes','plain','routes'))
  if(!route()){
    path=pathKey(routes[0])
    changeSpeed('route')
  }
  const ids=route().listener_ids
  if(hop<0||hop+1>=ids.length)hop=0
  const plan=speed()?speedPlan(route(),kind,hop):null
  const hops=plan?.hops||ids.map(key=>ui.state.plan.listeners.find(l=>l.id===key)?.node_id)
  const reverse=ui.state.plan.listeners.find(l=>l.id===ids[0])?.strategy==='reverse'
  const wg=ui.state.plan.listeners.some(l=>ids.includes(l.id)&&l.wireguard)
  const tools=node(hops[hop])?.resources?.linux_tools
  const policy=route().exits?.length
  const fixed=!!ui.state.plan.listeners.find(l=>l.id===ids[0])?.relay_chain?.length
  const traceIssue=hops.length<2?'此线路没有相邻的自管节点。':
    policy&&(!fixed||hop!==0)?'多出口策略仅支持固定中转链的第一跳。':
    !tools?.trace_enabled?'节点未启用路由诊断，请确认版本和本机授权。':
    !tools.builtin&&!tools[kind]?'发起节点未检测到对应的 Linux 工具。':''
  const invalid=wg||reverse||trace()&&traceIssue||plan?.error
  return html`<div class="observe-select">
      ${choose('线路与入口','route',routes.map(r=>[pathKey(r),name('services',r.service_id)+' · '+name('nodes',r.entry)+' ('+r.port+')']),path)}
      ${choose('检查方式','kind',kindsList,kind)}
      ${plan&&speedSelectors(plan,choose)}
      ${(trace()||speed()&&!chain())&&hops.length>1&&choose('自管节点区段','hop',hops.slice(1).map((n,i)=>[String(i),name('nodes',hops[i])+' → '+name('nodes',n)]),String(hop))}
    </div>
    ${plan&&!wg&&!reverse&&speedControls(plan,choose)}
    ${trace()&&!wg&&!reverse&&hops.length>1&&(!policy||(fixed&&hop===0))&&html`<div class="observe-leg"><small>支持相邻节点 IP 和域名。映射入口先核验中转来源。ICMP 不可用时，TCP 线路可用当前下一跳端口追踪。下方配置仅用于缩小本机授权。</small>
      <code class="observe-grant">HOPAXIS_OBSERVE_TRACE=${ids[hop]}@${hops[hop+1]}@${route().via[hop]}</code></div>`}
    <div class="between">
      ${wg?notice('WireGuard 监听禁止通过主机网络探测。','warn'):reverse?notice('反向隧道不支持正向检测。','warn'):trace()?(traceIssue?notice(traceIssue,'warn'):html`<p>最多 12 跳，运行上限 15 秒。结果仅管理员可见。</p>`):plan?(hops.length<2?notice(plan.error,'warn'):html`<p>仅测试所选自管区段，先上传后下载。不经过业务内核、商家内部或最终落地，不切换业务路径。</p>`):
        html`<p>每个自管节点向自己的下一跳检测 3 次。${kind==='tcp'?'只检查 TCP 建连，未验证应用响应。':'ICMP 需要系统允许，超时不能直接认定业务不可用。'}</p>`}
      ${!ui.state.staff&&button('observe-health','线路诊断','flow','small')}
      <button type="button" class="btn primary" data-do="observe-run" ${invalid||running?'disabled':''}>${running?'测试中…':trace()?'授权并诊断':'开始测试'}</button>
    </div>`
}
function throughput(result,udp){
  return html`<div><strong>${num(result.mbps)} Mbit/s</strong> · ${size(result.bytes)} · ${num(result.seconds)} 秒
    ${udp&&html`<span> · 丢包 ${pct(result.loss_pct)} · 抖动 ${num(result.jitter_ms)} ms</span>`}</div>`
}
function leg(step,row){
  if(step.udp==='receive')return ''
  if(step.udp)return html`<div class="observe-leg"><strong>${name('nodes',step.node)} → ${step.udp==='target'?step.target:name('nodes',step.target)}</strong>${udpResult(row,step.node)}</div>`
  const r=step.result
  const ok=r.status==='done', fail=r.status==='failed'
  const test=row.kind.endsWith('-rate')
  const label=test?(name('nodes',step.node)+' · '+(step.relay?'中继':step.receiver?'接收端':'发起端')):((row.kind==='diagnose'?'TCP · ':'')+name('nodes',step.node)+' → '+step.target)
  const count=r.attempts||0, received=r.received||0
  const incomplete=received<count
  return html`<div class="observe-leg"><div class="inline"><strong>${label}</strong>
    ${status(r.status==='skipped'?'已跳过':fail?'失败':ok?(incomplete?'部分成功':'已完成'):r.status==='ready'?'接收端就绪':r.status==='running'?'测速中':'等待结果',fail?'bad':incomplete?'warn':ok?'ok':'muted')}</div>
    ${count>0&&html`<small>${received}/${count} 成功 · ${row.kind==='ping'?'丢包率':'建连失败率'} ${pct(100*(count-received)/count)}
      ${received>0 && html` · 平均 ${num(r.average_ms||0)} ms · 最快 ${num(r.min_ms||0)} ms · 最慢 ${num(r.max_ms||0)} ms`}</small>`}
    ${r.error&&html`<small class="bad">${r.error}</small>`}
    ${r.output&&html`<pre class="observe-trace" tabindex="0" aria-label="路由诊断报告">${r.output}</pre><small>星号或中间跳丢包可能由限流造成，完成仅表示工具正常退出。</small>`}
    ${r.upload&&html`上传 ${throughput(r.upload,ok&&row.kind.startsWith('udp-'))}`}
    ${r.download&&html`下载 ${throughput(r.download,ok&&row.kind.startsWith('udp-'))}`}
  </div>`
}
function record(row){
  const pair=row.kind.endsWith('-rate')?row.steps.map(s=>name('nodes',s.node)).reverse().join(' → '):name('nodes',row.entry)
  return html`<article class="observe-result">
    <div class="between"><strong>${name('services',row.service_id)} · ${pair} · ${row.kind==='diagnose'?'线路诊断':kinds[row.kind]}</strong>
      <small>${stamp(row.created)} · 版本 ${row.revision}</small></div>
    ${row.kind.endsWith('-rate')&&speedReport(row)}
    ${row.steps.map(s=>leg(s,row))}
  </article>`
}
export function observePage(){
  if(ui.inspectSegment){
    path=ui.inspectSegment.id+'/'+ui.inspectSegment.entry
    selected=ui.inspectSegment.entry
    kind='tcp'
    hop=0
    ui.inspectSegment=null
  }
  const nodes=ui.state.catalog.nodes
  if(!nodes.some(n=>n.id===selected))selected=nodes[0]?.id||''
  return html`${title('监控与测速','单独检查节点资源和已配置的业务路径。')}
    <div id="observe-page">
     ${nodes.length ? metrics() : html`<section class="surface block">${empty('node','尚未接入节点','请先接入一台自管节点。',button('view-nodes','查看节点','node'))}</section>`}
     <section class="surface block observe-panel">
      <h2>链路测试</h2>
      <div id="observe-inputs">${inputs()}</div>
      ${!ui.state.staff&&ui.state.plan.routes.length>0&&html`<div>${button('observe-path-calendar','线路与分段质量日历','history','small')}</div>`}
      <div id="observe-latency" hidden></div>
      <h3>最近测试</h3>
      <div id="observe-sync" hidden role="status"></div>
      <div id="observe-results" aria-live="polite">读取记录中…</div>
     </section>
    </div>`
}
async function history(turn){
  if(!selected)return
  const series=await request('/observe/history?node='+encodeURIComponent(selected))
  if(turn===generation)renderChart(series)
}
function changed(event){
  const el=event.target
  switch(el.dataset.observe){
    case 'node':selected=el.value;return redraw()
    case 'route':path=el.value;hop=0;changeSpeed('route');break
    case 'relay':case 'exit':case 'load':case 'seconds':
      changeSpeed(el.dataset.observe,el.value,kind)
      break
    case 'kind':kind=el.value;break
    case 'hop':hop=Number(el.value);break
    default:return
  }
  $('#observe-inputs').innerHTML=inputs()
  reloadLatency(generation)
  $('[data-observe="'+el.dataset.observe+'"]')?.focus({preventScroll:true})
}
function adjustRate(event){
  const el=event.target
  if(el.dataset.observe!=='mbps'||!speed())return
  changeSpeed('mbps',el.value,kind)
  const plan=speedPlan(route(),kind,hop)
  $('#observe-budget').innerHTML=speedBudget(plan)
  $('[data-do="observe-run"]').disabled=running||!!plan.error
}
function redraw(){
  const main=$('#observe-page')?.closest('main')
  if (!main)return
  main.innerHTML=observePage()
  mountObserve()
}
function report(error,where,turn){
  if(turn!==generation)return
  if(error.status===401)return window.dispatchEvent(new Event('session-expired'))
  const target=$(where)
  if(target)target.innerHTML=notice(error.message,'bad')
}
async function results(turn,activeID=''){
  if(turn!==generation||!$('#observe-page'))return
  const rows=await request('/observe/tests'+(activeID?'?live='+encodeURIComponent(activeID):''))
  const dest=$('#observe-results')
  if(turn!==generation||!dest)return
  $('#observe-sync').hidden=true
  const partial=activeID&&rows.length===1&&rows[0].id===activeID&&!rows[0].finished&&records[0]?.id===activeID&&dest.firstElementChild
  if(partial){
    if(JSON.stringify(records[0])!==JSON.stringify(rows[0])){
      records[0]=rows[0]
      dest.firstElementChild.outerHTML=record(rows[0])
    }
  }else{
    records=rows
    paint(dest,rows.length?html`${rows.map(record)}`:html`<small>暂无测试记录。</small>`)
  }
  const active=rows.find(r=>!r.finished)
  const changed=running!==!!active
  running=!!active
  if(changed)$('#observe-inputs').innerHTML=inputs()
  if(!active){
    if(changed)reloadLatency(turn)
    return
  }
  const live=active.speed?.live
  poll=setTimeout(()=>readResults(turn,live?active.id:''),live?400:1800)
}
function readResults(turn,activeID=''){
  results(turn,activeID).catch(e=>{
    const error=$('#observe-sync')
    if(turn!==generation||!error)return
    if(e.status===401||e.status===403||e.status===404){
      records=[]
      return report(e,'#observe-results',turn)
    }
    error.hidden=false
    error.innerHTML=notice(e.message+' 正在重试读取测试状态，未重复发起测试。','warn')
    poll=setTimeout(()=>readResults(turn,activeID),2000)
  })
}
export function mountObserve(){
  const turn=++generation
  clearTimeout(poll)
  records=[]
  const root=$('#observe-page')
  if(!root)return
  root.onchange=changed
  const live=root.querySelector('[data-live-node]')
  if(live){
   live.addEventListener('management-live',e=>{
    const row=e.detail
    if(!row||row.id!==selected||!live.isConnected||turn!==generation)return
    const at=live.querySelector('[data-live-at]')
    if(row.resources){
     live.querySelector('[data-live-gauges]').innerHTML=gauges(row.resources)
     const time=live.querySelector('[data-live-time]')
     if(time)time.textContent=stamp(row.resources.sampled_at)
    }
    at.textContent=stamp(row.resources?.sampled_at)+' · ↓ '+rate(row.rx_rate)+' ↑ '+rate(row.tx_rate)
   })
   startNodeUsage()
  }
  root.oninput=adjustRate
  reloadLatency(turn)
  history(turn).catch(e=>report(e,'#observe-chart',turn))
  readResults(turn)
}
function verifyButton(from,to,segment){
 if(ui.state.staff||![from,to].every(id=>node(id).drivers?.includes('observe-path-v2')))return ''
 if(speed()&&!node(to).drivers.includes('observe-auto-port-v1'))return ''
 return html`<div class="between record"><span data-i18n-skip>${name('nodes',from)} → ${name('nodes',to)}</span>
  ${button('observe-verify','核验域名与端口','link','small',String(segment))}</div>`
}

function verifySegment(index){
 const r=route(),segment=Number(index)
 if(!r||!Number.isInteger(segment)||segment<0||ui.state.staff)return
 const plan=speed()?speedPlan(r,kind,hop):null
 if(plan?.error)throw new Error(plan.error)
 const members=plan?.participants||r.listener_ids.slice(hop,hop+2).map(id=>ui.state.plan.listeners.find(l=>l.id===id)?.node_id)
 if(!members[segment+1])return
 const payload={kind,service_id:r.service_id,entry:r.entry,hop:chain()?0:hop,segment,revision:ui.state.revision,...plan?.request,confirm:true}
 ask('核验域名与端口',html`<h3 data-i18n-skip>${members.slice(segment,segment+2).map(id=>name('nodes',id)).join(' → ')}</h3>
  ${notice('仅在已部署的两个相邻节点间，用空闲的中转端口做一次握手。核验最长需 24 秒，不改白名单，不开启防火墙。')}
  <p data-i18n>核验通过后返回确认页。仍需单独授权测速或路由诊断。</p>`,
  '开始核验',async()=>{
   const res=await request('/observe/path/verify',payload)
   close()
   notify('已核验相邻端口 '+res.external_port+' → '+res.probe_port)
   if(ui.page==='observe'&&route()===r&&kind===payload.kind&&ui.state.revision===payload.revision)await start()
  },false)
}
async function start(){
  const r=route()
  if(!r)throw new Error('请选择线路')
  const submission={kind,service_id:r.service_id,entry:r.entry,hop:trace()||speed()&&!chain()?hop:0}
  async function run(payload=submission){
    await request('/observe/tests',payload)
    close()
    running=true
    if($('#observe-inputs'))$('#observe-inputs').innerHTML=inputs()
    notify('已提交链路测试')
    mountObserve()
  }
  if(trace()){
    const revision=ui.state.revision
    const pair=r.listener_ids.slice(hop,hop+2).map(id=>ui.state.plan.listeners.find(l=>l.id===id)?.node_id)
    const extra=verifyButton(pair[0],pair[1],0)
    return ask('确认一次性路由诊断',html`${notice(`我已获授权管理 ${pair.join(' → ')}。允许在版本 ${revision} 上向下一跳 ${r.via[hop]} 所在的主机运行一次 ${kinds[kind]}。允许使用 ICMP 或在当前 TCP 端口做限跳握手。报告可能包含内部 IP。`,'warn')}${extra}`,'授权并执行',async()=>{
      const {grant}=await request('/observe/authorize',{...submission,revision})
      await run({...submission,grant})
    },false)
  }
  if(!speed())return run()
  const plan=speedPlan(r,kind,hop)
  if(plan.error)throw new Error(plan.error)
  if(!ui.state.staff&&plan.participants.some(id=>node(id).drivers?.includes('observe-path-v2'))){
    const result=await request('/observe/path',{...submission,...plan.request})
    if(result.revision!==ui.state.revision||route()!==r||submission.kind!==kind)throw new Error(t('线路配置有变，请刷新后重新授权'))
    plan.edges=result.path.map(e=>({...e,port:e.probe_port,external:e.external_port||e.probe_port}))
    plan.preview=true
  }
  const checks=plan.preview&&plan.edges.map((e,i)=>!e.verified&&verifyButton(e.from,e.to,i))
  ask('确认临时带宽测试',html`${speedConfirm(plan)}${checks}`,'开始测速',()=>run({...submission,...plan.request}),false)
}
export const observeActions={
  'observe-verify':verifySegment,
  'observe-calendar':()=>openCalendar({node:selected}),
  'observe-path-calendar':()=>openCalendar({route:route(),kind:kind==='ping'?'ping':'tcp'}),
  'observe-mode':id=>{mode=id;redraw()},
  'observe-health':()=>showRouteHealth(route().service_id,route().entry),'observe-run':start,
  'observe-stop':id=>{
    if(ui.state.staff||!records.some(r=>r.id===id&&r.speed&&!r.finished))return
    ask('停止测速',notice('停止本次双向传输，保留已收到的曲线与结果。','warn'),'确认停止',async()=>{
      await request('/observe/speed/stop',{id})
      close()
      mountObserve()
    })
  },
  'observe-export':id=>exportSpeed(records.find(r=>r.id===id)),
  'observe-schedule':schedule,
  'observe-quality':id=>{
    if(!qualityData||!Object.hasOwn(qualityModes,id))return
    qualityMode=id
    renderQuality()
    $('#observe-quality [aria-pressed="true"]')?.focus({preventScroll:true})
  },
}
const qualityModes={latency:'延迟',jitter:'轮间波动',success:'成功率'}
function pollObserve(){
  const turn=generation
  if(!$('#observe-page'))return
  history(turn).catch(e=>report(e,'#observe-chart',turn))
  if(!running){
    readResults(turn)
    reloadLatency(turn,true)
  }
}
export default {poll:pollObserve,id:'observe',label:'监控与测速',group:'运行监控',icon:'gauge',view:observePage,mount:mountObserve,actions:observeActions}
let latencyRequest=0, qualityMode='latency', qualityData

function reloadLatency(turn,quiet=false){
  const token=++latencyRequest
  if(!quiet)qualityData=null
  const dest=$('#observe-latency')
  const r=route()
  if(!dest)return
  const reverse=r && ui.state.plan.listeners.find(l=>l.id===r.listener_ids[0])?.strategy==='reverse'
  dest.hidden=!r||speed()||trace()||reverse||ui.state.plan.listeners.some(l=>r.listener_ids.includes(l.id)&&l.wireguard)
  if(dest.hidden)return
  if(!quiet)dest.innerHTML=html`<small>读取分段历史中…</small>`
  const query=new URLSearchParams({service_id:r.service_id,entry:r.entry,kind})
  request('/observe/latency?'+query).then(data=>{
    if(!dest.isConnected||turn!==generation||token!==latencyRequest)return
    qualityData=data
    paint(dest,html`<div class="between"><h3>${kinds[kind]} 历史</h3>
      <div class="inline">${choose('自动探测','period',intervalOptions,String(data.minutes))}
      ${button('observe-schedule','应用周期','done','small')}</div></div>
      ${data.reason&&notice('本轮未采集，'+data.reason,'warn')}
      <small>最近 7 天内最多 288 轮。无读数不计入失败，连续三轮各三次均无响应会标记持续失败。</small>
      <div id="observe-quality"></div>`,quiet)
    renderQuality()
  }).catch(e=>{if(token===latencyRequest)report(e,'#observe-latency',turn)})
}
function renderQuality(){
  const dest=$('#observe-quality')
  if(!dest||!qualityData)return
  const {series,segments,minutes}=qualityData
  if(!series?.length||!segments?.length){
    dest.innerHTML=html`<p>暂无样本，请先测试或启用周期探测。</p>`
    return
  }
  const mixed=new Set(segments.map(s=>s.state)).size>1
  dest.innerHTML=html`<div class="between"><h3>分段质量</h3>${tabs('observe-quality',qualityModes,qualityMode,'分段历史指标')}</div>
    ${mixed&&notice('最近一轮各段状态不同，请对照下方发起节点与目标查看。各段独立检测。','warn')}
    <small>${qualityMode==='jitter'?'相邻两轮平均延迟之差的绝对值。中断或整轮失败后重新计算。':qualityMode==='success'?'每轮响应次数占实际尝试次数的比例。':'每轮只计算成功响应的平均延迟。P95 按各轮平均值排序计算。'} 红点表示整轮无响应。</small>
    ${segments.map((s,i)=>latencyLine(series,s,i,minutes))}`
}
const reading=n=>Number.isFinite(n)?num(n)+' ms':'—'
const segmentStates={ok:['全部响应','ok'],partial:['部分响应','warn'],failed:['无响应','bad'],unknown:['未完成','muted'],stale:['数据已过期','muted']}
function latencyLine(series,s,index,minutes){
  const gap=(Math.max(5,minutes)*2+1)*60000
  const points=series.map(row=>{
    const step=row.steps?.[index]
    const r=step?.node===s.node&&step.target===s.target?step.result:null
    return {at:+new Date(row.created),r,ms:r?.received?r.average_ms??0:null}
  })
  const percent=qualityMode==='success'
  const formatValue=percent?pct:reading
  for(const [i,p] of points.entries()){
    const prev=points[i-1]
    p.adjacent=prev&&p.at>prev.at&&p.at-prev.at<=gap
    if(percent)p.value=p.r?.attempts?100*(p.r.received||0)/p.r.attempts:null
    else if(qualityMode==='jitter')p.value=p.adjacent&&p.ms!=null&&prev.ms!=null?Math.abs(p.ms-prev.ms):null
    else p.value=p.ms
  }
  const first=points[0].at, last=points.at(-1).at
  const max=percent?100:Math.max(1,...points.map(p=>p.value??0))
  const x=p=>first===last?50:1+98*(p.at-first)/(last-first)
  const y=p=>94-88*(p.value??0)/max
  const d=points.map((p,i)=>{
    if(p.value==null)return ''
    const connect=p.adjacent&&points[i-1].value!=null
    return (connect?'L':'M')+x(p).toFixed(3)+' '+y(p).toFixed(2)
  }).join(' ')
  const successful=s.attempts?pct(100*s.received/s.attempts):'—'
  const label=qualityModes[qualityMode]
  return html`<div class="observe-leg">
   <div class="between"><strong>${name('nodes',s.node)} → ${s.target}</strong>
     ${s.alarm?status('持续失败','bad'):status(...(segmentStates[s.state]||segmentStates.unknown))}</div>
   <small>成功率 ${successful}（${s.received} / ${s.attempts}） · 平均延迟 ${s.received?reading(s.average_ms):'—'} · P95 ${reading(s.p95_ms)} · 平均轮间波动 ${reading(s.jitter_ms)}</small>
   <div class="observe-chart latency-line">
     <div class="observe-legend"><span>上限 ${formatValue(max)}</span><span>最近一轮${label} ${formatValue(points.at(-1).value)}</span></div>
     <svg viewBox="0 0 100 100" preserveAspectRatio="none" role="img" aria-label="分段${label}趋势">
       <path d="M0 50H100" stroke="currentColor" opacity=".16" vector-effect="non-scaling-stroke"/>
       <path d="${d}" stroke="currentColor" fill="none" stroke-width="2" vector-effect="non-scaling-stroke"/>
       ${points.map(p=>{
         const failed=p.r?.attempts===3&&!p.r.received
         if(p.value==null&&!failed)return ''
         return html`<path class="${failed?'failed':''}" d="M${x(p)} ${y(p)}l.01 0" stroke="currentColor" stroke-width="5" stroke-linecap="round" vector-effect="non-scaling-stroke"><title>${stamp(p.at)} · ${failed?'未收到响应':formatValue(p.value)}</title></path>`
       })}
     </svg>
     <div class="observe-legend"><span>${stamp(first)}</span><span>${stamp(last)}</span></div>
   </div>
   ${!!s.events?.length&&html`<details class="observe-events"><summary>异常与恢复记录（${s.events.length}）</summary>
     ${s.events.slice().reverse().map(e=>html`<div class="between"><span>${stamp(e.at)}</span>${e.state==='alarm'?status('持续失败','bad'):status('重新收到响应','ok')}</div>`)}
   </details>`}</div>`
}
function schedule(){
  const r=route()
  const minutes=Number($('[data-observe="period"]')?.value)
  if(!r||speed()||trace()||!Number.isInteger(minutes))throw new Error('请选择线路与探测周期')
  const data={kind,service_id:r.service_id,entry:r.entry,minutes,revision:ui.state.revision}
  const message=minutes?'每 '+minutes+' 分钟由该路径上的自管节点向生效的下一跳或落地发起 3 次 '+kinds[kind]+'。请确认已获得相关端点测试授权。路径配置改变后需重新启用。':'立即停止安排后续探测，已启动的测试可在限时内完成。'
  ask(minutes?'确认开启周期探测':'确认关闭周期探测',notice(message,'warn'),'确认',async()=>{
    await request('/observe/schedule',data)
    close()
    notify(minutes?'已设置周期探测':'已关闭周期探测')
    mountObserve()
  },false)
}
