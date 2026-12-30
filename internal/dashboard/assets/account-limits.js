import {html,$,input,select,check,notice,title,button,empty,size} from './ui.js'
import {request} from './state.js'
import {open,close,ask,notify} from './sheet.js'
import {accountStatus,accountSummary,directions,cycles,label} from './account-limits-portal.js'

const resource='/account-limits'
const GiB=2**30
const rate=html`type="number" min="0" max="1000000" step="1" required`
const seconds=html`type="number" min="1" max="86400" step="1" required`

function view(){
  return html`${title('账户共享额度','汇总同一账户在所有节点的订阅、自助和按量入口。用量与限速均按账户计算。',button('account-limit-refresh','刷新','refresh'))}
    <div class="biz-summary" id="account-limit-overview" aria-live="polite">${label('正在读取共享额度…')}</div>`
}

function record(row){
  return html`<article class="record">
    <div class="between">
      <div class="inline"><strong translate="no">${row.email}</strong>${accountStatus(row)}</div>
      ${button('account-limit-edit','配置策略','settings','small',row.account)}
    </div>
    ${row.enabled&&html`${accountSummary(row)}
      <small>${label('节点确认')} ${row.confirmed||0} / ${row.nodes||0}
        ${row.cap_per_node>0&&html` · ${label('每节点')} ${Number((row.cap_per_node/125000).toFixed(4))} Mbit/s`}
        ${row.dynamic&&row.window_at&&html` · ${label('最近完整窗口')} ${row.window_mbps.toFixed(2)} Mbit/s`}</small>
      ${row.unsupported?.length>0&&notice(html`${label('无法执行策略，请核对以下节点的版本、入口计量及驱动。')} ${row.unsupported.join(', ')}`,'warn')}
      ${row.offline?.length>0&&notice(html`${label('离线节点保留最后收到的策略。')} ${row.offline.join(', ')}`,'warn')}
      ${row.meter_error?.length>0&&notice(html`${label('计量异常的节点')} ${row.meter_error.join(', ')}`,'warn')}`}
  </article>`
}

async function mount(){
  const box=$('#account-limit-overview')
  if(!box)return
  const query=$('[name=account_search]',box)?.value||''
  const pending=box.firstChild
  const rows=await request(resource)
  if(!box.isConnected||pending!==box.firstChild)return
  if(!rows.length){
    box.innerHTML=empty('people','暂无账户','请先在账户管理中创建客户账户。')
    return
  }
  rows.sort((a,b)=>Number(b.enabled)-Number(a.enabled))
  const active=rows.filter(r=>r.enabled)
  box.innerHTML=html`<section class="surface block biz-totals">
    ${[['已启用',active.length+' / '+rows.length],['额度耗尽',active.filter(r=>r.paused).length],
       ['动态限速中',active.filter(r=>r.limited).length],['待节点确认',active.filter(r=>r.pending).length]]
       .map(([k,v])=>html`<div><span data-i18n>${k}</span><strong>${v}</strong></div>`)}
    </section><section class="surface block">
      ${input('查找账户','account_search',query,html`type="search" placeholder="邮箱或账户 ID" autocomplete="off"`)}
      <div id="account-limit-rows"></div>
      ${notice(label('用量按 UTC 周期统计。节点通常每 30 秒上报，离线补报和采样间隔会产生误差。额度耗尽后，各节点收到指令时暂停转发。'))}
    </section>`
  const field=$('[name=account_search]',box)
  const list=$('#account-limit-rows',box)
  const render=()=>{
    const term=field.value.trim().toLowerCase()
    const found=rows.filter(r=>[r.email,r.account].some(v=>v.toLowerCase().includes(term)))
    list.innerHTML=html`${found.slice(0,50).map(record)}
      ${found.length>50&&notice(html`${label('仅显示前 50 个匹配账户。可输入邮箱或账户 ID 缩小范围。')} · ${found.length}`)}
      ${!found.length&&notice(label('没有匹配的账户。'))}`
  }
  field.oninput=render
  render()
}

