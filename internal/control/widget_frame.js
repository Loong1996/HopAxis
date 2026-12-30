// Executed only in an opaque script-only sandbox, after the parent transfers
// a dedicated status port. There is no account or administrative API here.
'use strict'
addEventListener('message',async function start(e){
 if(parent===window||e.source!==parent||e.origin!==new URL(location.href).origin||e.data?.action!=='hopaxis:activate'||!(e.data.payload instanceof ArrayBuffer)||e.ports.length!==1)return
 removeEventListener('message',start)
 const state=e.ports[0]
 const send=message=>state.postMessage(message)
 const load=source=>new Promise((resolve,reject)=>{
  const script=document.createElement('script')
  script.referrerPolicy='no-referrer'
  script.onload=resolve
  script.onerror=reject
  script.src=source
  document.head.append(script)
 })
 try{
  const payload=e.data.payload
  const digest=[...new Uint8Array(await crypto.subtle.digest('SHA-256',payload))].map(x=>x.toString(16).padStart(2,'0')).join('')
  if(digest!==document.body.dataset.commitment)throw Error()
  const config=JSON.parse(new TextDecoder('utf-8',{fatal:true}).decode(payload))
  if(config.kind==='crisp'){
   const availability=value=>{
    if(typeof value==='boolean')send(value?'available':'away')
   }
   window.CRISP_WEBSITE_ID=config.website
   window.CRISP_RUNTIME_CONFIG={lock_maximized:true,lock_full_view:true}
   window.$crisp=[
    ['config','position:reverse',[config.position==='left']],
    ['config','color:theme',[config.theme]],
    ['on','session:loaded',()=>{
     send('ready')
     try{availability(window.$crisp.is?.('website:available'))}catch{}
    }],
    ['on','website:availability:changed',availability],
    ['on','chat:closed',()=>send('closed')],
    ['do','chat:open']
   ]
   await load('https://client.crisp.chat/l.js')
   return
  }
  if(config.kind!=='live2d'||!config.demo&&!config.bundle)throw Error()
  await startCompanion(config,state,e.data.look,e.data.english)
 }catch{send('error')}
})
