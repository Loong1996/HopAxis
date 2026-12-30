// Public and customer pages only. No account state, routing data, storage or
// URL components are passed to the isolated renderer.
let installed
const words=(zh,en)=>document.documentElement.lang?.startsWith('en')?en:zh
const element=(tag,kind,text)=>{
 const el=document.createElement(tag)
 if(kind)el.className=kind
 if(text)el.textContent=text
 return el
}

export function installWidgets(surface=location.pathname==='/portal'?'portal':'public'){
 if(surface!=='public'&&surface!=='portal')return
 installed?.()
 let stopped=false,revision=0,active=null,refreshTimer,loadTimer,port,content
 const credentials=surface==='portal'?'same-origin':'omit'
 const small=matchMedia('(max-width: 700px)')
 const reduce=matchMedia('(prefers-reduced-motion: reduce)')
 const parent=element('aside','hx-widgets')
 parent.setAttribute('aria-label',words('可选组件','Optional widgets'))
 const modal=element('dialog','hx-widget-dialog')
 modal.setAttribute('aria-label',words('可选组件','Optional widgets'))
 function close(){
  clearTimeout(refreshTimer)
  clearTimeout(loadTimer)
  content?.abort()
  content=null
  port?.close()
  port=active=null
  modal.replaceChildren()
  if(modal.open)modal.close()
 }
 function stop(){
  close()
  stopped=true
  parent.remove()
  modal.remove()
  small.removeEventListener('change',refresh)
  reduce.removeEventListener('change',refresh)
  document.removeEventListener('visibilitychange',visibility)
  window.removeEventListener('pagehide',close)
  window.removeEventListener('hashchange',close)
  window.removeEventListener('storage',close)
 }
 function visibility(){if(document.hidden)close();else refresh()}
 const button=(label,cls,action)=>{
  const control=element('button',cls,label)
  control.type='button'
  control.onclick=action
  return control
 }
 const label=k=>k==='crisp'?words('在线客服','Live support'):words('看板组件','Live2D companion')
 function render(items){
  parent.replaceChildren()
  for(const side of ['left','right']){
   const dock=element('div','hx-widget-dock hx-'+side)
   for(const x of items){
    if(x.position!==side||!['crisp','live2d'].includes(x.kind))continue
    if(x.kind==='live2d'&&(reduce.matches||navigator.connection?.saveData||small.matches&&x.mobile==='hide'))continue
    const launcher=button(label(x.kind),'hx-widget-action',()=>confirm(x))
    launcher.dataset.widget=x.kind
    launcher.dataset.color=x.theme
    dock.append(launcher)
   }
   if(dock.childElementCount)parent.append(dock)
  }
 }
 async function settings(){
  const signal=AbortSignal.timeout(6000)
  const res=await fetch('/api/v2/public/widgets?surface='+surface,{method:'GET',referrerPolicy:'no-referrer',credentials,cache:'no-store',redirect:'error',signal})
  if(!res.ok)throw Error('unavailable')
  const data=await res.json()
  return Array.isArray(data)?data:[]
 }
 async function refresh(){
  close()
  const current=++revision
  let list=[]
  try{list=await settings()}catch{}
  if(!stopped&&current===revision)render(list)
 }
 function confirm(x){
  close()
  const header=element('header')
  header.append(element('strong',null,label(x.kind)),button(words('关闭','Close'),'hx-widget-close',close))
  const text=x.kind==='crisp'?
   words('点击同意后将联系 Crisp。对方会看到你的 IP、浏览器信息和你主动发送的内容。请勿提供密码、令牌、账单或业务目标。','With your consent the chat will contact Crisp, which receives your IP, browser information and anything you type. Do not send credentials, billing data or service details.'):
   words('点击同意后将从本站加载已授权的 Live2D 模型和运行时。组件在隔离窗口中运行，可能占用流量和图形资源。','With your consent this site will load a licensed Live2D runtime and model in an isolated frame. This uses bandwidth and graphics resources.')
  const body=element('div','hx-widget-body')
  const proceed=button(words('同意并加载','Agree and load'),'hx-widget-action',()=>activate(x,body))
  proceed.dataset.widgetLoad=x.kind
  body.append(element('p',null,text),proceed)
  modal.dataset.side=x.position
  modal.append(header,body)
  modal.showModal()
 }
 async function activate(x,body){
  if(active||stopped||!modal.open)return
  active=x
  const valid=()=>!stopped&&modal.open&&body.isConnected&&active===x
  const status=element('p','hx-widget-status',words('连接中…','Connecting…'))
  status.setAttribute('role','status')
  body.replaceChildren(status)
  function failed(){
   if(!valid())return
   clearTimeout(loadTimer)
   clearTimeout(refreshTimer)
   content?.abort()
   content=null
   port?.close()
   active=port=null
   status.textContent=words('连接失败或组件已停用。请稍后重试。','Connection failed or widget disabled. Please try again later.')
   status.hidden=false
   body.replaceChildren(status,button(words('重试','Retry'),'hx-widget-action',()=>activate(x,body)))
  }
  async function verify(){
   try{
    const list=await settings()
    if(!valid())return false
    if(!list.some(f=>f.kind===x.kind&&f.revision===x.revision)){
     render(list)
     failed()
     return false
    }
    refreshTimer=setTimeout(verify,10000)
    return true
   }catch{failed();return false}
  }
  if(!await verify()||!valid())return
  const query='?surface='+surface+'&kind='+x.kind+'&v='+encodeURIComponent(x.revision)
  const request=new AbortController()
  content=request
  let payload
  loadTimer=setTimeout(failed,x.kind==='crisp'?12500:20000)
  try{
   const res=await fetch('/api/v2/public/widgets/content'+query,{
    credentials,referrerPolicy:'no-referrer',redirect:'error',cache:'no-store',signal:request.signal})
   if(!res.ok||res.headers.get('Content-Type')!=='application/octet-stream')throw Error()
   payload=await res.arrayBuffer()
  }catch{failed();return}
  if(!valid())return
  content=null
  const frame=element('iframe')
  frame.title=label(x.kind)
  frame.setAttribute('sandbox','allow-scripts')
  frame.setAttribute('credentialless','')
  frame.referrerPolicy='no-referrer'
  frame.setAttribute('allow',"camera 'none'; microphone 'none'; geolocation 'none'; payment 'none'; fullscreen 'none'")
  frame.onload=()=>{
   if(!valid())return
   const channel=new MessageChannel()
   port?.close()
   port=channel.port1
   port.onmessage=e=>{
    if(!valid()||port!==channel.port1)return
    if(e.data==='error'){failed();return}
    if(e.data==='ready'){
     clearTimeout(loadTimer)
     status.hidden=true
    }
   }
   // The destination is an opaque, script-only sandbox. The transferred
   // port only accepts fixed status strings and carries no user values.
   frame.onload=null
   frame.contentWindow.postMessage({action:'hopaxis:activate',payload},'*',[payload,channel.port2])
  }
  frame.onerror=failed
  frame.src='/components/frame'+query
  body.append(frame)
 }
 modal.addEventListener('cancel',e=>{e.preventDefault();close()})
 small.addEventListener('change',refresh)
 reduce.addEventListener('change',refresh)
 window.addEventListener('pagehide',close)
 window.addEventListener('hashchange',close)
 window.addEventListener('storage',close)
 document.addEventListener('visibilitychange',visibility)
 document.body.append(parent,modal)
 installed=stop
 refresh()
 return stop
}