async function edit(id){
  const row=(await request(resource)).find(r=>r.account===id)
  if(!row)throw new Error('账户已变更，请刷新。')
  const d=row.dynamic||{}
  open({title:html`${label('共享额度')} · <span translate="no">${row.email}</span>`,apply:'核对策略',body:html`
    ${check('启用账户策略','enabled',row.enabled,'关闭后，各节点将在下次成功同步时解除此策略。')}
    <div class="fields">
      ${input('共享额度（GiB）','quota',row.quota_bytes/GiB,html`type="number" min="0" step="any" required`,'填 0 不设流量上限。')}
      ${input('每台入口共享来源 IP 数','max_ips',row.max_ips||0,html`type="number" min="0" max="36864" step="1" required`,'0 不限制，同机同来源跨规则只占一个 IP。')}
      ${input('每台入口共享会话数','max_connections',row.max_connections||0,html`type="number" min="0" max="36864" step="1" required`,'TCP 和 UDP 分别计会话。握手期间也会预占名额。')}
      ${input('计量倍率','multiplier',row.multiplier_milli/1000,html`type="number" min="0.001" max="1000" step="0.001" required`)}
      ${select('计量方向','direction',Object.entries(directions),row.direction)}
      ${select('重置周期（UTC）','cycle',Object.entries(cycles),row.cycle)}
      ${input('每月重置日','reset_day',row.reset_day,html`type="number" min="1" max="31" step="1" required`,'短月取该月最后一天。')}
    </div>
    ${check('启用动态限速','dynamic',!!row.dynamic,'所有节点合计双向实际速率。触发后按入口节点均分，单个节点上的全部线路共用其份额。')}
    <div id="account-rate" class="fields">
      ${input('触发值（Mbit/s）','trigger_mbps',d.trigger_mbps??100,rate)}
      ${input('触发窗口（秒）','trigger_seconds',d.trigger_seconds??60,seconds)}
      ${input('临时上限（Mbit/s）','limit_mbps',d.limit_mbps??50,rate)}
      ${input('解除值（Mbit/s）','release_mbps',d.release_mbps??25,rate)}
      ${input('解除窗口（秒）','release_seconds',d.release_seconds??120,seconds)}
    </div>
    ${notice('所有用户入口需开启计量并使用支持账户策略的节点和非 NAT 驱动。额度按整个当前周期重算，独立于套餐和按量账单。')}
    `,confirm:data=>{
      const quota=Math.round(Number(data.get('quota'))*GiB)
      if(!Number.isSafeInteger(quota)||quota<0)throw new Error('额度须小于 8 PiB。')
      const payload={account:id,version:row.version,enabled:data.has('enabled'),quota_bytes:quota,
        max_ips:Number(data.get('max_ips')),max_connections:Number(data.get('max_connections')),
        multiplier_milli:Math.round(Number(data.get('multiplier'))*1000),direction:data.get('direction'),
        cycle:data.get('cycle'),reset_day:Number(data.get('reset_day')||1)}
      if(data.has('dynamic')){
        const dynamic={}
        for(const k of ['trigger_mbps','trigger_seconds','limit_mbps','release_mbps','release_seconds'])dynamic[k]=Number(data.get(k))
        if(!(dynamic.trigger_mbps>dynamic.limit_mbps&&dynamic.limit_mbps>dynamic.release_mbps))throw new Error('触发值须高于临时上限，临时上限须高于解除值。')
        payload.dynamic=dynamic
      }
      if(payload.enabled&&!quota&&!payload.dynamic&&!payload.max_ips&&!payload.max_connections)throw new Error('请设置共享额度、入口连接限制或动态限速。')
      ask('确认账户策略',html`<strong translate="no">${row.email}</strong>
        ${payload.enabled?html`
          ${(payload.max_ips>0||payload.max_connections>0)&&html`<p>${label('每台入口')} · IP ${payload.max_ips||'∞'} · ${label('会话')} ${payload.max_connections||'∞'}</p>`}
          ${quota>0&&html`<p>${size(quota)} · ${label(directions[payload.direction])} × ${payload.multiplier_milli/1000} · ${label(cycles[payload.cycle])}
            ${payload.cycle==='monthly'&&html` · ${label('每月重置日')} ${payload.reset_day}`}</p>`}
          ${payload.dynamic&&html`<p>${label('双向平均速率')} · ${payload.dynamic.trigger_seconds} s ≥ ${payload.dynamic.trigger_mbps} Mbit/s → ${label('限至')} ${payload.dynamic.limit_mbps} Mbit/s
            · ${payload.dynamic.release_seconds} s ≤ ${payload.dynamic.release_mbps} Mbit/s → ${label('解除限速')}</p>`}
          ${notice('额度按本期已上报的用量计算。达到额度时将暂停当前账户的全部受管入口。','warn')}`
        :notice('关闭账户策略后，原有套餐、线路和按量计费规则继续生效。')}`,'确认保存',async()=>{
          await request(resource,payload)
          close()
          notify('账户策略已保存，等待节点同步')
          await mount()
        },false)
    }})
  const cycle=$('#sheet [name=cycle]'),day=$('#sheet [name=reset_day]')
  const dynamic=$('#sheet [name=dynamic]'),fields=$('#account-rate')
  cycle.onchange=()=>{day.closest('label').hidden=day.disabled=cycle.value!=='monthly'}
  dynamic.onchange=()=>{
    fields.hidden=!dynamic.checked
    for(const field of fields.querySelectorAll('input'))field.disabled=fields.hidden
  }
  cycle.onchange()
  dynamic.onchange()
}
export default {id:'account-limits',label:'账户共享额度',group:'账户与计费',icon:'gauge',view,mount,
  actions:{'account-limit-refresh':mount,'account-limit-edit':edit}}
