// This bootstrap is included only in the local frame. All pixels, including
// those of the built-in illustrated lamps, are drawn on a transparent canvas.
async function startCompanion(config,port,initial,english){
 const say=(zh,en)=>english?en:zh
 document.documentElement.lang=english?'en':'zh-CN'
 const make=(tag,text='')=>{
  const el=document.createElement(tag)
  el.textContent=text
  return el
 }
 const css=make('style',`
  :root{color-scheme:light dark;font:14px/1.4 system-ui,sans-serif}
  body{display:flex;flex-direction:column;gap:8px;color:CanvasText;overflow:auto}
  main{display:grid;place-items:center;min-height:128px;flex:1;border-radius:14px;
   background:radial-gradient(ellipse at 50% 55%,#96ddd945,transparent 74%),#7494c412;overflow:hidden}
  canvas{width:100%;height:100%;object-fit:contain;cursor:pointer;min-height:0;touch-action:manipulation}
  main{grid-template-rows:minmax(0,1fr);grid-template-columns:minmax(0,1fr)}
  div{display:flex;gap:6px;align-items:center;flex-wrap:wrap}
  label{display:grid;gap:3px;min-width:0;flex:1}
  select,button{color:inherit;background:Canvas;border:1px solid #8887;border-radius:9px;
   min-height:36px;min-width:0;max-width:100%;font:inherit;padding:4px 7px}
  button{cursor:pointer}button[aria-pressed=true]{background:#145b66;color:white}
  input{min-width:0;width:100%;accent-color:#00756d}
  small{overflow-wrap:anywhere}output{font-size:13px}output:empty{display:none}
 `)
 document.head.append(css)
 const art=make('main'),canvas=make('canvas')
 const W=canvas.width=640,H=canvas.height=800
 const ctx=canvas.getContext('2d')
 if(!ctx)throw Error()
 canvas.tabIndex=0
 canvas.setAttribute('aria-label',say('点击或按空格互动','Tap or press space to interact'))
 art.append(canvas)
 const chooser=make('div'),tools=make('div'),hint=make('small'),status=make('output')
 const field=(row,name,el)=>{
  const label=make('label',name)
  label.append(el)
  row.append(label)
  return el
 }
 const character=field(chooser,say('角色','Model'),make('select'))
 const costume=field(chooser,say('服装','Outfit'),make('select'))
 const zoom=field(tools,say('大小','Scale'),make('input'))
 zoom.type='range'
 zoom.min=50
 zoom.max=130
 zoom.value=100
 const button=(row,title,action)=>{
  const el=make('button',title)
  el.onclick=action
  row.append(el)
  return el
 }
 let paused=false,mirrored=false
 const pause=button(tools,say('暂停','Pause'),()=>{
  paused=!paused
  pause.textContent=paused?say('继续','Resume'):say('暂停','Pause')
  pause.setAttribute('aria-pressed',String(paused))
 })
 const mirror=button(tools,say('镜像','Mirror'),()=>{
  mirrored=!mirrored
  mirror.setAttribute('aria-pressed',String(mirrored))
  paint(0)
 })
 button(tools,say('互动','Play'),()=>tap())
 const rescue=make('div')
 const retry=button(rescue,say('重试','Retry'),()=>switchLook(current))
 const example=button(rescue,say('试用原创示例','Try original demo'),()=>choose(true,0))
 retry.hidden=example.hidden=true
 document.body.append(chooser,art,tools,status,rescue,hint)
 const demos=[]
 for(const [index,name] of [say('芽灯','Sprout'),say('星灯','Nova')].entries()){
  for(const [style,label] of [say('晴空围巾','Sky scarf'),say('莓果斗篷','Berry cape'),say('松林背带','Pine overalls')].entries()){
   demos.push({character:name,costume:label,style,index})
  }
 }
 let looks,current,actor,raf=0,generation=0,timeout=0,last=0,time=0,burst=0,x=0,y=0
 const bytes=data=>Uint8Array.from(atob(data),c=>c.charCodeAt(0))
 let sdk
 async function runtime(){
  // A hash source in this frame's CSP permits exactly the operator's preset.
  // No script URLs, custom adapters, or executable bytes from model files.
  const script=make('script',new TextDecoder('utf-8',{fatal:true}).decode(bytes(config.runtime)))
  document.head.append(script)
  script.remove()
  if(!window.HopAxisLive2D?.mount)throw Error()
 }
 async function adapter(look){
  if(look.style!==undefined)return {draw:()=>drawLamp(ctx,look.index,look.style,time,x,y,burst)}
  const files=new Map(look.assets.map(file=>[file.name,file.data]))
  const read=name=>{
   if(!files.has(name))throw Error()
   return bytes(files.get(name))
  }
  if(look.model.endsWith('.png')){
   const img=new Image()
   const url=URL.createObjectURL(new Blob([read(look.model)],{type:'image/png'}))
   try{img.src=url;await img.decode()}finally{URL.revokeObjectURL(url)}
   const scale=.9*Math.min(W/img.naturalWidth,H/img.naturalHeight)
   const w=img.naturalWidth*scale,h=img.naturalHeight*scale
   return {draw(){
    ctx.rotate(x*.035)
    ctx.drawImage(img,-w/2,-h/2+y*10,w,h)
   }}
  }
  await (sdk??=runtime())
  const view=make('canvas')
  view.width=W
  view.height=H
  const instance=await window.HopAxisLive2D.mount({canvas:view,model:look.model,assets:[...files.keys()],read})
  if(!instance?.draw||!instance.dispose)throw Error()
  return {draw(ms,click){
   instance.draw(ms,(x+1)*W/2,(y+1)*H/2,click)
   ctx.drawImage(view,-W/2,-H/2)
  },dispose:instance.dispose}
 }
 function stop(){
  generation++
  clearTimeout(timeout)
  cancelAnimationFrame(raf)
  try{actor?.dispose?.()}catch{}
  actor=null
  ctx.clearRect(0,0,W,H)
 }
 function failure(){
  stop()
  status.textContent=say('无法绘制所选素材。请切换服装或重试。','Cannot render this asset. Switch outfits or retry.')
  retry.hidden=false
  example.hidden=looks===demos
  port.postMessage('fallback')
 }
 function paint(ms,click=false){
  if(!actor)return
  ctx.save()
  try{
   time+=ms
   burst=Math.max(0,burst-ms)
   ctx.clearRect(0,0,W,H)
   ctx.translate(W/2,H/2+7*Math.sin(time/540)-35*Math.sin(burst*Math.PI/600))
   const scale=Number(zoom.value)/100
   ctx.scale(mirrored?-scale:scale,scale)
   actor.draw(ms,click)
  }catch{
   ctx.restore()
   failure()
   return
  }
  ctx.restore()
 }
 function tick(at){
  if(!actor)return
  if(!paused&&at-last>=1000/30){
   paint(Math.min(66,at-last))
   last=at
  }
  if(actor)raf=requestAnimationFrame(tick)
 }
 function tap(){
  burst=600
  paint(16,true)
 }
 zoom.oninput=()=>paint(0)
 canvas.onpointermove=e=>{
  const rect=canvas.getBoundingClientRect()
  x=(2*(e.clientX-rect.left)/rect.width-1)*(mirrored?-1:1)
  y=2*(e.clientY-rect.top)/rect.height-1
 }
 canvas.onpointerleave=()=>{x=y=0}
 canvas.onclick=tap
 canvas.onkeydown=e=>{if(e.key===' '||e.key==='Enter'){e.preventDefault();tap()}}
 async function switchLook(look){
  stop()
  const ticket=generation
  current=look
  x=y=burst=0
  status.textContent=say('素材加载中…','Loading…')
  retry.hidden=example.hidden=true
  hint.textContent=looks===demos?say('本站原创示例 · 无 Cubism 模型','Original demo · no Cubism model'):
   (look.model.endsWith('.png')?say('本地 PNG 立绘','Local PNG portrait'):'Cubism 4')+' · '+config.bundle.license
  port.postMessage('switching')
  timeout=setTimeout(()=>{if(ticket===generation)failure()},12000)
  try{
   const next=await adapter(look)
   if(ticket!==generation){next.dispose?.();return}
   clearTimeout(timeout)
   actor=next
   paint(0)
   if(!actor)return
   last=performance.now()
   raf=requestAnimationFrame(tick)
   status.textContent=''
   port.postMessage('ready')
  }catch{if(ticket===generation)failure()}
 }
 function outfits(look){
  costume.replaceChildren(...looks.filter(v=>v.character===look.character).map(v=>new Option(v.costume,v.costume)))
  costume.value=look.costume
  costume.disabled=costume.length<2
  switchLook(look)
 }
 function choose(demo,index){
  looks=demo?demos:config.bundle.looks
  character.replaceChildren(...[...new Set(looks.map(v=>v.character))].map(name=>new Option(name,name)))
  character.disabled=character.length<2
  const look=looks[index]||looks[0]
  character.value=look.character
  outfits(look)
 }
 character.onchange=()=>outfits(looks.find(v=>v.character===character.value))
 costume.onchange=()=>switchLook(looks.find(v=>v.character===character.value&&v.costume===costume.value))
 port.onmessage=e=>{
  if(e.data!=='photo')return
  try{
   if(!actor)throw Error()
   const buffer=ctx.getImageData(0,0,W,H).data.buffer
   port.postMessage(buffer,[buffer])
  }catch{port.postMessage('photo-error')}
 }
 addEventListener('pagehide',stop,{once:true})
 choose(config.demo,initial)
}

