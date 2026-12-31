// Exercise the shipped command generator directly. Never execute the generated
// shell or connect to any site. The Go endpoint tests check the actual PEM.
import assert from 'node:assert/strict'
import {test} from 'node:test'
import {readFileSync} from 'node:fs'
import {recipe} from '../internal/dashboard/assets/install-command.js'

const host='https://controller.test:9810'
const mirror='https://mirror.test/releases'
const pin='d'.repeat(64)
const cache=host+'/node-packages/'+pin
const local=host+'/releases'
const pem='-----BEGIN CERTIFICATE-----\nQUJD\n-----END CERTIFICATE-----'
const launch={program:'#HA_PARAMS\n#HA_JOIN',issued:1700000000,download_ca:{origin:host,pem}}
const base={id:'ix',manager:host,fingerprint:'b'.repeat(64),digest:pin,version:'dev',
  source:'auto',mode:'native',arch:'arm64',ca:'',drivers:false}
const release={digest:pin,version:'dev',files:{'join-node.sh':'c'.repeat(64)},mirror_scripts:['install.sh','load-image.sh'],
  native:['arm64'],drivers:['arm64'],docker:['arm64']}
const remote=(...mirrors)=>({...release,kind:'remote',mirrors})
const managed=(kind,root)=>({...release,kind,mirrors:[root]})
const settings={version:'dev',digest:pin,public_url:host,prefer_mirrors:true}
function check(expected,rows,params={},config=settings,loader=launch){
  const out=recipe({...base,...params},{releases:rows,settings:config},loader)
  assert.equal(out.pinned,expected)
  assert.equal(out.command.includes(pem),expected)
  assert.equal(out.command.includes("HOPAXIS_PANEL_ORIGIN='"+host+"'"),expected)
  return out
}

test('an approved controller package remains available behind a preferred external mirror',()=>{
  for(const [kind,root] of [['cache',cache],['local',local]]){
    const controlled=managed(kind,root)
    check(true,[controlled])
    for(const params of [{},{drivers:true},{mode:'docker'},{mode:'compose'}]){
      const out=check(true,[remote(mirror,root),controlled],params)
      assert.deepEqual(out.roots,[mirror,root])
      assert.equal(out.kind,'remote')
    }
    const prefix=host+'/distribution'
    const rootWithPrefix=prefix+root.slice(host.length)
    check(true,[remote(mirror,rootWithPrefix),managed(kind,rootWithPrefix)],{}, {...settings,public_url:prefix})
  }
})

test('the automatic CA is not delegated to unverified addresses or a different package',()=>{
  const approved=managed('cache',cache)
  for(const roots of [[mirror],[host+'/other'],[host+'/other',cache],[host+'/node-packages/'+'e'.repeat(64)],
    ['https://controller.test:9811/node-packages/'+pin],['https://alias.test:9810/node-packages/'+pin]]){
    check(false,[remote(...roots),approved])
  }
  for(const mutation of [{digest:'e'.repeat(64)},{version:'v2.1.0'},{native:['amd64']},{mirror_scripts:[]},{files:{}}]){
    check(false,[remote(mirror,cache),{...approved,...mutation}])
  }
  check(false,[remote(mirror,cache)])
  check(false,[approved],{override:host+'/unverified'})
  check(false,[approved],{ca:'/etc/approved-ca.pem'})
  check(false,[approved],{systemCA:true})
  check(false,[approved],{},settings,{...launch,download_ca:null})
  check(false,[approved],{},settings,{...launch,download_ca:{origin:host,pem:'invalid'}})
})

test('manual and offline sources never inherit the controller CA',()=>{
  for(const root of [local,cache,mirror]){
    check(false,[managed('local',local),managed('cache',cache)],{source:'mirror',mirrors:root})
  }
  check(false,[managed('local',local)],{source:'offline',offline:'/srv/approved'})
})

