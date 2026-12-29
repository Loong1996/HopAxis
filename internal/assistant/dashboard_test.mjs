// Exercise the real dashboard module and navigation policy without a browser or network.
import test from 'node:test'
import assert from 'node:assert/strict'
import { setImmediate as tick } from 'node:timers/promises'

test('assistant keeps text and comparisons in memory and enforces page permissions',async()=>{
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
})
