import {test} from 'node:test'
import assert from 'node:assert/strict'
import {buildBatch,exportPayload} from '../internal/dashboard/assets/batch-data.js'
import {exportParts,importParts} from '../internal/dashboard/assets/self-transfer.js'

const template={id:'local',driver:'native',protocol:'tcp',paths:[{entry:'a'},{entry:'b'}]}
const catalog={templates:[template],destinations:[],nodes:[{id:'a',pool:'20001-20006'},{id:'b',pool:'20002-20005',excluded:[20004]}],services:[]}
const service={id:'srv',template_id:'local',target:'127.0.0.1:80',name:'入口',port:20002,up_mbps:2,down_mbps:2}
const cfg={op:'add',template:'local',state:'keep'}
const customer={source:'manual',template:'opaque',protocol:'tcp'}
test('mixed list reserves explicit numbers on every entry before random allocation',()=>{
  const text='127.0.0.1:80\n127.0.0.1:81\n20002:[::1]:82'
  const result=buildBatch(catalog,[],{...cfg,text,addPorts:'*,20005'},new Map())
  assert.deepEqual(result.changed.map(r=>r.port),[20003,20005,20002])
  assert.throws(()=>buildBatch(catalog,[],{...cfg,text,addPorts:'*,*,*'},new Map()))
})
test('administrator v2 policies are projected and customers cannot import them',()=>{
  const limits={max_ips:8,max_connections:3}
  const text=exportPayload([{...service,limits}],'json2',new Map(),catalog.templates)
  assert.deepEqual(buildBatch(catalog,[],{...cfg,text},new Map()).changed[0].limits,limits)
  assert.throws(()=>importParts(text,'json2',customer),/管理员策略/)
  const forged=JSON.parse(text)
  forged.rules[0].policy.owner='somebody'
  assert.throws(()=>buildBatch(catalog,[],{...cfg,text:JSON.stringify(forged)},new Map()))
})
test('ny does not enable imports or discard asymmetric rate limits',()=>{
  const text=exportPayload([service],'ny',new Map(),catalog.templates)
  const result=buildBatch(catalog,[],{...cfg,text,addFormat:'ny',nyProtocol:'tcp',nyConfirm:'on'},new Map())
  assert.equal(result.changed[0].up_mbps,2)
  assert.equal(result.changed[0].disabled,true)
  assert.throws(()=>exportPayload([{...service,down_mbps:7}],'ny',new Map(),catalog.templates))
})
test('customer v2 remaps authorization and native JSON preserves address family',()=>{
  const row={...customer,name:'自助',port:20005,destination_mode:'custom',target_host:'::1',target_port:443,disabled:true}
  const [{body}]=exportParts([row],'json2')
  const [[v]]=importParts(body,'json2',{...customer,template:'different'})
  assert.equal(v.rule.template,'different')
  assert.equal(v.paused,true)
  const native=exportParts([{...row,listen_family:'ipv4'}],'json')[0]
  assert.equal(importParts(native.body,'json')[0][0].rule.listen_family,'ipv4')
})
test('port changes are projected onto the original service',()=>{
  const services=[service,{...service,id:'s2',port:20003}]
  const trial=buildBatch({...catalog,services},services,{op:'trial',trialPorts:'20005,20006',execution:'background',targetMode:'port',target:'8443'},new Map())
  assert.deepEqual(trial.changed.map(r=>[r.port,r.target,r.id]),[[20005,'127.0.0.1:8443','srv'],[20006,'127.0.0.1:8443','s2']])
})

test('single-entry rule limits map only for admins and retain expiry and accounting direction',()=>{
  const rules=[{name:'有限额',sourcePort:20002,targetIp:'127.0.0.1',targetPort:80,protocol:'tcp',
    isEnabled:true,adminManaged:true,trafficMode:'outbound',trafficLimit:2048,rateLimitMbps:7,expiresAt:'2030-06-01T00:00:00Z'}]
  const text=JSON.stringify({version:2,rules})
  const single={...catalog,templates:[{...template,paths:[template.paths[0]]}]}
  assert.throws(()=>buildBatch(catalog,[],{...cfg,text},new Map()),/多入口/)
  assert.throws(()=>importParts(text,'json2',customer),/管理员策略/)
  const [item]=buildBatch(single,[],{...cfg,text},new Map()).changed
  assert.equal(item.limits.quota_bytes,2048)
  assert.equal(item.limits.direction,'download')
  assert.equal(item.down_mbps,7)
  const exported=JSON.parse(exportPayload([item],'json2',new Map(),single.templates))
  assert.equal(exported.rules[0].trafficMode,'outbound')
  assert.equal(exported.rules[0].expiresAt,'2030-06-01T00:00:00.000Z')
})