// Original little lanterns. Parts rotate about the body and eyes track the
// cursor. The backdrop and controls remain outside the captured bitmap.
function drawLamp(c,star,style,time,x,y,burst){
 const ink='#193952',cream='#fff7da',gold='#ffbd50',mint='#56ceae'
 const cloth=['#4985d3','#d85571','#158775'][style]
 const ellipse=(a,b,w,h,color,rotate=0,stroke=7)=>{
  c.beginPath()
  c.ellipse(a,b,w,h,rotate,0,Math.PI*2)
  fill(color,stroke)
 }
 function fill(color,stroke){
  c.fillStyle=color
  c.fill()
  if(stroke){c.strokeStyle=ink;c.lineWidth=stroke;c.stroke()}
 }
 const shape=(d,color,stroke=7)=>{
  const path=new Path2D(d)
  c.fillStyle=color;c.fill(path)
  if(stroke){c.strokeStyle=ink;c.lineWidth=stroke;c.stroke(path)}
 }
 const sparkle=(a,b,r)=>{
  c.save()
  c.translate(a,b);c.scale(r,r)
  shape('M0 -1 Q.14 -.14 1 0 Q.14 .14 0 1 Q-.14 .14 -1 0 Q-.14 -.14 0 -1',gold,0)
  c.restore()
 }
 c.lineJoin='round'
 sparkle(-226,-185,19+7*Math.sin(time/230))
 sparkle(232,12,30-7*Math.sin(time/230))
 const wave=Math.sin(time/340)
 c.rotate(wave*.03+x*.045)
 for(const side of [-1,1]){
  ellipse(side*65,245,42,24,ink,side*.2)
  c.save()
  c.translate(side*125,112)
  c.rotate(side*(-.48+.12*wave-(side===1?1.8*burst/600:0)))
  ellipse(0,34,28,60,cream)
  c.restore()
 }
 ellipse(0,131,126,116,cream)
 if(style===0){
  shape('M45 96 Q80 138 172 150 L138 195 Q80 192 30 102Z',cloth)
  ellipse(0,90,139,32,cloth)
  ellipse(0,161,11,11,gold,0,4)
 }else if(style===1){
  shape('M-103 62 L-148 193 Q-78 232 0 146 Q69 230 148 193 L103 62Z',cloth)
  ellipse(0,122,20,20,gold)
 }else{
  shape('M-92 82 H-60 V147 H60 V82 H92 V143 H120 Q119 248 0 250 Q-119 248 -120 143 H-92Z',cloth)
  shape('M-39 176 H39 V201 Q0 239 -39 201Z',mint,5)
 }
 c.translate(8*x,6*y)
 if(star){
  shape('M-138 -83 L-186 -246 Q-98 -231 -45 -174 L62 -181 Q117 -243 187 -246 L143 -63Z',gold)
  ellipse(0,-199,122,36,'#ffd67c',.13)
 }else{
  shape('M-13 -188 Q-5 -293 55 -295 Q13 -253 10 -182Z',mint)
  ellipse(-52,-265,77,33,mint,.55)
  ellipse(59,-278,73,36,'#9cde78',-.5)
 }
 ellipse(0,-53,191,155,star?'#91bdff':mint)
 ellipse(0,-36,160,115,cream)
 const blink=burst>260||time%3200<110
 for(const side of [-1,1]){
  ellipse(side*102,4,24,13,'#ffac92',0,0)
  ellipse(side*65+12*x,-39+12*y,16,blink?4:26,ink,0,0)
  if(!blink)ellipse(side*65+12*x+4,-48+12*y,5,7,'white',0,0)
 }
 shape('M-20 -2 Q0 26 20 -2 Q0 5 -20 -2Z','#ee785a',5)
 if(star)sparkle(0,-143,29)
 if(burst)for(let i=0;i<5;i++){
  const a=i*1.26+time*.002
  sparkle(Math.cos(a)*240,Math.sin(a)*260,burst/17)
 }
}
