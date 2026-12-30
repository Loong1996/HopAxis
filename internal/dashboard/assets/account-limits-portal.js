import {html,$,notice,status,size,button} from './ui.js'
import {request} from './state.js'

export const directions={total:'上传与下载合计',upload:'仅上传',download:'仅下载',max:'取较大方向'}
export const cycles={monthly:'每月',weekly:'每周一',daily:'每天'}
export const label=text=>html`<span data-i18n>${text}</span>`

export function accountStatus(row) {
  if(!row.enabled)return status('未启用','muted')
  if(row.paused)return status('额度已耗尽','bad')
  if(row.limited)return status('动态限速中','warn')
  if(row.pending)return status('待节点确认','warn')
  if(!row.entries)return status('暂无入口','muted')
  if(row.gap||row.missing)return status('计量不完整','warn')
  return status('生效中','ok')
}

export function accountSummary(row) {
  const d=row.dynamic
  return html`
    <p>${row.quota_bytes ? html`<strong>${label('剩余额度')} ${size(row.remaining)}</strong> · ${label('已用')} ${size(row.used)} / ${size(row.quota_bytes)}` : label(row.dynamic?'仅动态限速':'入口会话限制')}
      · ${label('入口数')} ${row.entries}</p>
    <small>${label('上传')} ${size(row.rx)} · ${label('下载')} ${size(row.tx)}
      ${row.quota_bytes>0&&html` · ${label(directions[row.direction])} × ${row.multiplier_milli/1000}`}</small>
    <small>${label('本期开始')} ${row.start} · ${label('下次重置')} ${row.reset} 00:00 UTC</small>
    ${(row.max_ips||row.max_connections)?html`<p>${label('每台入口')} · IP ${row.max_ips||'∞'} · ${label('会话')} ${row.max_connections||'∞'}</p>
      ${(row.sessions||[]).map((sample,i)=>html`<small><span translate="no">${sample.node||'#'+(i+1)}</span> · IP ${sample.ips} · ${label('会话')} ${sample.connections} · ${label('双向活跃')} ${sample.confirmed}</small>`)}`:''}
    ${d&&html`<p>${label('双向平均速率')} · ${d.trigger_seconds} s ≥ ${d.trigger_mbps} Mbit/s → ${label('限至')} ${d.limit_mbps} Mbit/s
      · ${d.release_seconds} s ≤ ${d.release_mbps} Mbit/s → ${label('解除限速')}</p>`}
    ${row.paused&&notice(label('共享额度用尽，节点收到指令后将暂停该账户的全部受管入口。'),'warn')}
    ${row.pending&&notice(label('部分入口尚未确认当前策略，实际转发状态可能有延迟。'),'warn')}
    ${(row.gap||row.missing>0)&&notice(html`${row.missing>0&&html`${label('本期未上报入口数')} ${row.missing} · `}${label('用量可能不完整，仅统计已上报的字节。')}`,'warn')}`
}

function view(data) {
  return html`<div id="account-limits-portal" data-account="${data.accounts[0].id}" aria-live="polite">${label('正在读取共享额度…')}</div>`
}
async function mount() {
  const box=$('#account-limits-portal')
  if(!box)return
  const row=await request('/portal/account-limits')
  if(!box.isConnected)return
  if(!row.account||row.account!==box.dataset.account)throw Object.assign(new Error('账户已变更，请重新登录。'),{status:401})
  box.innerHTML=html`<div class="between"><h3 data-i18n>账户共享额度</h3>${button('account-limits-reload','刷新','refresh','small')}</div>
    ${row.enabled?html`<article class="record">${accountStatus(row)}${accountSummary(row)}</article>
      ${notice(label('订阅、自助和按量线路共享此额度。节点定期上报，离线时保留最后收到的策略。套餐原有额度和按量计费继续生效。'))}`
    :notice(label('此账户尚未启用共享额度。套餐和线路的原有规则继续生效。'))}`
}
export default {id:'account-limits',label:'共享额度',view,mount,actions:{'account-limits-reload':mount}}
