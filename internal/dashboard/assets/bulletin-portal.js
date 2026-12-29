import {html,$,button,notice,status,stamp} from './ui.js'
import {request} from './state.js'
import {empty} from './commerce-view.js'

const sessions=new WeakMap()
const path='/portal/bulletins'
const visible=data=>data.apps?.bulletins===true
const badge=data=>data.bulletins?.unread
function banner(data){
 const urgent=data.bulletins?.urgent
 if(!visible(data)||!urgent)return ''
 return html`<div role="alert">${notice(html`<strong>重要公告</strong> · <span translate="no">${urgent}</span> ${button('tab','查看公告','next','small','bulletins')}`,'warn')}</div>`
}
function view(data){
 return html`<div id="bulletin-inbox" data-account="${data.accounts[0].id}" aria-live="polite">正在读取公告…</div>`
}
async function mount(data,refresh){
 const box=$('#bulletin-inbox')
 if(!box||box.dataset.account!==data.accounts[0].id)return
 const account=box.dataset.account
 let state
 try{state=await request(path+'?account='+encodeURIComponent(account))}
 catch(error){
  if(!box.isConnected)return
  box.textContent=error.message
  throw error
 }
 if(!box.isConnected)return
 if(state.account!==account)throw Object.assign(new Error('登录状态已变更，请重新登录。'),{status:401})
 sessions.set(box,{state,refresh})
 box.innerHTML=html`<div class="between">
   <h3>客户公告 · ${state.unread} 条未读</h3>
   ${state.unread>0&&button('bulletin-all','全部已读','done','small')}
  </div>
  ${!state.items.length&&empty('暂无有效公告。')}
  <div class="biz-thread">${state.items.map(item=>html`<article>
   <div class="between"><div class="inline">${item.important&&status('重要','warn')}${status(item.read?'已读':'未读',item.read?'muted':'ok')}<strong translate="no">${item.title}</strong></div>
   ${!item.read&&button('bulletin-read','标为已读','done','small',item.id)}</div>
   <small>${stamp(item.publish_at*1000)}${item.expires_at>0&&html` · ${stamp(item.expires_at*1000)} 到期`}</small>
   <p translate="no">${item.body}</p>
  </article>`)}</div>`
}
async function read(id,btn){
 const box=btn.closest('#bulletin-inbox')
 const session=sessions.get(box)
 if(!box?.isConnected||!session)return
 const {account,version}=session.state
 await request(path,{action:id?'read':'read_all',id,account,version})
 if(box.isConnected)await session.refresh()
}
export default {id:'bulletins',label:'客户公告',badge,visible,banner,view,mount,
 actions:{'bulletin-read':read,'bulletin-all':read}}
