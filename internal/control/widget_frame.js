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
 const bytes=base64=>Uint8Array.from(atob(base64),ch=>ch.charCodeAt(0))
 try{
  const payload=e.data.payload
  const digest=[...new Uint8Array(await crypto.subtle.digest('SHA-256',payload))].map(x=>x.toString(16).padStart(2,'0')).join('')
  if(digest!==document.body.dataset.commitment)throw Error()
  const config=JSON.parse(new TextDecoder('utf-8',{fatal:true}).decode(payload))
  if(config.kind==='crisp'){
   window.CRISP_WEBSITE_ID=config.website
   window.CRISP_RUNTIME_CONFIG={lock_maximized:true,lock_full_view:true}
   window.$crisp=[
    ['config','position:reverse',[config.position==='left']],
    ['config','color:theme',[config.theme]],
    ['on','session:loaded',()=>send('ready')],
    ['do','chat:open']
   ]
   await load('https://client.crisp.chat/l.js')
   return
  }
  if(config.kind!=='live2d'||!config.bundle)throw Error()
  const bundle=config.bundle
  const src=URL.createObjectURL(new Blob([bytes(bundle.runtime)],{type:'application/javascript'}))
  try{await load(src)}finally{URL.revokeObjectURL(src)}
  const assets=new Map(bundle.assets.map(x=>[x.name,x.data]))
  const read=name=>{
   if(!assets.has(name))throw Error('missing local asset')
   return bytes(assets.get(name))
  }
  const canvas=document.createElement('canvas')
  canvas.width=Math.min(1400,Math.max(1,Math.round(innerWidth*devicePixelRatio)))
  canvas.height=Math.min(1800,Math.max(1,Math.round(innerHeight*devicePixelRatio)))
  document.body.append(canvas)
  await window.HopAxisLive2D.mount({canvas,read,model:bundle.model,assets:[...assets.keys()]})
  send('ready')
 }catch{send('error')}
})
