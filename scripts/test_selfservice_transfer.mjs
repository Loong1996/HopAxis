import assert from 'node:assert/strict'
import {test} from 'node:test'
import {exportParts,importParts} from '../internal/dashboard/assets/self-transfer.js'
const cfg={source:'manual',template:'opaque',protocol:'tcp'}
const sample={...cfg,name:'我的规则',port:20001,target_host:'2606:4700::1',target_port:443,destination_mode:'custom',
  proxy:'v2',groups:['工作','备用'],disabled:true,owner:'HIDDEN',meter:'HIDDEN',usage:'HIDDEN'}

test('customer JSON, TXT and ny preserve authorized IPv6 targets and never emit billing metadata',()=>{
  for(const type of ['json','txt','ny']){
    const [{body}]=exportParts([sample],type)
    assert.doesNotMatch(body,/HIDDEN/)
    if(type==='txt')assert.equal(body,'20001:[2606:4700::1]:443\n')
    const [[row]]=importParts(body,type,cfg)
    assert.equal(row.rule.target_host,sample.target_host)
    assert.equal(row.rule.target_port,443)
    assert.equal(row.rule.port,20001)
    if(type!=='txt')assert.equal(row.rule.proxy,'v2')
    if(type==='json')assert.deepEqual(row.groups,sample.groups)
    if(type==='ny')assert.equal(row.paused,true)
  }
})

test('split after 500 and reassemble in original order, reject duplicate pieces and identity fields',()=>{
  const rows=Array.from({length:1001},(_,i)=>({...sample,name:String(i)}))
  const out=exportParts(rows,'json').map(p=>p.body)
  const joined=importParts(out.slice().reverse(),'json')
  assert.deepEqual(joined.map(p=>p.length),[500,500,1])
  assert.equal(joined[2][0].line,1001)
  assert.equal(importParts(out[1],'json')[0][0].line,501)
  assert.throws(()=>importParts([out[1],out[1]],'json'))
  const bad=JSON.parse(out[0])
  bad.rows[0].owner='alice'
  assert.throws(()=>importParts(JSON.stringify(bad),'json'))
  assert.throws(()=>importParts(out[0].replace('"version": 1','"version":1,"version":1'),'json'))
  assert.throws(()=>exportParts([{...sample,readonly:true}],'json'))
})

test('ny supports only outbound TCP overrides and an explicit pool strategy',()=>{
  const source='{"listen_port":1,"dest":["a.customer.example:443","[2606:4700::1]:443"],"dest_policy":"round","proxy_protocol":1}'
  const [[{rule}]]=importParts(source,'ny',cfg)
  assert.equal(rule.targets.strategy,'round_robin')
  assert.equal(rule.proxy,'v1')
  for(const key of ['accept_proxy_protocol','speed_limit','owner','ip_limit','connection_limit']){
    assert.throws(()=>importParts(source.replace('{','{"'+key+'":1,'),'ny',cfg))
  }
  const f={...sample,destination_mode:'fixed',destination:'opaque-copy'}
  const fixed=exportParts([f],'json',[{id:'manual',grant:{destinations:[{id:'opaque-copy',label:'授权固定目标'}]}}])[0]
  assert.doesNotMatch(fixed.body,/2606:4700|HIDDEN/)
  assert.match(fixed.body,/授权固定目标/)
  assert.throws(()=>exportParts([f],'txt'))
})
