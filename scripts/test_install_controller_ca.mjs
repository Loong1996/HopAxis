// Exercise the shipped command generator directly. Never execute the generated
// shell or connect to any site. The Go endpoint tests check the actual PEM.
import assert from 'node:assert/strict'
import {test} from 'node:test'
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
