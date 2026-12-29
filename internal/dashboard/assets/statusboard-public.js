import {$} from './ui.js'
import {installI18n} from './i18n.js'
import {historyList} from './statusboard-common.js'

installI18n()
const control=$('#sb-refresh'),box=$('#public-items'),state=$('#sb-connection')
async function refresh(){
  if(control.disabled)return
  control.disabled=true
  try {
    const reply=await fetch('/api/v2/public/status',{cache:'no-store',redirect:'error',credentials:'omit',signal:AbortSignal.timeout(12000)})
    if(reply.status===404){
      box.textContent='状态页未开放'
      state.textContent=''
      return
    }
    if(!reply.ok)throw new Error()
    const {items,at}=await reply.json()
    box.innerHTML=historyList(items,at)
    state.textContent='每分钟刷新一次'
  } catch {
    box.textContent='暂时没有最新状态，请稍后重试。'
    state.textContent='无法同步'
  } finally { control.disabled=false }
}
control.onclick=refresh
document.addEventListener('visibilitychange',()=>{if(!document.hidden)refresh()})
window.addEventListener('pageshow',e=>{if(e.persisted)refresh()})
refresh()
setInterval(()=>{if(!document.hidden)refresh()},60000)