test('new node grants allow fixed opt-outs only and preserve old release behavior',()=>{
  for(const mode of ['native','docker','compose']){
    const rows=[managed('cache',cache)]
    const {command}=check(true,rows,{mode,kernelActions:[],relayFront:false,
      disabledGrants:['ALLOW_STREAM','ALLOW_SUPPORT','ALLOW_POWER_OFF','FAKE; touch file']})
    for(const key of ['KERNELS','MANAGEMENT_RELAYS','STREAM','SUPPORT'])assert.ok(command.includes('HOPAXIS_ALLOW_'+key+'=0 '))
    assert.doesNotMatch(command,/touch file|ALLOW_POWER_OFF|--allow-management-relays|--kernel-actions/)
    const def=check(true,rows,{mode,kernelActions:['upgrade','install','remove'],relayFront:true})
    assert.doesNotMatch(def.command,/--kernel-actions|--allow-management-relays|HOPAXIS_ALLOW_KERNELS=0/)
    const old='v2.4.0'
    const v24=check(true,[{...rows[0],version:old}],{mode,version:old,kernelActions:['install','remove'],relayFront:true,disabledGrants:['ALLOW_SUPPORT']},{...settings,version:old})
    assert.match(v24.command,/--kernel-actions 'install,remove' --allow-management-relays/)
    assert.doesNotMatch(v24.command,/HOPAXIS_ALLOW_SUPPORT/)
  }
})

const loader={...launch,program:readFileSync(new URL('../internal/bootstrap/launch.sh',import.meta.url),'utf8')}
const githubVersion='v2.6.1'
const direct={...base,version:githubVersion,digest:'',arch:'auto'}
const github={capabilities:{official:true},settings:{version:githubVersion,allow_official:true,mirror_only:false,mirrors:[],digest:''}}

test('fresh online installs select the same GitHub release with no package or user pin',()=>{
  for(const mode of ['native','compose','docker']){
    const out=recipe({...direct,mode},github,loader)
    assert.equal(out.kind,'official')
    assert.equal(out.pinned,false)
    assert.deepEqual(out.archs,['amd64','arm64','armv7'])
    assert.ok(out.command.includes('/scripts/release-pins/v2.6.1.sha256'))
    assert.ok(out.command.includes("export HOPAXIS_VERSION='v2.6.1'"))
    assert.ok(out.command.includes("export HOPAXIS_MIRROR_ONLY=0"))
    assert.ok(!out.command.includes(pem))
    assert.ok(!out.command.includes('latest'))
  }
  const fixed={...github,settings:{...github.settings,digest:pin}}
  const pinned=recipe(direct,fixed,loader)
  assert.ok(pinned.command.includes("export HOPAXIS_SUMS_SHA256='"+pin+"'"))
  assert.ok(!pinned.command.includes('raw.githubusercontent.com'))
  assert.throws(()=>recipe(direct,github,launch))
  assert.throws(()=>recipe({...direct,version:'v2.6.0'},github,loader))
  assert.throws(()=>recipe({...direct,override:host},github,loader))
})

test('mirror, dev, offline and disabled policies never implicitly grant GitHub',()=>{
  for(const config of [
    {...github,capabilities:{official:false}},
    {...github,settings:{...github.settings,mirror_only:true}},
    {...github,settings:{...github.settings,allow_official:false}},
    {...github,settings:{...github.settings,mirrors:[mirror]}},
    {...github,settings:{...github.settings,version:'dev'}}
  ]){
    assert.throws(()=>recipe({...direct,version:config.settings.version},config,loader))
    const offline=recipe({...direct,source:'offline',offline:'/opt/dist',digest:pin},config,loader)
    assert.doesNotMatch(offline.command,/github|release-pins/i)
  }
})

