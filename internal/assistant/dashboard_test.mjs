// Exercise the real dashboard module and navigation policy without a browser or network.
import test from 'node:test'
import assert from 'node:assert/strict'
import { setImmediate as tick } from 'node:timers/promises'

test('assistant keeps text and comparisons in memory and enforces page permissions',async t=>{
  const handlers={}
  const element=()=>({isConnected:true,addEventListener(){},removeAttribute(){},setAttribute(){},focus(){},scrollIntoView(){throw Error(this.textContent)}})
  const form={...element(),elements:{question:{}},reset(){}}
  const box=element()
  const sheet={...element(),querySelector:()=>element(),addEventListener(name,handler){handlers[name]=handler},showModal(){this.open=true},close(){this.open=false},replaceChildren(){}}
  const dom={'#sheet':sheet,'#assistant-form':form,'#assistant-turns':box,'#toast':{classList:{remove(){}}}}
  globalThis.document={querySelector:id=>dom[id]||element(),querySelectorAll:()=>[],addEventListener(){},body:{classList:{toggle(){}}}}
  globalThis.window={addEventListener(){}}
  globalThis.matchMedia=()=>({matches:false,addEventListener(){}})
  globalThis.ResizeObserver=class{}
  globalThis.MutationObserver=class{observe(){}}
  globalThis.HTMLElement=class{}
  globalThis.customElements={get(){},define(){}}
  Object.defineProperty(globalThis,'localStorage',{value:{getItem:()=>null}})
  const calls=[]
  let period='today',day='2026-12-28',rx='9007199254740993',incomplete=false
  globalThis.fetch=async(path,options)=>{
    if(path==='/api/v2/assistant/config') return Response.json({keywords:[['流量'],['今天'],['再查'],['健康']],enabled:true,host:'localhost',binding:'test',
      mcp_tools:['hopaxis_nodes'],mcp_catalog:{hopaxis_nodes:'节点统计',hopaxis_health:'健康定位'}})
    assert.equal(path,'/api/v2/assistant/chat')
    calls.push(JSON.parse(options.body))
    if(calls.at(-1).question==='健康') return Response.json({topic:'health',context:{topic:'health'},summary:'线路检查',
      report:{at:day,revision:3,health:{active_services:1,affected_services:1,without_listeners:0,listener_nodes:1,at_risk_nodes:1}},
      locations:{nodes:[0],services:[0]},checks:[{page:'activity',text:'检查心跳'}],analysis:'AI_PRIVATE'})
    return Response.json({topic:'traffic',context:{topic:'traffic',period},report:{at:day,revision:1,entry_traffic:{rows:1,from_utc:day,through_utc:day,incomplete}},
      bytes:{rx,tx:'99'},checks:[],analysis:'<img src=x>'})
  }
  await import('../dashboard/assets/navigation.js')
  const {default:assistant}=await import('../dashboard/assets/assistant.js')
  const {ui}=await import('../dashboard/assets/state.js')
  await assistant.mount()
  const run=assistant.actions['assistant-example']
  const latest=()=>String(box.innerHTML).split('</article>')[0]
  await run('今天的流量 secret https://example.invalid')
  assert.deepEqual(calls[0],{question:'流量 今天',analyze:false})
  assert.doesNotMatch(latest(),/<img/)
  period='month'
  await run('再查')
  assert.match(latest(),/首次查询/)
  assert.equal(calls[1].context.period,'today')
  period='today'
  rx='9007199254740994'
  await run('再查')
  assert.match(latest(),/9007199254740993 → 9007199254740994（\+1）/)
  let download
  document.createElement=tag=>{
    assert.equal(tag,'a')
    return {click(){download=this}}
  }
  const exportText=async()=>{
    const before=calls.length
    assistant.actions['assistant-export']('0')
    assert.equal(calls.length,before)
    assert.match(download.download,/\.txt$/)
    return (await import('node:buffer')).resolveObjectURL(download.href).text()
  }
  const traffic=await exportText()
  assert.match(traffic,/9007199254740993 → 9007199254740994（\+1）/)
  assert.doesNotMatch(traffic,/img|secret/)
  day='2026-12-29'
  await run('再查')
  assert.match(latest(),/首次查询/)
  incomplete=true
  await run('再查')
  assert.match(latest(),/未比较字节数/)
  let destination
  ui.navigate=id=>destination=id
  const jump=assistant.actions['assistant-jump']
  jump('traffic/today')
  assert.deepEqual([destination,ui.traffic,ui.period],['traffic','entry','today'])
  destination=null
  ui.state={staff:{permissions:[]}}
  jump('traffic/today')
  assert.equal(destination,null)
  await run('再查')
  assert.doesNotMatch(latest(),/assistant-jump/)
  ui.state={}
  assistant.actions['assistant-clear']()
  await run('再查')
  assert.equal(calls.at(-1).context,undefined)
  const count=calls.length
  form.elements.question.value='流量 SECRET'
  form.onsubmit({preventDefault(){},submitter:{id:'assistant-analyze'}})
  await tick()
  assert.equal(sheet.open,true)
  assert.equal(calls.length,count)
  assert.doesNotMatch(String(sheet.innerHTML),/SECRET/)
  await handlers.submit({preventDefault(){}})
  await tick()
  assert.equal(calls.length,count+1)
  assert.equal(calls.at(-1).binding,'test')
  assert.equal(calls.at(-1).analyze,true)
  await run('再查')
  assert.equal(calls.at(-1).analyze,false)
  ui.state={revision:3,catalog:{nodes:[{name:'<PRIVATE_NODE>'}],services:[{name:'PRIVATE_SERVICE'}]}}
  await run('健康 SECRET')
  assert.match(latest(),/&lt;PRIVATE_NODE&gt;/)
  assert.match(latest(),/PRIVATE_SERVICE/)
  const health=await exportText()
  assert.match(health,/检查心跳/)
  assert.doesNotMatch(health,/PRIVATE|SECRET|locations/)
  ui.state.revision++
  await run('健康')
  assert.match(latest(),/目录版本已变化/)
  assert.doesNotMatch(latest(),/PRIVATE_NODE|PRIVATE_SERVICE/)
  await assistant.actions['assistant-settings']()
  assert.match(String(sheet.innerHTML),/name="hopaxis_nodes" checked/)
  assert.match(String(sheet.innerHTML),/name="hopaxis_health"/)
  assert.doesNotMatch(String(sheet.innerHTML),/name="hopaxis_health" checked/)

  await t.test('plans use separate local input, escape data and require a fresh ticket after resume',async t=>{
    const requests=[]
    const item={id:'draft',action:'stop',service_id:'s1',name:'<script>bad()</script>',before:'已启用',after:'停用',revision:4,status:'draft'}
    const plan={...item,allow:['127.0.0.1'],targets:['test.invalid:443'],changes:['<img>'],entries:['a · 8080'],nodes:['a'],disabled:true}
    globalThis.fetch=async(path,options)=>{
      requests.push([path,options.body && JSON.parse(options.body)])
      switch (path) {
        case '/api/v2/assistant/plans':return Response.json([{...item,source:'telegram'},{...item,id:'ABCDEFGH123456',source:'discord'}])
        case '/api/v2/assistant/plans/preview':return Response.json({...plan,ticket:'first-secret'})
        case '/api/v2/assistant/plans/draft/resume':return Response.json({...plan,source:'telegram',ticket:'second-secret'})
        case '/api/v2/assistant/plans/draft/apply':return Response.json({job:{id:'job',status:'pending'}})
        default:throw Error(path)
      }
    }
    const instruction={...element(),setSelectionRange(){}}
    dom['#assistant-instruction']=instruction
    let headingFocus=0
    dom['#sheet-title']={...element(),focus(){headingFocus++}}
    sheet.childNodes=[]
    t.mock.method(globalThis,'FormData',function(data){return new Map(Object.entries(data))})
    const submit=async target=>{
      handlers.submit({preventDefault(){},target})
      await tick()
    }
    const run=assistant.actions
    ui.state={staff:{permissions:['routes.read']}}
    assert.doesNotMatch(String(assistant.view()),/assistant-draft/)
    await run['assistant-plans']()
    assert.equal(requests.length,0)
    ui.state={revision:4}
    let refreshed=false
    ui.refresh=async()=>{refreshed=true}
    assert.match(String(assistant.view()),/assistant-draft/)
    run['assistant-draft']()
    run['assistant-sample']('1')
    assert.equal(instruction.value,'停用线路 #s1')
    assert.equal(requests.length,0)
    await submit({instruction:instruction.value})
    assert.deepEqual(requests,[['/api/v2/assistant/plans/preview',{question:'停用线路 #s1',revision:4}]])
    assert.equal(headingFocus,1)
    assert.match(String(sheet.innerHTML),/name="confirmed" required/)
    assert.doesNotMatch(String(sheet.innerHTML),/<script>|<img>|secret/)
    await run['assistant-plans']()
    assert.match(String(sheet.innerHTML),/恢复并预览/)
    assert.match(String(sheet.innerHTML),/Telegram · draft</)
    assert.match(String(sheet.innerHTML),/Discord · ABCDEFGH</)
    assert.doesNotMatch(String(sheet.innerHTML),/<script>/)
    await run['assistant-resume']('draft')
    assert.equal(requests.length,3)
    assert.match(String(sheet.innerHTML),/Telegram · draft</)
    assert.match(String(sheet.innerHTML),/name="confirmed" required/)
    assert.equal(headingFocus,2)
    assert.doesNotMatch(String(sheet.innerHTML),/second-secret/)
    await submit({confirmed:'on'})
    assert.deepEqual(requests.at(-1),['/api/v2/assistant/plans/draft/apply',{ticket:'second-secret',confirm:true}])
    assert.equal(refreshed,true)
  })
})
