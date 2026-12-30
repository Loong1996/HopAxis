import {html,$} from './ui.js'
import {request} from './state.js'

const box=$('#bot-signin'),result=$('#result')
const launch=new URLSearchParams(location.hash.slice(1)).get('tgWebAppData')
history.replaceState(null,'',location.pathname)
const call=payload=>request('/bots/signin',payload)
let session,widget,timer
const error=e=>{result.textContent=e.message||'登录失败，请重试。'}
function finish(data){
 if(!/^[A-Z2-7]{40,128}$/.test(data.token))throw new Error('未收到有效登录凭据。')
 clearTimeout(timer)
 location.replace('/portal#one-time='+data.token)
}
async function telegram(action,data){
 const id=action==='widget'?new URLSearchParams(data).get('id'):JSON.parse(new URLSearchParams(data).get('user')||'{}').id
 if(!id||!confirm('请核对本人 Telegram 用户 ID '+String(id)+'。只确认本人通过机器人打开的登录。'))return
 finish(await call({action,channel:'telegram',data}))
}
function startWidget(id){
 // Keep vendor code out of the portal origin. Authenticate the source window
 // as well as the message origin, then verify Telegram's signature server-side.
 const params=new URLSearchParams({bot_id:id,origin:location.origin,embed:'1'})
 widget=window.open('https://oauth.telegram.org/auth?'+params,'_blank','width=550,height=520')
 result.textContent=widget?'请在 Telegram 窗口中确认本人登录。':'请允许打开 Telegram 授权窗口。'
}
window.addEventListener('message',event=>{
 if(!widget||event.origin!=='https://oauth.telegram.org'||event.source!==widget)return
 try{
  const payload=typeof event.data==='string'?JSON.parse(event.data):event.data
  const user=payload?.event==='auth_result'?payload.result:payload?.event==='auth_user'?payload.auth_data:null
  if(!user?.hash)return
  widget=null
  telegram('widget',new URLSearchParams(user).toString()).catch(error)
 }catch(e){error(e)}
})
async function mobile(channel){
 clearTimeout(timer)
 const challenge=await call({action:'start',channel})
 session={action:'poll',channel,code:challenge.code,browser:challenge.browser}
 const current=session
 box.innerHTML=html`<h2>${channel==='telegram'?'Telegram':'Discord'} 手机登录</h2>
 <p>在本人已绑定的机器人私聊中发送下方命令并确认。Discord 先选择 /hx，余下内容填入 command。</p>
 <textarea readonly rows="2" aria-label="配对命令">/hx mobile ${challenge.code}</textarea>
 <label hidden id="pin-field" class="field">输入私聊回填码<input id="pin" maxlength="10" autocomplete="off" autocapitalize="characters"></label>
 <button hidden id="finish" class="btn primary">继续登录</button>`
 result.textContent='等待本人私聊确认，3 分钟内有效…'
 async function poll(){
  if(current!==session)return
  const status=await call(current)
  if(!status.ready){timer=setTimeout(()=>poll().catch(error),4000);return}
  result.textContent='私聊已确认，回填码只可尝试一次。'
  $('#pin-field').hidden=$('#finish').hidden=false
  $('#finish').onclick=()=>call({...current,pin:$('#pin').value.trim().toUpperCase()}).then(finish).catch(error)
  $('#pin').focus()
 }
 await poll()
}
async function load(){
 const state=await call({action:'status'})
 box.innerHTML=html`<div class="actions">
 ${state.telegram&&launch&&html`<button class="btn primary" id="mini">通过当前 Telegram 小程序登录</button>`}
 ${state.telegram&&html`<button class="btn" id="widget">Telegram 网页授权</button><button class="btn" id="telegram">Telegram 手机登录</button>`}
 ${state.discord&&html`<button class="btn" id="discord">Discord 手机登录</button>`}</div>`
 result.textContent=state.telegram||state.discord?'登录仍须完成门户启用的验证。':'此站当前未开放私聊登录。'
 if($('#mini'))$('#mini').onclick=()=>telegram('webapp',launch).catch(error)
 if($('#widget'))$('#widget').onclick=()=>startWidget(state.telegram)
 for(const name of ['telegram','discord'])if($('#'+name))$('#'+name).onclick=()=>mobile(name).catch(error)
}
load().catch(error)