test('a cache is used for covered platforms, only missing architectures use GitHub',()=>{
  const cfg={...github,settings:{...github.settings,digest:pin},releases:[
    {...managed('cache',cache),version:githubVersion}
  ]}
  const auto=recipe(direct,cfg,loader)
  assert.equal(auto.pinned,true)
  assert.deepEqual(auto.archs,['arm64'])
  assert.match(auto.command,/other_arch_source='https:\/\/github\.com\//)
  assert.match(auto.command,/HOPAXIS_MIRROR_ONLY=1/)
  const covered=recipe({...direct,arch:'arm64'},cfg,loader)
  assert.doesNotMatch(covered.command,/github|release-pins/i)
  assert.equal(covered.pinned,true)
  const other=recipe({...direct,arch:'amd64'},cfg,loader)
  assert.equal(other.kind,'official')
  assert.ok(!other.command.includes(pem))
  const strict=recipe(direct,{...cfg,settings:{...cfg.settings,mirror_only:true,allow_official:false}},loader)
  assert.doesNotMatch(strict.command,/github|release-pins/i)
})

test('a hosted package falls back only to usable controller addresses',()=>{
  const loop='https://127.0.0.1:9800'
  for(const [kind,suffix] of [['cache','/node-packages/'+pin],['local','/releases']]){
    const stale=managed(kind,loop+suffix)
    const previous={...settings,public_url:loop}
    // The SSH tunnel on the administrator's machine does not exist on
    // the new node. Fall back to the detected panel, then the direct route.
    const auto=check(true,[stale],{download:host,manager:'https://different.test'},previous)
    assert.deepEqual(auto.roots,[host+suffix])
    assert.doesNotMatch(auto.command,/127\.0\.0\.1|github/i)
    const manager=check(false,[stale],{manager:'https://[2001:db8::5]:9800'},previous)
    assert.deepEqual(manager.roots,['https://[2001:db8::5]:9800'+suffix])
    const explicit=check(false,[stale],{download:host,override:mirror},previous)
    assert.deepEqual(explicit.roots,[mirror+suffix])
    const tunnel=check(false,[stale],{download:host,tunnel:true},previous)
    assert.deepEqual(tunnel.roots,[loop+suffix])
    const manual=check(false,[managed(kind,mirror+suffix)],{download:host},{...settings,public_url:mirror})
    assert.deepEqual(manual.roots,[mirror+suffix])
  }
})

test('a management relay, a proxy and a remote-only probe cannot become a download site',()=>{
  const rows=[{...release,kind:'cache',mirrors:[]}]
  const unavailable={...settings,public_url:''}
  const relay={ready:true,endpoint:'https://relay.example.org:9899',mode:'listen'}
  const reverse={...relay,endpoint:'https://127.0.0.1:9393',mode:'reverse_ssh'}
  for(const via of [relay,reverse]){
    const params={relay:via,manager:via.endpoint}
    assert.throws(()=>check(false,rows,params,unavailable),{sourceIssue:'panel'})
    assert.throws(()=>check(false,rows,{...params,download:via.endpoint},unavailable),{sourceIssue:'panel'})
    const selected=check(true,rows,{...params,download:host},unavailable)
    assert.deepEqual(selected.roots,[cache])
  }
  assert.throws(()=>check(false,rows,{proxy:true},unavailable),{sourceIssue:'panel'})
  assert.throws(()=>check(false,[remote()],{override:host}),{sourceIssue:'mirror'})
  for(const override of ['http://panel.test','https://user:pass@host','https://host?a=1','https://localhost','https://github.com/org']){
    assert.throws(()=>check(false,rows,{override},unavailable),{sourceIssue:'override'})
  }
  assert.throws(()=>check(false,rows,{mode:'native',arch:'amd64'},unavailable),/缺少/)
})

test('a one-time controller override cannot be ignored by a preferred remote mirror',()=>{
  const alternative='https://edge-files.test/repo'
  const rows=[remote(mirror,cache),managed('cache',cache)]
  const chosen=check(false,rows,{override:alternative})
  assert.deepEqual(chosen.roots,[alternative+'/node-packages/'+pin])
  assert.equal(chosen.kind,'cache')
  assert.throws(()=>check(false,[rows[0]],{override:alternative}),{sourceIssue:'mirror'})
  assert.throws(()=>recipe({...direct,override:alternative},github,loader),{sourceIssue:'unavailable'})
})

test('explicit GitHub releases never reuse a pasted hash for another version',()=>{
  const first={...github,settings:{...github.settings,digest:pin},known_pins:{'v2.6.0':'a'.repeat(64)}}
  const request={...direct,source:'official',digest:'e'.repeat(64)}
  const pick=version=>recipe({...request,version},first,loader)
  assert.equal(pick('v2.6.1').digest,pin)
  assert.equal(pick('v2.6.0').digest,'a'.repeat(64))
  const remote=pick('v2.8.0')
  assert.equal(remote.digest,'')
  assert.match(remote.command,/release-pins\/v2\.8\.0\.sha256/)
  assert.doesNotMatch(remote.command,/eeeeeeee/)
  assert.throws(()=>recipe(request,{...first,capabilities:{official:false}},loader))
  assert.throws(()=>recipe(request,{...first,settings:{...first.settings,mirror_only:true}},loader))
})
