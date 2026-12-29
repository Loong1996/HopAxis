import {html,$,button,title,status,notice,input,empty,size} from './ui.js'
import {request,catalog} from './state.js'
import {open,ask,close,notify} from './sheet.js'

function view(){
  return html`${title('来源分析','仅主管理员可见。按客户端 IP 汇总入口收发字节，地区仅匹配本地网段表。',button('sources-refresh','刷新','refresh'))}
    <section class="surface block" id="sources" aria-live="polite"><p>正在读取来源设置…</p></section>`
}
const amount = row => html`<strong>${size(row.rx+row.tx)}</strong> · ↑ ${size(row.rx)} · ↓ ${size(row.tx)}`

async function mount(){
  const box=$('#sources')
  if(!box)return
  const d=await request('/sources')
  if(!box.isConnected)return
  box.settings={hours:d.hours,regions:d.regions||[]}
  const names = kind=>new Map(catalog()[kind].map(x=>[x.id,x.name||x.id]))
  const nodes=names('nodes'), services=names('services')
  box.innerHTML=html`
    <div class="between">
      <div>${status(d.enabled?'采集中':'采集已关闭',d.enabled?'ok':'muted')} 最多保留 ${d.hours} 小时 · ${d.regions?.length||0} 个网段</div>
      <div class="actions">${button('sources-settings','地区与保留时间','settings')}
        ${d.enabled?button('sources-stop','关闭并清空','trash','red'):button('sources-start','开启采集','play','primary')}</div>
    </div>
    ${notice('来源明细仅保存在内存中。重启控制器或停用应用会停止采集并清空记录。只统计用户态入口的新 TCP 连接与 UDP 流量，不能用于计费。')}
    ${d.limited&&notice('已达到采集上限，以下结果可能不完整。','warn')}
    ${!d.total?empty('globe',d.enabled?'等待入口流量':'尚未采集来源',d.enabled?'有新连接后，请稍候刷新。':'开启前请确认已获得采集客户端 IP 的授权。'):html`
      <h2>地区用量 · ${d.areas.length} 个分组</h2>
      ${d.areas.map(a=>html`<div class="record between"><span>${a.region} · ${a.clients} 个 IP</span><span>${amount(a)}</span></div>`)}
      <h2>来源排行 · 显示 ${d.sources.length} / ${d.total} 个 IP</h2>
      <p>按双向用量从高到低排列。展开查看关联线路和入口节点。</p>
      ${d.sources.map((r,i)=>html`<details class="record">
        <summary>${i+1}. <bdi>${r.ip}</bdi> · ${r.region} · ${amount(r)}</summary>
        ${r.routes.map(l=>html`<p>${services.get(l.service)||l.service} · ${nodes.get(l.node)||l.node} · ${amount(l)}</p>`)}
      </details>`)}
    `}`
}
async function change(payload){
  await request('/sources',payload)
  close()
  if(payload.action==='stop')$('#sources')?.replaceChildren()
  notify(payload.action==='stop'?'来源采集已关闭，记录已清空':'来源设置已保存')
  await mount()
}
function edit(start){
  const d=$('#sources').settings
  open({title:start?'开启来源采集':'地区与保留时间',apply:start?'继续':'保存设置',body:html`
    ${input('保留时间（小时）','hours',d.hours,html`type="number" required min="1" max="168" step="1"`,'按 UTC 整点清理，缩短时间会立即删除超期数据。')}
    <label class="field"><span>本地地区表（选填）</span>
      <textarea rows="7" name="regions" spellcheck="false" placeholder="192.0.2.0/24 华东&#10;2001:db8::/32 华南">${d.regions.map(x=>x.cidr+' '+x.name).join('\n')}</textarea>
      <small>每行填写 CIDR 和地区名，最多 512 行。重叠时使用最长前缀，未覆盖的地址显示为「未匹配」。</small>
    </label>${notice('地区表和保留设置保存到控制器。系统不会向外部服务查询地址。')}`,
    confirm:f=>{
      const regions=f.get('regions').split(/\r?\n/).map(x=>x.trim()).filter(Boolean).map(line=>{
        const [cidr,...parts]=line.split(/\s+/)
        if(!parts.length)throw new Error('请在每个网段后填写地区名。')
        return {cidr,name:parts.join(' ')}
      })
      const data={hours:Number(f.get('hours')),regions}
      if(!start)return change({...data,action:'configure'})
      ask('确认采集客户端 IP',notice('所有支持的入口节点将向控制器上报客户端 IP、入口监听和收发字节，最多保留 '+data.hours+' 小时。请确认已获得授权。','warn'),'已获授权，开启采集',()=>change({...data,action:'enable',confirm:true}),false)
    }
  })
}
export default {id:'sources',label:'来源分析',group:'运行与维护',icon:'globe',view,mount,actions:{
  'sources-refresh':mount,'sources-settings':()=>edit(false),'sources-start':()=>edit(true),
  'sources-stop':()=>ask('关闭并清空来源统计',notice('立即清空控制器记录，节点下次心跳或授权到期后清空内存。保留地区表和保留时间。','warn'),'关闭并清空',()=>change({action:'stop'}))
}}
